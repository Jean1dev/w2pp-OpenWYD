//go:build integration

package store

import "testing"

func TestServerPresence(t *testing.T) {
	s, ctx := freshStore(t)
	if p, err := s.ServerPresence(ctx); err != nil || p.UpdatedAtUnix != 0 || p.Online != 0 {
		t.Fatalf("never reported: %+v %v", p, err)
	}
	if err := s.ReportPresence(ctx, 4, 9); err != nil {
		t.Fatal(err)
	}
	if err := s.ReportPresence(ctx, 2, 3); err != nil {
		t.Fatal(err)
	}
	p, err := s.ServerPresence(ctx)
	if err != nil || p.Online != 2 || p.PeakToday != 9 || p.UpdatedAtUnix == 0 {
		t.Fatalf("same day keeps the peak: %+v %v", p, err)
	}
	// A report from a new day starts the peak over.
	if _, err := s.pool.Exec(ctx, `UPDATE server_presence SET peak_day = peak_day - 1`); err != nil {
		t.Fatal(err)
	}
	if p, err := s.ServerPresence(ctx); err != nil || p.PeakToday != 2 {
		t.Fatalf("yesterday's peak shown as today's: %+v %v", p, err)
	}
	if err := s.ReportPresence(ctx, 5, 6); err != nil {
		t.Fatal(err)
	}
	if p, err := s.ServerPresence(ctx); err != nil || p.Online != 5 || p.PeakToday != 6 {
		t.Fatalf("new day: %+v %v", p, err)
	}
}
