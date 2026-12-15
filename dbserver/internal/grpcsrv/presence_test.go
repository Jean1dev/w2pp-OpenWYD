package grpcsrv

import (
	"context"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	dbv1 "github.com/jeanluca/w2pp-openwyd/api/db/v1"
)

func (f *fakeStore) ReportPresence(_ context.Context, online, peak int32) error {
	f.presence = [2]int32{online, peak}
	return nil
}

func TestReportPresence(t *testing.T) {
	f := &fakeStore{}
	s := New(f)
	ctx := context.Background()
	resp, err := s.ReportPresence(ctx, &dbv1.ReportPresenceRequest{Online: 3, Peak: 7})
	if err != nil || !resp.GetOk() || f.presence != [2]int32{3, 7} {
		t.Fatalf("report: %v %v %v", resp, err, f.presence)
	}
	for _, bad := range []*dbv1.ReportPresenceRequest{{Online: -1}, {Peak: -1}, {Online: maxPresence + 1}} {
		if _, err := s.ReportPresence(ctx, bad); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("%v: %v", bad, err)
		}
	}
}
