package gateway

import "testing"

func mkBackends(addrs ...string) []*Backend {
	out := make([]*Backend, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, &Backend{cfg: BackendConfig{Addr: a, EngineType: "fakefish", Weight: 1}})
	}
	return out
}

func TestRoundRobinScheduler(t *testing.T) {
	sched, err := NewScheduler("round_robin")
	if err != nil {
		t.Fatal(err)
	}
	bs := mkBackends("a", "b")
	seen := map[string]int{}
	for i := 0; i < 6; i++ {
		b := sched.Pick(bs, "")
		if b == nil {
			t.Fatal("nil pick")
		}
		seen[b.Addr()]++
	}
	if seen["a"] != 3 || seen["b"] != 3 {
		t.Fatalf("distribution = %v", seen)
	}
}

func TestLeastLoadScheduler(t *testing.T) {
	sched, _ := NewScheduler("least_load")
	bs := mkBackends("a", "b")
	bs[0].TryAcquire()
	bs[0].TryAcquire()
	bs[1].TryAcquire()
	if got := sched.Pick(bs, "").Addr(); got != "b" {
		t.Fatalf("picked %s, want b", got)
	}
	bs[0].cfg.MaxSessions = 2
	bs[1].cfg.MaxSessions = 1
	// b is full; a is at its limit too (2/2).
	if got := sched.Pick(bs, ""); got != nil {
		t.Fatalf("picked %v, want nil", got)
	}
}

func TestAffinityScheduler(t *testing.T) {
	sched, _ := NewScheduler("affinity")
	bs := mkBackends("a", "b")
	bs[0].cfg.EngineType = "pikafish"
	bs[1].cfg.EngineType = "stockfish"
	for i := 0; i < 4; i++ {
		if got := sched.Pick(bs, "stockfish").Addr(); got != "b" {
			t.Fatalf("picked %s, want b", got)
		}
	}
	if got := sched.Pick(bs, "unknown"); got == nil {
		t.Fatal("affinity should fall back to any backend")
	}
}

func TestWeightedSchedulerSkipsFull(t *testing.T) {
	sched, _ := NewScheduler("weighted")
	bs := mkBackends("a", "b")
	bs[0].cfg.MaxSessions = 1
	bs[0].TryAcquire()
	for i := 0; i < 10; i++ {
		if got := sched.Pick(bs, "").Addr(); got != "b" {
			t.Fatalf("picked full backend %s", got)
		}
	}
}

func TestUnknownScheduler(t *testing.T) {
	if _, err := NewScheduler("nope"); err == nil {
		t.Fatal("expected error")
	}
}
