package gateway_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"uci_hub/internal/gateway"
	"uci_hub/internal/testutil"
)

// startAdminGateway starts a Gateway with a state file and returns its HTTP
// base URL plus a stop function.
func startAdminGateway(t *testing.T, stateFile string) (string, func()) {
	t.Helper()
	cfg := gateway.DefaultConfig()
	cfg.Listen = "127.0.0.1:0"
	srv, err := gateway.NewWithState(cfg, testutil.DiscardLog(), stateFile)
	if err != nil {
		t.Fatalf("new gateway: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = srv.ListenAndServe(ctx)
		close(done)
	}()
	addr := testutil.WaitAddr(t, srv.Addr)
	stop := func() {
		cancel()
		_ = srv.Close()
		<-done
	}
	return "http://" + addr, stop
}

func TestAdminBackendCRUDAndPersistence(t *testing.T) {
	stateFile := filepath.Join(t.TempDir(), "state.json")
	base, stop := startAdminGateway(t, stateFile)

	// Add a backend.
	body, _ := json.Marshal(gateway.BackendConfig{
		Name:        "alice-rig",
		Addr:        "10.0.0.5:11717",
		EngineType:  "pikafish",
		MaxSessions: 4,
	})
	res, err := http.Post(base+"/api/backends", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("post backend: %v", err)
	}
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("post status = %d", res.StatusCode)
	}
	res.Body.Close()

	// It must appear in the list with its engine type preserved (json tags).
	var list []gateway.BackendStatus
	getJSON(t, base+"/api/backends", &list)
	if len(list) != 1 || list[0].Addr != "10.0.0.5:11717" || list[0].EngineType != "pikafish" || list[0].Name != "alice-rig" {
		t.Fatalf("unexpected backend list: %+v", list)
	}

	// Update policy.
	pol, _ := json.Marshal(map[string]any{
		"scheduler":     "round_robin",
		"allocation":    "queue",
		"resume_window": 90,
		"queue_timeout": 15,
	})
	req, _ := http.NewRequest(http.MethodPut, base+"/api/policy", bytes.NewReader(pol))
	req.Header.Set("Content-Type", "application/json")
	pres, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("put policy: %v", err)
	}
	if pres.StatusCode != http.StatusOK {
		t.Fatalf("put policy status = %d", pres.StatusCode)
	}
	pres.Body.Close()

	var got gateway.PolicyConfig
	getJSON(t, base+"/api/policy", &got)
	if got.Scheduler != "round_robin" || got.Allocation != "queue" || got.ResumeWindow != 90 {
		t.Fatalf("policy not applied: %+v", got)
	}

	stop()

	// Restart on the same state file: the admin changes must survive.
	base2, stop2 := startAdminGateway(t, stateFile)
	defer stop2()
	var list2 []gateway.BackendStatus
	getJSON(t, base2+"/api/backends", &list2)
	if len(list2) != 1 || list2[0].EngineType != "pikafish" || list2[0].Name != "alice-rig" {
		t.Fatalf("backend not persisted: %+v", list2)
	}
	var got2 gateway.PolicyConfig
	getJSON(t, base2+"/api/policy", &got2)
	if got2.Scheduler != "round_robin" || got2.ResumeWindow != 90 {
		t.Fatalf("policy not persisted: %+v", got2)
	}

	// The console is served on the same port.
	res, err = http.Get(base2 + "/")
	if err != nil {
		t.Fatalf("get console: %v", err)
	}
	defer res.Body.Close()
	html, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(html), `<div id="root">`) {
		t.Fatalf("console not served: status=%d len=%d", res.StatusCode, len(html))
	}
}

