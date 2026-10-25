package server

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestProxyAddressConnectivity(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	address := "http://" + listener.Addr().String()
	if message := probeProxyAddress(context.Background(), address, time.Second); message != "" {
		t.Fatal(message)
	}
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if message := probeProxyAddress(ctx, address, time.Second); message != "连接超时" {
		t.Fatalf("timeout: %q", message)
	}
	listener.Close()
	if message := probeProxyAddress(context.Background(), address, time.Second); message != "无法连接代理端口" {
		t.Fatalf("closed port: %q", message)
	}
	if message := probeProxyAddress(context.Background(), "invalid", time.Second); message != "代理地址无效" {
		t.Fatalf("invalid URL: %q", message)
	}
}

func TestProxyHealthDiscoveryFiltersAndAdminStates(t *testing.T) {
	a, _ := testApp(t)
	jwt := loginToken(t, a)
	_, token := createProjectAndToken(t, a, jwt)
	now := time.Now().UTC()
	stale := now.Add(-proxyHealthMaxAge - time.Second)
	nodes := []NetworkProxy{
		{Name: "good", URL: "http://localhost:80", Enabled: true, Available: true, LastCheckedAt: &now},
		{Name: "bad", URL: "http://localhost:80", Enabled: true, LastCheckedAt: &now, LastCheckError: "无法连接代理端口"},
		{Name: "pending", URL: "http://localhost:80", Enabled: true},
		{Name: "stale", URL: "http://localhost:80", Enabled: true, Available: true, LastCheckedAt: &stale},
		{Name: "disabled", URL: "http://localhost:80", Available: true, LastCheckedAt: &now},
	}
	if err := a.db.Create(&nodes).Error; err != nil {
		t.Fatal(err)
	}
	w := request(t, a, "GET", "/api/upload/proxies", nil, map[string]string{"Authorization": "Bearer " + token})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"good"`) {
		t.Fatalf("discovery: %d %s", w.Code, w.Body.String())
	}
	for _, name := range []string{"bad", "pending", "stale", "disabled"} {
		if strings.Contains(w.Body.String(), `"name":"`+name+`"`) {
			t.Fatalf("discovered %s: %s", name, w.Body.String())
		}
	}
	w = request(t, a, "GET", "/api/admin/proxies", nil, map[string]string{"Authorization": "Bearer " + jwt})
	for _, state := range []string{"available", "unavailable", "pending", "stale", "disabled"} {
		if !strings.Contains(w.Body.String(), `"health_status":"`+state+`"`) {
			t.Fatalf("missing %s: %s", state, w.Body.String())
		}
	}
}

func TestProxyHealthSaveChecksImmediatelyAndInvalidatesOldState(t *testing.T) {
	a, _ := testApp(t)
	jwt := loginToken(t, a)
	_, token := createProjectAndToken(t, a, jwt)
	headers := map[string]string{"Authorization": "Bearer " + jwt, "Content-Type": "application/json"}
	endpoint := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer endpoint.Close()
	body := `{"name":"edge","url":"` + endpoint.URL + `","enabled":true}`
	w := request(t, a, "POST", "/api/admin/proxies", strings.NewReader(body), headers)
	if w.Code != 201 || !strings.Contains(w.Body.String(), `"health_status":"available"`) {
		t.Fatalf("save reachable: %d %s", w.Code, w.Body.String())
	}
	var node NetworkProxy
	a.db.First(&node)
	configTime := node.UpdatedAt
	endpoint.Close()
	w = request(t, a, "PUT", "/api/admin/proxies/"+itoa(node.ID), strings.NewReader(body), headers)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"health_status":"unavailable"`) || !strings.Contains(w.Body.String(), `"last_check_error":"无法连接代理端口"`) {
		t.Fatalf("save unreachable: %d %s", w.Code, w.Body.String())
	}
	w = request(t, a, "GET", "/api/upload/proxies", nil, map[string]string{"Authorization": "Bearer " + token})
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("unreachable node leaked: %s", w.Body.String())
	}
	// A check made against the old saved configuration cannot revive it.
	node.UpdatedAt = configTime
	if err := a.checkProxyHealth(context.Background(), node, time.Second); err != nil {
		t.Fatal(err)
	}
	a.db.First(&node, node.ID)
	if node.Available {
		t.Fatal("old configuration health result was applied")
	}
}

func TestProxyHealthIgnoresEditedAndMoreRecentResults(t *testing.T) {
	a, _ := testApp(t)
	endpoint := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer endpoint.Close()
	p := NetworkProxy{Name: "edge", URL: endpoint.URL, Enabled: true}
	if err := a.db.Create(&p).Error; err != nil {
		t.Fatal(err)
	}
	old := p
	if err := a.db.Model(&p).Update("name", "changed").Error; err != nil {
		t.Fatal(err)
	}
	if err := a.checkProxyHealth(context.Background(), old, time.Second); err != nil {
		t.Fatal(err)
	}
	var current NetworkProxy
	a.db.First(&current, p.ID)
	if current.LastCheckedAt != nil || current.Available {
		t.Fatal("edited configuration accepted old probe")
	}
	future := time.Now().UTC().Add(time.Second)
	a.db.Model(&current).UpdateColumns(map[string]any{"last_checked_at": future, "last_check_error": "newer failure", "available": false})
	if err := a.checkProxyHealth(context.Background(), current, time.Second); err != nil {
		t.Fatal(err)
	}
	a.db.First(&current, p.ID)
	if current.Available || current.LastCheckError != "newer failure" {
		t.Fatal("probe replaced newer result")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := a.checkProxyHealth(ctx, current, time.Second); err != context.Canceled {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestPeriodicProxyHealthFailureAndRecovery(t *testing.T) {
	a, _ := testApp(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	// Accept and close each connection so repeated checks cannot fill a backlog.
	accept := func(l net.Listener) {
		go func() {
			for {
				conn, err := l.Accept()
				if err != nil {
					return
				}
				conn.Close()
			}
		}()
	}
	accept(listener)
	defer func() { listener.Close() }()
	p := NetworkProxy{Name: "periodic", URL: "http://" + address, Enabled: true}
	disabled := NetworkProxy{Name: "disabled", URL: "http://" + address}
	if err := a.db.Create(&p).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.db.Create(&disabled).Error; err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); a.runProxyHealthChecks(ctx, 20*time.Millisecond) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("health loop did not stop")
		}
	}()
	waitFor := func(available bool) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			var got NetworkProxy
			if err := a.db.First(&got, p.ID).Error; err != nil {
				t.Fatal(err)
			}
			if got.LastCheckedAt != nil && got.Available == available {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("health did not become available=%v", available)
	}
	waitFor(true)
	listener.Close()
	waitFor(false)
	listener, err = net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	accept(listener)
	waitFor(true)
	a.db.First(&disabled, disabled.ID)
	if disabled.LastCheckedAt != nil {
		t.Fatal("disabled node was probed")
	}
}
