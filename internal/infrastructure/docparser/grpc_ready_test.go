package docparser

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"google.golang.org/grpc"
	pb "knowledge-base-core/docreader/proto"
	secutils "knowledge-base-core/internal/utils"
)

func probeReaderReady(reader *GRPCDocumentReader) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	return reader.Ready(ctx)
}

func waitReady(t *testing.T, reader *GRPCDocumentReader, want bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for probeReaderReady(reader) != want {
		if time.Now().After(deadline) {
			t.Fatalf("Ready() did not become %v before deadline", want)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func startReadyStub(t *testing.T, unimpl bool) (string, *grpc.Server, net.Listener) {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	stub := &stubReconnectGRPCServer{listEnginesUnimpl: unimpl}
	srv := grpc.NewServer()
	pb.RegisterDocReaderServer(srv, stub)
	go func() { _ = srv.Serve(lis) }()
	return lis.Addr().String(), srv, lis
}

func TestGRPCDocumentReaderReadyReflectsRemoteAvailability(t *testing.T) {
	addr, srv, lis := startReadyStub(t, false)
	reader, err := NewGRPCDocumentReader(addr)
	if err != nil {
		t.Fatalf("NewGRPCDocumentReader: %v", err)
	}
	t.Cleanup(func() { _ = reader.Close() })
	waitReady(t, reader, true)

	srv.Stop()
	_ = lis.Close()
	waitReady(t, reader, false)
	if !reader.IsConnected() {
		t.Fatal("IsConnected() reports configured connection; Ready() carries live health")
	}
}

func TestGRPCDocumentReaderReadyAcceptsLegacyUnimplementedProbe(t *testing.T) {
	addr, srv, lis := startReadyStub(t, true)
	t.Cleanup(func() {
		srv.Stop()
		_ = lis.Close()
	})
	reader, err := NewGRPCDocumentReader(addr)
	if err != nil {
		t.Fatalf("NewGRPCDocumentReader: %v", err)
	}
	t.Cleanup(func() { _ = reader.Close() })
	waitReady(t, reader, true)
}

func TestHTTPDocumentReaderReadyProbesRemote(t *testing.T) {
	secutils.SetSSRFWhitelistFromRaw("127.0.0.1")
	t.Cleanup(secutils.ResetSSRFWhitelistForTest)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != PathListEngines {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"engines":[]}`))
	}))
	reader, err := NewHTTPDocumentReader(srv.URL)
	if err != nil {
		t.Fatalf("NewHTTPDocumentReader: %v", err)
	}
	probe := func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		return reader.Ready(ctx)
	}
	if !probe() {
		t.Fatal("Ready() = false for reachable HTTP docreader")
	}
	srv.Close()
	deadline := time.Now().Add(3 * time.Second)
	for probe() {
		if time.Now().After(deadline) {
			t.Fatal("Ready() stayed true after HTTP docreader stopped")
		}
		time.Sleep(25 * time.Millisecond)
	}
}
