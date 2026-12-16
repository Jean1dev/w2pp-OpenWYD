package dbclient

import (
	"context"
	"testing"

	"google.golang.org/grpc"

	dbv1 "github.com/jeanluca/w2pp-openwyd/api/db/v1"
)

func (f *fakeAPI) ReportPresence(_ context.Context, req *dbv1.ReportPresenceRequest, _ ...grpc.CallOption) (*dbv1.ReportPresenceResponse, error) {
	f.presenceReq = req
	return &dbv1.ReportPresenceResponse{Ok: f.presenceOK}, nil
}

func TestReportPresence(t *testing.T) {
	api := &fakeAPI{presenceOK: true}
	c := newClient(api)
	if err := c.ReportPresence(context.Background(), 3, 8); err != nil {
		t.Fatal(err)
	}
	if api.presenceReq.GetOnline() != 3 || api.presenceReq.GetPeak() != 8 {
		t.Fatalf("request: %+v", api.presenceReq)
	}
	api.presenceOK = false
	if err := c.ReportPresence(context.Background(), 3, 8); err == nil {
		t.Fatal("rejection ignored")
	}
}
