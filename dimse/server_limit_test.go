package dimse

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/codeninja55/go-radx/dimse/pdu"
)

// TestServerOverLimitRejectsWithLocalLimitExceeded proves an association attempted while every
// WithMaxAssociations slot is in use is answered with an A-ASSOCIATE-RJ carrying rejected-transient,
// service-provider (presentation related function), local-limit-exceeded (PS3.8 Table 9-21), not a
// bare transport close. It also proves the rejected attempts neither consume nor leak a slot: once
// the held association is released, exactly one new association is accepted and the next is again
// rejected.
func TestServerOverLimitRejectsWithLocalLimitExceeded(t *testing.T) {
	h := &serverTestHandler{echoStatus: StatusEchoSuccess}
	srv, _ := startServer(t, h, WithMaxAssociations(1))

	scu, err := NewAE(AETitle("RADX-SCU"))
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	addr := srv.Addr().String()

	held, err := scu.Associate(ctx, addr, AETitle("RADX-SCP"), VerificationContexts())
	if err != nil {
		t.Fatalf("first Associate: %v", err)
	}

	for i := range 3 {
		waitRejectionPoolIdle(t, srv)
		assoc, err := scu.Associate(ctx, addr, AETitle("RADX-SCP"), VerificationContexts())
		if err == nil {
			_ = assoc.Abort(ctx)
			t.Fatalf("attempt %d: Associate over the limit succeeded, want an A-ASSOCIATE-RJ", i)
		}
		assertLocalLimitRejection(t, err)
	}

	if err := held.Release(ctx); err != nil {
		t.Fatalf("Release held association: %v", err)
	}

	// The held slot is freed when the server's association goroutine returns, which can trail the
	// client-side Release; retry only on the transient local-limit rejection.
	var next *Association
	deadline := time.Now().Add(5 * time.Second)
	for {
		waitRejectionPoolIdle(t, srv)
		next, err = scu.Associate(ctx, addr, AETitle("RADX-SCP"), VerificationContexts())
		if err == nil {
			break
		}
		assertLocalLimitRejection(t, err)
		if time.Now().After(deadline) {
			t.Fatalf("no association accepted after the held one was released (last error: %v)", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if status, err := next.Echo(ctx); err != nil || !status.IsSuccess() {
		t.Fatalf("Echo on the association accepted after release = %v, %v; want success", status, err)
	}

	waitRejectionPoolIdle(t, srv)
	_, err = scu.Associate(ctx, addr, AETitle("RADX-SCP"), VerificationContexts())
	if err == nil {
		t.Fatal("a second association was accepted with WithMaxAssociations(1); a rejected attempt leaked a slot")
	}
	assertLocalLimitRejection(t, err)
	_ = next.Release(ctx)
}

// waitRejectionPoolIdle waits until no goroutine is answering an over-limit peer. A rejection
// closes its connection before it returns its slot in the rejection pool, and a Server whose pool
// is full drops the next over-limit connection with no reply. A test that expects a rejection for
// its next attempt therefore waits for the previous one to return its slot.
func waitRejectionPoolIdle(t *testing.T, srv *Server) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(srv.rejectSem) > 0 {
		if time.Now().After(deadline) {
			t.Fatal("the rejection pool did not become idle within 5s")
		}
		time.Sleep(time.Millisecond)
	}
}

// TestServerOverLimitSilentPeerIsDropped proves a peer that connects while the server is at its
// association limit but never sends an A-ASSOCIATE-RQ is dropped once the ACSE timeout elapses, so a
// silent peer cannot hold the rejection path open.
func TestServerOverLimitSilentPeerIsDropped(t *testing.T) {
	const acseTimeout = 300 * time.Millisecond

	ae, err := NewAE(AETitle("RADX-SCP"), WithACSETimeout(acseTimeout))
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	h := &serverTestHandler{echoStatus: StatusEchoSuccess}
	srv := NewServer(ae, echoAndStorageContexts(), h, WithMaxAssociations(1))
	served := make(chan error, 1)
	go func() { served <- srv.ListenAndServe(context.Background(), "127.0.0.1:0") }()
	waitForAddr(t, srv)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		<-served
	})

	scu, err := NewAE(AETitle("RADX-SCU"))
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	held, err := scu.Associate(ctx, srv.Addr().String(), AETitle("RADX-SCP"), VerificationContexts())
	if err != nil {
		t.Fatalf("first Associate: %v", err)
	}
	defer func() { _ = held.Release(ctx) }()

	raw, err := net.Dial("tcp", srv.Addr().String())
	if err != nil {
		t.Fatalf("raw Dial: %v", err)
	}
	defer func() { _ = raw.Close() }()

	start := time.Now()
	_ = raw.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 64)
	for {
		if _, err := raw.Read(buf); err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				t.Fatal("server did not drop a silent over-limit peer within 5s")
			}
			break
		}
	}
	if elapsed := time.Since(start); elapsed < acseTimeout/2 {
		t.Errorf("silent over-limit peer dropped after %s, before the ACSE timeout %s", elapsed, acseTimeout)
	}
}

func assertLocalLimitRejection(t *testing.T, err error) {
	t.Helper()
	ae, ok := errors.AsType[*AssociationError](err)
	if !ok {
		t.Fatalf("error = %T (%v), want *AssociationError", err, err)
	}
	if ae.Kind != AssociationRejected {
		t.Fatalf("association error kind = %s (%v), want rejected", ae.Kind, err)
	}
	if ae.Result != pdu.AssociateRJResultTransient ||
		ae.Source != pdu.AssociateRJSourceServiceProviderPresentation ||
		ae.Reason != pdu.AssociateRJReasonLocalLimitExceeded {
		t.Fatalf("rejection result/source/reason = %d/%d/%d, want 2/3/2 (rejected-transient, "+
			"service-provider presentation, local-limit-exceeded)", ae.Result, ae.Source, ae.Reason)
	}
}
