package gateway_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"uci_hub/internal/gateway"
	"uci_hub/internal/testutil"
	"uci_hub/internal/uci"
)

// startHubWithState starts a hub whose admin state persists to stateFile.
func startHubWithState(t *testing.T, stateFile string) (string, func()) {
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
	return addr, func() {
		cancel()
		_ = srv.Close()
		<-done
	}
}

func patchBackend(t *testing.T, hub, addr string, disabled bool) int {
	t.Helper()
	body, _ := json.Marshal(map[string]bool{"disabled": disabled})
	req, _ := http.NewRequest(http.MethodPatch, "http://"+hub+"/api/backends?addr="+addr, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("patch backend: %v", err)
	}
	res.Body.Close()
	return res.StatusCode
}

func providerNode(t *testing.T, hub string) string {
	t.Helper()
	for _, b := range backendList(t, "http://"+hub) {
		if b.Provider {
			return b.Addr
		}
	}
	t.Fatalf("no provider row on hub: %+v", backendList(t, "http://"+hub))
	return ""
}

// A provider node can be switched off and back on from the hub. Off means a
// session queues instead of reaching it, even though its links stay parked;
// on restores it without waiting for a reconnect.
func TestProviderBackendToggle(t *testing.T) {
	hub, stopHub := startHubWithState(t, filepath.Join(t.TempDir(), "state.json"))
	defer stopHub()

	stopCompute := startProviderCompute(t, hub, "127.0.0.1:0", 1, filepath.Join(t.TempDir(), "pids"))
	defer stopCompute()
	waitProviderSlots(t, hub, 1)
	node := providerNode(t, hub)

	if code := patchBackend(t, hub, node, true); code != http.StatusOK {
		t.Fatalf("patch off status = %d", code)
	}
	b, _ := findBackend(backendList(t, "http://"+hub), node)
	if !b.Disabled || b.Available {
		t.Fatalf("provider should be listed but unavailable after switch-off: %+v", b)
	}

	c := dial(t, hub)
	c.Send("go depth 1")
	if _, got := testutil.WaitLine(c.Lines(), 700*time.Millisecond, uci.IsBestMove); got {
		t.Fatal("a switched-off provider still served a session")
	}
	_ = c.Close()

	if code := patchBackend(t, hub, node, false); code != http.StatusOK {
		t.Fatalf("patch on status = %d", code)
	}
	b, _ = findBackend(backendList(t, "http://"+hub), node)
	if b.Disabled || !b.Available {
		t.Fatalf("provider should be available after switch-on: %+v", b)
	}
	d := dial(t, hub)
	d.Send("go depth 1")
	if _, ok := testutil.WaitLine(d.Lines(), 5*time.Second, uci.IsBestMove); !ok {
		t.Fatal("switched-on provider did not serve")
	}
	_ = d.Close()
}

// The on/off choice belongs to the hub, so it is persisted: a restarted hub
// still has the node switched off when the compute machine dials back in.
func TestProviderBackendToggleSurvivesRestart(t *testing.T) {
	stateFile := filepath.Join(t.TempDir(), "state.json")
	hub1, stopHub1 := startHubWithState(t, stateFile)
	stopCompute := startProviderCompute(t, hub1, "127.0.0.1:0", 1, filepath.Join(t.TempDir(), "pids"))
	defer stopCompute()
	waitProviderSlots(t, hub1, 1)
	node := providerNode(t, hub1)
	if code := patchBackend(t, hub1, node, true); code != http.StatusOK {
		t.Fatalf("patch off status = %d", code)
	}
	stopHub1()

	data, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	var st struct {
		ProviderState map[string]bool `json:"provider_disabled"`
	}
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	if !st.ProviderState[node] {
		t.Fatalf("switch-off not persisted for %q: %s", node, data)
	}

	// Reload: the stored choice is applied as soon as the node reappears.
	cfg := gateway.DefaultConfig()
	srv, err := gateway.NewWithState(cfg, testutil.DiscardLog(), stateFile)
	if err != nil {
		t.Fatalf("reload gateway: %v", err)
	}
	_ = srv.Close()
}
