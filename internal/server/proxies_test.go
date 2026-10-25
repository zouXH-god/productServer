package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestProxyManagementAndDiscovery(t *testing.T) {
	endpoint := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer endpoint.Close()
	proxyBody := func(body string) io.Reader {
		return strings.NewReader(strings.ReplaceAll(body, "localhost:8081", strings.TrimPrefix(endpoint.URL, "http://")))
	}
	a, _ := testApp(t)
	a.cfg.SecretEncryptionKey = "12345678901234567890123456789012"
	jwt := loginToken(t, a)
	_, token := createProjectAndToken(t, a, jwt)
	headers := map[string]string{"Authorization": "Bearer " + jwt, "Content-Type": "application/json"}
	body := `{"name":"edge","url":"http://localhost:8081","username":"user","password":"secret-password","enabled":true}`
	w := request(t, a, "POST", "/api/admin/proxies", proxyBody(body), headers)
	if w.Code != 201 || strings.Contains(w.Body.String(), "secret-password") || !strings.Contains(w.Body.String(), `"password_set":true`) {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var node NetworkProxy
	json.Unmarshal(w.Body.Bytes(), &node)
	var stored NetworkProxy
	a.db.First(&stored, node.ID)
	if stored.PasswordEncrypted == "" || stored.PasswordEncrypted == "secret-password" {
		t.Fatal("password not encrypted")
	}
	path := "/api/admin/proxies/" + itoa(node.ID)
	projectHeaders := map[string]string{"Authorization": "Bearer " + token}
	w = request(t, a, "GET", "/api/upload/proxies", nil, projectHeaders)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), `"password":"secret-password"`) {
		t.Fatalf("discovery: %d %s", w.Code, w.Body.String())
	}
	w = request(t, a, "GET", "/api/admin/proxies", nil, headers)
	if w.Code != 200 || strings.Contains(w.Body.String(), "secret-password") {
		t.Fatal("admin list leaked password")
	}
	body = `{"name":"edge","url":"http://localhost:8081","username":"user","enabled":false}`
	w = request(t, a, "PUT", path, proxyBody(body), headers)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	a.db.First(&stored, node.ID)
	plain, _ := decryptSecret(a.cfg.SecretEncryptionKey, stored.PasswordEncrypted)
	if plain != "secret-password" {
		t.Fatal("blank edit did not preserve password")
	}
	w = request(t, a, "GET", "/api/upload/proxies", nil, projectHeaders)
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatal("disabled node returned")
	}
	body = `{"name":"edge","url":"http://localhost:8081","clear_auth":true,"enabled":true}`
	w = request(t, a, "PUT", path, proxyBody(body), headers)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	a.db.First(&stored, node.ID)
	if stored.PasswordEncrypted != "" || stored.Username != "" {
		t.Fatal("clear_auth did not clear credentials")
	}
	for _, invalid := range []string{"https://localhost:8080", "http://user:pass@localhost:8080", "http://localhost:8080/path", "http://localhost:8080?q=x", "http://localhost:0", "http://localhost:99999"} {
		raw, _ := json.Marshal(map[string]any{"name": "bad", "url": invalid})
		if w = request(t, a, "POST", "/api/admin/proxies", bytes.NewReader(raw), headers); w.Code != 400 {
			t.Fatalf("accepted %s", invalid)
		}
	}
	for _, endpoint := range []string{"/api/upload/proxies", "/api/upload/probe"} {
		method := "GET"
		if strings.HasSuffix(endpoint, "probe") {
			method = "POST"
		}
		if w = request(t, a, method, endpoint, nil, nil); w.Code != 401 {
			t.Fatal("missing token accepted")
		}
	}
	request(t, a, "POST", "/api/auth/register", strings.NewReader(`{"username":"ordinary","password":"password123"}`), map[string]string{"Content-Type": "application/json"})
	userJWT := loginAs(t, a, "ordinary", "password123")
	for _, op := range []struct{ method, path string }{{"GET", "/api/admin/proxies"}, {"POST", "/api/admin/proxies"}, {"PUT", path}, {"DELETE", path}} {
		w = request(t, a, op.method, op.path, strings.NewReader(body), map[string]string{"Authorization": "Bearer " + userJWT, "Content-Type": "application/json"})
		if w.Code != 403 {
			t.Fatalf("non-admin %s: %d", op.method, w.Code)
		}
	}
	w = request(t, a, "DELETE", path, nil, headers)
	if w.Code != 204 {
		t.Fatal("delete failed")
	}
	w = request(t, a, "DELETE", path, nil, headers)
	if w.Code != 404 {
		t.Fatal("missing proxy should return 404")
	}
}

func TestUploadProbeLimitsAndNoArtifacts(t *testing.T) {
	a, _ := testApp(t)
	jwt := loginToken(t, a)
	_, token := createProjectAndToken(t, a, jwt)
	srv := httptest.NewServer(a.router)
	defer srv.Close()
	for _, size := range []int{uploadProbeBytes, 0, uploadProbeBytes - 1, uploadProbeBytes + 1} {
		req, _ := http.NewRequest("POST", srv.URL+"/api/upload/probe", bytes.NewReader(make([]byte, size)))
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		want := 400
		if size == uploadProbeBytes {
			want = 200
		}
		if res.StatusCode != want {
			t.Fatalf("size %d: %d %s", size, res.StatusCode, body)
		}
	}
	for _, model := range []any{&Release{}, &ArtifactFile{}, &ReleaseEvent{}, &WorkflowRun{}} {
		var count int64
		a.db.Model(model).Count(&count)
		if count != 0 {
			t.Fatalf("probe created %T", model)
		}
	}
	files, _ := os.ReadDir(a.cfg.StorageDir)
	if len(files) != 0 {
		t.Fatal("probe wrote files")
	}
}

func TestUploadProbeInterruptsSlowBody(t *testing.T) {
	router := gin.New()
	router.POST("/probe", func(c *gin.Context) { uploadProbe(c, 50*time.Millisecond) })
	srv := httptest.NewServer(router)
	defer srv.Close()
	conn, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	io.WriteString(conn, "POST /probe HTTP/1.1\r\nHost: test\r\nContent-Length: 1048576\r\n\r\nx")
	start := time.Now()
	buffer := make([]byte, 2048)
	n, err := conn.Read(buffer)
	if err != nil || !strings.Contains(string(buffer[:n]), "400 Bad Request") || time.Since(start) > time.Second {
		t.Fatalf("slow read was not interrupted: %s %v", buffer[:n], err)
	}
}
