package handler

import (
	"context"
	"time"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// Players-online report for the portal (wyd-plataforma #40). Sessions live only
// in this loop, so once a minute the count goes to dbServer, which keeps it for
// web-api. A failed report is just logged: the next one replaces it.
const (
	presenceInterval  = time.Minute
	presenceIOTimeout = 5 * time.Second
)

// presenceReporter is optional on world.Persistence: the dbServer client has it,
// the development no-op backend and test fakes do not.
type presenceReporter interface {
	ReportPresence(ctx context.Context, online, peak int) error
}

type presenceRuntime struct {
	busy   bool
	nextAt time.Time
	peak   int // highest count since the last report
}

// countPlayers counts the sessions in play (character in the world).
func countPlayers(w *world.World) int {
	n := 0
	w.ForEachPlayer(func(*world.Session, *world.Entity) { n++ })
	return n
}

func (d *Dispatcher) tickPresence(w *world.World) {
	online := countPlayers(w)
	d.presence.peak = max(d.presence.peak, online)
	now := d.now()
	if d.presence.busy || now.Before(d.presence.nextAt) {
		return
	}
	r, ok := w.Persistence().(presenceReporter)
	if !ok {
		return
	}
	peak := d.presence.peak
	d.presence.busy = true
	d.presence.nextAt = now.Add(presenceInterval)
	d.presence.peak = online
	w.GoDetached(func() func(*world.World) {
		ctx, cancel := context.WithTimeout(context.Background(), presenceIOTimeout)
		defer cancel()
		err := r.ReportPresence(ctx, online, peak)
		return func(*world.World) {
			d.presence.busy = false
			if err != nil {
				// Keep the unreported peak for the next attempt.
				d.presence.peak = max(d.presence.peak, peak)
				d.log.Warn("report presence failed; will retry", "online", online, "err", err)
			}
		}
	})
}
