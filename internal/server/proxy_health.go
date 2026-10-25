package server

import (
	"context"
	"errors"
	"log"
	"net"
	"net/url"
	"sync"
	"time"
)

const (
	proxyHealthInterval    = time.Minute
	proxyHealthTimeout     = 10 * time.Second
	proxyHealthMaxAge      = 3 * time.Minute
	proxyHealthConcurrency = 5
)

func proxyHealthStatus(p NetworkProxy, now time.Time) string {
	if !p.Enabled {
		return "disabled"
	}
	if p.LastCheckedAt == nil {
		return "pending"
	}
	if p.LastCheckedAt.Before(now.Add(-proxyHealthMaxAge)) {
		return "stale"
	}
	if p.Available {
		return "available"
	}
	return "unavailable"
}

// Connectivity is measured from the Server to the proxy's TCP port. The CI
// uploader still verifies proxy authentication and transfer speed independently.
func probeProxyAddress(ctx context.Context, rawURL string, timeout time.Duration) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "http" || u.Hostname() == "" {
		return "代理地址无效"
	}
	port := u.Port()
	if port == "" {
		port = "80"
	}
	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return "连接超时"
		}
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) {
			return "代理域名解析失败"
		}
		return "无法连接代理端口"
	}
	_ = conn.Close()
	return ""
}

func (a *App) checkProxyHealth(ctx context.Context, p NetworkProxy, timeout time.Duration) error {
	started := time.Now().UTC()
	message := probeProxyAddress(ctx, p.URL, timeout)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	checked := time.Now().UTC()
	// Configuration edits invalidate in-flight probes. A later probe's result
	// must also survive an older probe finishing afterwards, including on peers.
	return a.db.WithContext(ctx).Model(&NetworkProxy{}).
		Where("id = ? AND enabled = ? AND updated_at = ?", p.ID, true, p.UpdatedAt).
		Where("last_checked_at IS NULL OR last_checked_at <= ?", started).
		UpdateColumns(map[string]any{"available": message == "", "last_checked_at": checked, "last_check_error": message}).Error
}

func (a *App) checkEnabledProxies(ctx context.Context) error {
	var nodes []NetworkProxy
	if err := a.db.WithContext(ctx).Where("enabled = ?", true).Order("id").Find(&nodes).Error; err != nil {
		return err
	}
	jobs := make(chan NetworkProxy)
	errorsFound := make(chan error, proxyHealthConcurrency)
	var workers sync.WaitGroup
	for i := 0; i < proxyHealthConcurrency; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for p := range jobs {
				if err := a.checkProxyHealth(ctx, p, proxyHealthTimeout); err != nil {
					select {
					case errorsFound <- err:
					default:
					}
				}
			}
		}()
	}
send:
	for _, p := range nodes {
		select {
		case jobs <- p:
		case <-ctx.Done():
			break send
		}
	}
	close(jobs)
	workers.Wait()
	close(errorsFound)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	for err := range errorsFound {
		return err
	}
	return nil
}

func (a *App) runProxyHealthChecks(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := a.checkEnabledProxies(ctx); err != nil && ctx.Err() == nil {
			log.Print("proxy health check failed to persist results")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
