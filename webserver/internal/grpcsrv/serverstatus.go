package grpcsrv

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	webv1 "github.com/jeanluca/w2pp-openwyd/api/web/v1"
	"github.com/jeanluca/w2pp-openwyd/internal/domain"
)

// PresenceStore reads the players-online report (satisfied by *store.Store).
type PresenceStore interface {
	ServerPresence(ctx context.Context) (domain.ServerPresence, error)
}

// ServerStatusServer implements webv1.ServerStatusServiceServer (wyd-plataforma #40).
type ServerStatusServer struct {
	webv1.UnimplementedServerStatusServiceServer
	store PresenceStore
}

// NewServerStatus builds the public ServerStatusService over the store.
func NewServerStatus(s PresenceStore) *ServerStatusServer { return &ServerStatusServer{store: s} }

// GetServerStatus returns the last players-online report tmServer sent.
func (s *ServerStatusServer) GetServerStatus(ctx context.Context, _ *webv1.GetServerStatusRequest) (*webv1.GetServerStatusResponse, error) {
	p, err := s.store.ServerPresence(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "server status: %v", err)
	}
	return &webv1.GetServerStatusResponse{Online: p.Online, PeakToday: p.PeakToday, UpdatedAtUnix: p.UpdatedAtUnix}, nil
}