func TestAdminEngineEditWithoutToken(t *testing.T) {
	base, stop := startAdminGateway(t, filepath.Join(t.TempDir(), "state.json"))
	put := func(cfg gateway.EngineConfig) int {
		t.Helper()
		body, _ := json.Marshal(cfg)
		req, _ := http.NewRequest(http.MethodPut, base+"/api/engine", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("put engine: %v", err)
		}
		if res.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(res.Body)
			t.Logf("put engine %d: %s", res.StatusCode, b)
		}
		res.Body.Close()
		return res.StatusCode
	}

	// No token configured: the operator runs the gateway, so every engine edit
	// (listing, naming, retuning, disabling) is open from the console.
	if code := put(gateway.EngineConfig{Path: testutil.FakeEngine(t), Name: "box-1", Type: "fakefish", MaxSessions: 4}); code != http.StatusOK {
		t.Fatalf("engine edit without token = %d, want 200", code)
	}
	var list []gateway.BackendStatus
	getJSON(t, base+"/api/backends", &list)
	if len(list) != 1 || !list[0].Local || list[0].Name != "box-1" {
		t.Fatalf("local backend not updated: %+v", list)
	}
	// Disabling clears the path but keeps the config and the row, remembering
	// the path to restore.
	var eng gateway.EngineConfig
	getJSON(t, base+"/api/engine", &eng)
	eng.Path = ""
	if code := put(eng); code != http.StatusOK {
		t.Fatalf("disable without token = %d, want 200", code)
	}
	waitRows(t, base, func(l []gateway.BackendStatus) bool {
		return len(l) == 1 && l[0].Local && l[0].Disabled
	}, &list)
	if len(list) != 1 || !list[0].Local || !list[0].Disabled || list[0].Name != "box-1" || list[0].Available {
		t.Fatalf("disabled local backend = %+v", list)
	}
	getJSON(t, base+"/api/engine", &eng)
	if eng.LastPath == "" || eng.MaxSessions != 4 {
		t.Fatalf("disabled engine lost its config: %+v", eng)
	}

	// Switching it back on only needs the remembered path, nothing else; the
	// stale switched-off row must disappear (poll past the console's refresh).
	eng.Path = eng.LastPath
	if code := put(eng); code != http.StatusOK {
		t.Fatalf("enable without token = %d, want 200", code)
	}
	waitRows(t, base, func(l []gateway.BackendStatus) bool {
		return len(l) == 1 && !l[0].Disabled && l[0].Available
	}, &list)
	if len(list) != 1 || list[0].Disabled || !list[0].Available || list[0].Name != "box-1" {
		deadline := time.Now().Add(3 * time.Second)
		for len(list) > 1 && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
			getJSON(t, base+"/api/backends", &list)
		}
		t.Fatalf("re-enabled local backend = %+v", list)
	}
	getJSON(t, base+"/api/engine", &eng)
	if eng.LastPath != "" {
		t.Fatalf("enabled engine still remembers last_path: %+v", eng)
	}

	stop()

	// Once the operator does configure a token, the same edit must present it.
	tokBase, stop2 := startAdminGatewayWithToken(t, "tok")
	defer stop2()
	body, _ := json.Marshal(gateway.EngineConfig{Path: testutil.FakeEngine(t)})
	req, _ := http.NewRequest(http.MethodPut, tokBase+"/api/engine", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("unauth post: %v", err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("engine post on token gateway without token = %d, want 401", res.StatusCode)
	}
}

// waitRows polls /api/backends until the rows match want: route changes land
// asynchronously for connections already in flight.
func waitRows(t *testing.T, base string, want func([]gateway.BackendStatus) bool, list *[]gateway.BackendStatus) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		getJSON(t, base+"/api/backends", list)
		if want(*list) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func startAdminGatewayWithToken(t *testing.T, token string) (string, func()) {
	t.Helper()
	cfg := gateway.DefaultConfig()
	cfg.Listen = "127.0.0.1:0"
	cfg.Token = token
	srv, err := gateway.NewWithState(cfg, testutil.DiscardLog(), "")
	if err != nil {
		t.Fatalf("new gateway: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = srv.ListenAndServe(ctx)
		close(done)
	}()
	addr := testutil.WaitAddr(t, srv.Addr)
	return "http://" + addr, func() {
		cancel()
		_ = srv.Close()
		<-done
	}
}

func TestAdminReservedEndpoints(t *testing.T) {
	base, stop := startAdminGateway(t, "")
	defer stop()
	for _, path := range []string{"/api/billing", "/api/tenants", "/api/guide"} {
		res, err := http.Get(base + path)
		if err != nil {
			t.Fatalf("get %s: %v", path, err)
		}
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s status = %d", path, res.StatusCode)
		}
		res.Body.Close()
	}
}

func getJSON(t *testing.T, url string, v any) {
	t.Helper()
	var lastErr error
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		res, err := http.Get(url)
		if err == nil {
			defer res.Body.Close()
			if res.StatusCode == http.StatusOK {
				if err := json.NewDecoder(res.Body).Decode(v); err == nil {
					return
				} else {
					lastErr = err
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("get %s: %v", url, lastErr)
}
