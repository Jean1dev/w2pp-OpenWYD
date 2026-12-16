package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/jeanluca/w2pp-openwyd/internal/domain"
)

// presenceDay is the calendar day the daily peak belongs to.
const presenceDay = `(now() AT TIME ZONE 'America/Sao_Paulo')::date`

// ReportPresence stores the current players-in-play count and folds peak (the
// highest count since the previous report) into today's peak; the first report
// of a new day starts the peak over.
func (s *Store) ReportPresence(ctx context.Context, online, peak int32) error {
	peak = max(peak, online)
	_, err := s.pool.Exec(ctx, `INSERT INTO server_presence (id, online, peak_today, peak_day, updated_at)
		VALUES (1, $1, $2, `+presenceDay+`, now()) ON CONFLICT (id) DO UPDATE SET
		online = EXCLUDED.online,
		peak_today = CASE WHEN server_presence.peak_day = EXCLUDED.peak_day
			THEN GREATEST(server_presence.peak_today, EXCLUDED.peak_today) ELSE EXCLUDED.peak_today END,
		peak_day = EXCLUDED.peak_day,
		updated_at = EXCLUDED.updated_at`, online, peak)
	if err != nil {
		return fmt.Errorf("store: report presence: %w", err)
	}
	return nil
}

// ServerPresence returns the last report. With no report today, the peak is the
// last count, so yesterday's peak never shows as today's.
func (s *Store) ServerPresence(ctx context.Context) (domain.ServerPresence, error) {
	var p domain.ServerPresence
	err := s.pool.QueryRow(ctx, `SELECT online,
		CASE WHEN peak_day = `+presenceDay+` THEN peak_today ELSE online END,
		extract(epoch FROM updated_at)::bigint
		FROM server_presence WHERE id = 1`).Scan(&p.Online, &p.PeakToday, &p.UpdatedAtUnix)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ServerPresence{}, nil
	}
	if err != nil {
		return domain.ServerPresence{}, fmt.Errorf("store: server presence: %w", err)
	}
	return p, nil
}
