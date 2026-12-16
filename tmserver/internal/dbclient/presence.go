package dbclient

import (
	"context"
	"fmt"

	dbv1 "github.com/jeanluca/w2pp-openwyd/api/db/v1"
)

// ReportPresence sends the players-in-play count and the peak since the
// previous report (wyd-plataforma #40).
func (c *Client) ReportPresence(ctx context.Context, online, peak int) error {
	resp, err := c.api.ReportPresence(ctx, &dbv1.ReportPresenceRequest{Online: int32(online), Peak: int32(peak)})
	if err != nil {
		return fmt.Errorf("dbclient: report presence: %w", err)
	}
	if !resp.GetOk() {
		return fmt.Errorf("dbclient: report presence rejected")
	}
	return nil
}
