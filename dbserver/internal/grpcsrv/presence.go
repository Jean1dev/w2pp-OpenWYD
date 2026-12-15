package grpcsrv

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	dbv1 "github.com/jeanluca/w2pp-openwyd/api/db/v1"
)

// maxPresence bounds a report: MaxUser is far below it, so anything larger is a bug.
const maxPresence = 100000

// ReportPresence stores tmServer's players-in-play count (wyd-plataforma #40).
func (s *Server) ReportPresence(ctx context.Context, req *dbv1.ReportPresenceRequest) (*dbv1.ReportPresenceResponse, error) {
	online, peak := req.GetOnline(), req.GetPeak()
	if online < 0 || peak < 0 || online > maxPresence || peak > maxPresence {
		return nil, status.Error(codes.InvalidArgument, "invalid presence count")
	}
	if err := s.store.ReportPresence(ctx, online, peak); err != nil {
		return nil, status.Errorf(codes.Internal, "report presence: %v", err)
	}
	return &dbv1.ReportPresenceResponse{Ok: true}, nil
}
