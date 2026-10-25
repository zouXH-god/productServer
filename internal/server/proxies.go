package server

import (
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const uploadProbeBytes = 1 << 20

func proxyView(p NetworkProxy) gin.H {
	state := proxyHealthStatus(p, time.Now())
	return gin.H{"id": p.ID, "name": p.Name, "url": p.URL, "username": p.Username, "password_set": p.PasswordEncrypted != "", "enabled": p.Enabled, "available": state == "available", "health_status": state, "last_checked_at": p.LastCheckedAt, "last_check_error": p.LastCheckError, "created_at": p.CreatedAt, "updated_at": p.UpdatedAt}
}

func (a *App) listProxies(c *gin.Context) {
	if _, ok := a.requireAdmin(c); !ok {
		return
	}
	var nodes []NetworkProxy
	if err := a.db.Order("id").Find(&nodes).Error; err != nil {
		fail(c, 500, "database_error", "unable to list proxies")
		return
	}
	out := make([]gin.H, 0, len(nodes))
	for _, p := range nodes {
		out = append(out, proxyView(p))
	}
	c.JSON(200, out)
}

func (a *App) saveProxy(c *gin.Context) {
	if _, ok := a.requireAdmin(c); !ok {
		return
	}
	var in struct {
		Name      string `json:"name"`
		URL       string `json:"url"`
		Username  string `json:"username"`
		Password  string `json:"password"`
		ClearAuth bool   `json:"clear_auth"`
		Enabled   bool   `json:"enabled"`
	}
	if c.ShouldBindJSON(&in) != nil {
		fail(c, 400, "invalid_proxy", "invalid proxy configuration")
		return
	}
	u, err := url.Parse(strings.TrimSpace(in.URL))
	if err != nil || u.Scheme != "http" || u.Hostname() == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || strings.TrimSpace(in.Name) == "" || len(in.Name) > 150 {
		fail(c, 400, "invalid_proxy", "name and HTTP proxy URL without credentials, path, query or fragment required")
		return
	}
	if port := u.Port(); port != "" {
		n, e := strconv.Atoi(port)
		if e != nil || n < 1 || n > 65535 {
			fail(c, 400, "invalid_proxy", "invalid proxy port")
			return
		}
	}
	var p NetworkProxy
	status := 201
	if c.Param("proxyId") != "" {
		id, ok := parseID(c, "proxyId")
		if !ok {
			return
		}
		if a.db.First(&p, id).Error != nil {
			fail(c, 404, "not_found", "proxy not found")
			return
		}
		status = 200
	}
	p.Name = strings.TrimSpace(in.Name)
	u.Path = ""
	p.URL = u.String()
	p.Enabled = in.Enabled
	p.Username = in.Username
	if in.ClearAuth {
		p.Username = ""
		p.PasswordEncrypted = ""
	} else if in.Password != "" {
		p.PasswordEncrypted, err = encryptSecret(a.cfg.SecretEncryptionKey, in.Password)
		if err != nil {
			fail(c, 400, "encryption_unavailable", "unable to encrypt proxy password")
			return
		}
	}
	if strings.ContainsAny(p.Username, ":\r\n") || (p.Username == "" && p.PasswordEncrypted != "") {
		fail(c, 400, "invalid_proxy", "valid username required for proxy authentication")
		return
	}
	// Invalidate the previous result before testing the saved configuration.
	p.Available, p.LastCheckedAt, p.LastCheckError = false, nil, ""
	if status == 201 {
		err = a.db.Create(&p).Error
	} else {
		err = a.db.Save(&p).Error
	}
	if err != nil {
		fail(c, 500, "database_error", "unable to save proxy")
		return
	}
	if p.Enabled {
		if err := a.checkProxyHealth(c.Request.Context(), p, proxyHealthTimeout); err != nil {
			fail(c, 500, "health_check_failed", "unable to save proxy health result")
			return
		}
		if a.db.First(&p, p.ID).Error != nil {
			fail(c, 500, "database_error", "unable to read proxy health result")
			return
		}
	}
	c.JSON(status, proxyView(p))
}

func (a *App) deleteProxy(c *gin.Context) {
	if _, ok := a.requireAdmin(c); !ok {
		return
	}
	id, ok := parseID(c, "proxyId")
	if !ok {
		return
	}
	result := a.db.Delete(&NetworkProxy{}, id)
	if result.Error != nil {
		fail(c, 500, "database_error", "unable to delete proxy")
		return
	}
	if result.RowsAffected == 0 {
		fail(c, 404, "not_found", "proxy not found")
		return
	}
	c.Status(204)
}

func (a *App) uploadProxies(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	var nodes []NetworkProxy
	if a.db.Where("enabled = ? AND available = ? AND last_checked_at >= ?", true, true, time.Now().UTC().Add(-proxyHealthMaxAge)).Order("id").Find(&nodes).Error != nil {
		fail(c, 500, "database_error", "unable to list proxies")
		return
	}
	out := make([]gin.H, 0, len(nodes))
	for _, p := range nodes {
		password, err := decryptSecret(a.cfg.SecretEncryptionKey, p.PasswordEncrypted)
		if err != nil {
			fail(c, 500, "decryption_failed", "unable to read proxy credentials")
			return
		}
		out = append(out, gin.H{"id": p.ID, "name": p.Name, "url": p.URL, "username": p.Username, "password": password})
	}
	c.JSON(200, out)
}

func (a *App) uploadProbe(c *gin.Context) {
	uploadProbe(c, 10*time.Second)
}

func uploadProbe(c *gin.Context, timeout time.Duration) {
	// A socket deadline interrupts a blocked Read; a context timer alone cannot.
	controller := http.NewResponseController(c.Writer)
	if err := controller.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		fail(c, 503, "deadline_unavailable", "request read deadline unavailable")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, uploadProbeBytes)
	n, err := io.Copy(io.Discard, c.Request.Body)
	if err != nil {
		// Keep the expired deadline until net/http closes the incomplete body.
		// Clearing it here can block again while the server drains the request.
		c.Request.Close = true
		c.Header("Connection", "close")
		fail(c, 400, "invalid_probe", "probe must contain exactly 1048576 bytes and finish within 10 seconds")
		return
	}
	_ = controller.SetReadDeadline(time.Time{})
	if n != uploadProbeBytes {
		fail(c, 400, "invalid_probe", "probe must contain exactly 1048576 bytes")
		return
	}
	c.JSON(200, gin.H{"received_bytes": n})
}
