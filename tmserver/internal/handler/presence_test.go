package handler

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// This lock belongs to the fake storage backend, never to world state.
type presenceStore struct {
	world.NopPersistence
	mu      sync.Mutex
	reports [][2]int
	fail    int
}

func (p *presenceStore) ReportPresence(_ context.Context, online, peak int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fail > 0 {
		p.fail--
		return errors.New("db unavailable")
	}
	p.reports = append(p.reports, [2]int{online, peak})
	return nil
}

func (p *presenceStore) snapshot() [][2]int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([][2]int(nil), p.reports...)
}

func TestPresenceReportsOncePerMinute(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.Local)
	p := &presenceStore{fail: 1}
	d, w, _ := startKefraLoop(t, p, &now)

	// First report fails; the peak seen before it must survive for the retry.
	runInLoop(t, w, func() {
		d.presence.peak = 7
		d.tickPresence(w)
	})
	awaitKefraLoop(t, w, func() bool { return !d.presence.busy })
	runInLoop(t, w, func() {
		d.tickPresence(w) // within the minute: no new report
		if d.presence.peak != 7 {
			t.Errorf("failed report lost the peak: %d", d.presence.peak)
		}
		now = now.Add(presenceInterval)
		d.tickPresence(w)
	})
	awaitKefraLoop(t, w, func() bool { return !d.presence.busy })
	if got := p.snapshot(); len(got) != 1 || got[0] != [2]int{0, 7} {
		t.Fatalf("reports=%v", got)
	}
	runInLoop(t, w, func() {
		if d.presence.peak != 0 {
			t.Errorf("peak not reset after a report: %d", d.presence.peak)
		}
		now = now.Add(presenceInterval - time.Second)
		d.tickPresence(w)
	})
	if got := p.snapshot(); len(got) != 1 {
		t.Fatalf("reported before the interval: %v", got)
	}
}

func TestPresenceSkipsBackendWithoutReporter(t *testing.T) {
	now := time.Now()
	d, w, _ := startKefraLoop(t, world.NopPersistence{}, &now)
	runInLoop(t, w, func() {
		d.tickPresence(w)
		if d.presence.busy {
			t.Error("no-op backend started a report")
		}
	})
}
