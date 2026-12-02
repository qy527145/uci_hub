package gateway

import (
	"encoding/json"
	"log/slog"
	"os"
	"sync"
	"time"

	"uci_hub/internal/protocol"
	"uci_hub/internal/uci"
)

// sessionUsage accumulates Gateway-side metering. All access happens under
// Session.mu (or before the session is shared).
type sessionUsage struct {
	goCount    int
	bestMoves  int
	searchMS   int64
	goStarted  time.Time
	createdAt  time.Time
	lastActive time.Time
}

func (u *sessionUsage) input(line string) {
	now := time.Now()
	u.lastActive = now
	if uci.Classify(line) == uci.Go {
		u.goCount++
		u.goStarted = now
	}
}

func (u *sessionUsage) output(line string) {
	u.lastActive = time.Now()
	if uci.IsBestMove(line) {
		u.bestMoves++
		if !u.goStarted.IsZero() {
			u.searchMS += time.Since(u.goStarted).Milliseconds()
			u.goStarted = time.Time{}
		}
	}
}

func (u *sessionUsage) report(sessionID, engineType string, now time.Time) protocol.Usage {
	search := u.searchMS
	if !u.goStarted.IsZero() {
		search += time.Since(u.goStarted).Milliseconds()
	}
	return protocol.Usage{
		GoCount:    u.goCount,
		BestMoves:  u.bestMoves,
		SearchMS:   search,
		SessionMS:  now.Sub(u.createdAt).Milliseconds(),
		SessionID:  sessionID,
		EngineType: engineType,
	}
}

// biller writes usage records when billing is enabled.
type biller struct {
	enabled bool
	meter   string
	file    string
	log     *slog.Logger

	mu sync.Mutex
}

func newBiller(cfg BillingConfig, log *slog.Logger) *biller {
	if log == nil {
		log = slog.Default()
	}
	meter := cfg.Metering
	if meter == "" {
		meter = "duration"
	}
	return &biller{enabled: cfg.Enabled, meter: meter, file: cfg.File, log: log}
}

func (b *biller) record(u protocol.Usage) {
	if !b.enabled {
		return
	}
	u.Meter = b.meter
	data, err := json.Marshal(u)
	if err != nil {
		b.log.Error("gateway: encode usage", "err", err)
		return
	}
	if b.file == "" {
		b.log.Info("gateway: usage", "record", string(data))
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	f, err := os.OpenFile(b.file, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		b.log.Error("gateway: open usage file", "path", b.file, "err", err)
		return
	}
	defer f.Close()
	if _, err := f.Write(append(data, '\n')); err != nil {
		b.log.Error("gateway: write usage file", "path", b.file, "err", err)
	}
}
