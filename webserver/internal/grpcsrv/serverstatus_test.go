package grpcsrv

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	webv1 "github.com/jeanluca/w2pp-openwyd/api/web/v1"
	"github.com/jeanluca/w2pp-openwyd/internal/domain"
)

type fakePresence struct {
	p   domain.ServerPresence
	err error
}

func (f fakePresence) ServerPresence(context.Context) (domain.ServerPresence, error) {
	return f.p, f.err
}

func TestGetServerStatus(t *testing.T) {
	ctx := context.Background()
	resp, err := NewServerStatus(fakePresence{p: domain.ServerPresence{Online: 12, PeakToday: 30, UpdatedAtUnix: 1700000000}}).
		GetServerStatus(ctx, &webv1.GetServerStatusRequest{})
	if err != nil || resp.GetOnline() != 12 || resp.GetPeakToday() != 30 || resp.GetUpdatedAtUnix() != 1700000000 {
		t.Fatalf("status: %v %v", resp, err)
	}
	if _, err := NewServerStatus(fakePresence{err: errors.New("down")}).GetServerStatus(ctx, &webv1.GetServerStatusRequest{}); status.Code(err) != codes.Internal {
		t.Fatalf("store error: %v", err)
	}
}
