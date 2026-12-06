package dimse

import (
	"context"
	"crypto/tls"
	"errors"
	"iter"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codeninja55/go-radx/dicom"
	"github.com/codeninja55/go-radx/dimse/acse"
	"github.com/codeninja55/go-radx/dimse/dul"
	"github.com/codeninja55/go-radx/dimse/pdu"
)

// TestStoreHandlerPanicStatusCode pins the wire value: 0xC211 is in the "Error: Cannot understand"
// Cxxx range of PS3.4 Table B.2-1 and matches the code pynetdicom sends when its C-STORE handler
// raises.
func TestStoreHandlerPanicStatusCode(t *testing.T) {
	if StatusStoreHandlerPanic.Code != 0xC211 {
		t.Fatalf("StatusStoreHandlerPanic = 0x%04X, want 0xC211", StatusStoreHandlerPanic.Code)
	}
	if !StatusStoreHandlerPanic.IsFailure() || StatusStoreHandlerPanic.Meaning() != "Cannot Understand" {
		t.Fatalf("StatusStoreHandlerPanic = %s, want a Cannot Understand failure", StatusStoreHandlerPanic)
	}
}

// lateFindHandler yields one match, then blocks ignoring its context until release is closed, then
// panics: an iterator that outlives Shutdown.
type lateFindHandler struct {
	started chan struct{}
	release chan struct{}
	done    atomic.Bool
}

func (h *lateFindHandler) Find(context.Context, *dicom.DataSet, QueryLevel, OpInfo) iter.Seq2[Status, *dicom.DataSet] {
	return func(yield func(Status, *dicom.DataSet) bool) {
		defer h.done.Store(true)
		match := dicom.NewDataSet()
		match.SetString(dicom.TagStudyInstanceUID, "1.2.826.0.1.3680043.10.999.4")
		if !yield(StatusFindPending, match) {
			return
		}
		close(h.started)
		<-h.release
		panic(syntheticPanic)
	}
}

// TestServerShutdownJoinsMatchPumpAndStopsReports covers a C-FIND iterator that ignores its context
// and panics after Shutdown's deadline. Shutdown must not report a clean stop while the iterator is
// still running, and the error handler (or the default log) must not be called after Shutdown has
// returned.
func TestServerShutdownJoinsMatchPumpAndStopsReports(t *testing.T) {
	out := captureDefaultLog(t)
	var shutdownReturned atomic.Bool
	var lateCalls atomic.Int32
	h := &lateFindHandler{started: make(chan struct{}), release: make(chan struct{})}
	ae, err := NewAE(AETitle("RADX-SCP"))
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	srv := NewServer(ae, verificationStorageAndQueryContexts(), h, WithErrorHandler(func(error, ServerErrorInfo) {
		if shutdownReturned.Load() {
			lateCalls.Add(1)
		}
	}))
	served := make(chan error, 1)
	go func() { served <- srv.ListenAndServe(context.Background(), "127.0.0.1:0") }()
	waitForAddr(t, srv)

	scu, err := NewAE(AETitle("RADX-SCU"))
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	assoc, err := scu.Associate(ctx, srv.Addr().String(), AETitle("RADX-SCP"), QueryRetrieveContexts())
	if err != nil {
		t.Fatalf("Associate: %v", err)
	}
	query := dicom.NewDataSet()
	query.SetString(dicom.TagStudyInstanceUID, "")
	go func() {
		for range assoc.Find(ctx, query, QueryLevelStudy) {
		}
	}()
	<-h.started

	short, shortCancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer shortCancel()
	if err := srv.Shutdown(short); err == nil {
		t.Error("Shutdown returned nil while a C-FIND iterator was still running")
	}
	shutdownReturned.Store(true)
	before := out.String()
	close(h.release)

	final, finalCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer finalCancel()
	if err := srv.Shutdown(final); err != nil {
		t.Fatalf("second Shutdown: %v", err)
	}
	<-served
	if !h.done.Load() {
		t.Error("Shutdown returned nil before the C-FIND iterator finished")
	}
	if n := lateCalls.Load(); n != 0 {
		t.Errorf("error handler called %d times after Shutdown returned", n)
	}
	if after := out.String(); after != before {
		t.Errorf("default log written after Shutdown returned:\n%s", after[len(before):])
	}
}

// panickingTLSServer builds a TLS Server whose GetCertificate panics on its first call and serves
// normally afterwards. It returns the Server, the client TLS config and the reported errors.
func panickingTLSServer(t *testing.T, opts ...ServerOption) (*Server, *tls.Config, chan reportedError) {
	t.Helper()
	cert, pool := selfSignedCert(t)
	var calls atomic.Int32
	serverTLS := &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			if calls.Add(1) == 1 {
				panic(syntheticPanic)
			}
			return &cert, nil
		},
	}
	reported, hook := collectServerErrors()
	ae, err := NewAE(AETitle("RADX-SCP"), WithTLS(serverTLS))
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	srv := NewServer(ae, echoAndStorageContexts(), &serverTestHandler{echoStatus: StatusEchoSuccess}, append(opts, hook)...)
	served := make(chan error, 1)
	go func() { served <- srv.ListenAndServe(context.Background(), "127.0.0.1:0") }()
	waitForAddr(t, srv)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		<-served
	})
	return srv, &tls.Config{RootCAs: pool, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS12}, reported
}

func assertReportedPanic(t *testing.T, reported chan reportedError) {
	t.Helper()
	got := awaitReported(t, reported)
	if hp, ok := errors.AsType[*HandlerPanicError](got.err); !ok || hp.Value != syntheticPanic {
		t.Fatalf("reported %T %v, want *HandlerPanicError with the synthetic value", got.err, got.err)
	}
}

// TestServerTLSCallbackPanicIsContained covers a tls.Config callback that panics during the
// server-side handshake. The panic must end only that connection: it is reported, and the next
// association is served.
func TestServerTLSCallbackPanicIsContained(t *testing.T) {
	srv, clientTLS, reported := panickingTLSServer(t)
	addr := srv.Addr().String()
	scu, err := NewAE(AETitle("RADX-SCU"), WithTLS(clientTLS))
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if assoc, err := scu.Associate(ctx, addr, AETitle("RADX-SCP"), VerificationContexts()); err == nil {
		_ = assoc.Abort(ctx)
		t.Fatal("Associate succeeded although the server's certificate callback panicked")
	}
	assertReportedPanic(t, reported)

	assoc, err := scu.Associate(ctx, addr, AETitle("RADX-SCP"), VerificationContexts())
	if err != nil {
		t.Fatalf("Associate after the callback panic: %v", err)
	}
	mustEcho(t, ctx, assoc, "the association after the TLS callback panic")
	_ = assoc.Release(ctx)
}

// TestServerTLSCallbackPanicOnRejectPathIsContained covers the same panic on a connection that
// arrives while every association slot is in use, where the handshake runs on the rejection path.
func TestServerTLSCallbackPanicOnRejectPathIsContained(t *testing.T) {
	srv, clientTLS, reported := panickingTLSServer(t, WithMaxAssociations(1))
	addr := srv.Addr().String()
	scu, err := NewAE(AETitle("RADX-SCU"), WithTLS(clientTLS))
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// A raw connection holds the only slot without handshaking, so the next connection's handshake
	// (the one whose certificate callback panics) runs on the rejection path.
	holder := holdSlotWithoutHandshake(t, srv)
	defer func() { _ = holder.Close() }()
	if assoc, err := scu.Associate(ctx, addr, AETitle("RADX-SCP"), VerificationContexts()); err == nil {
		_ = assoc.Abort(ctx)
		t.Fatal("Associate succeeded although the server's certificate callback panicked")
	}
	assertReportedPanic(t, reported)

	// The server still answers the next over-limit association with the usual rejection.
	waitRejectionPoolIdle(t, srv)
	_, err = scu.Associate(ctx, addr, AETitle("RADX-SCP"), VerificationContexts())
	assertLocalLimitRejection(t, err)
}

// holdSlotWithoutHandshake opens a raw TCP connection that takes the server's only association slot
// and never starts a TLS handshake, so the next connection runs on the rejection path. The slot is
// held until the connection closes or the negotiation bound expires. It returns once the accept loop
// has taken every slot, observed on the Server's capacity semaphore.
func holdSlotWithoutHandshake(t *testing.T, srv *Server) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", srv.Addr().String())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(srv.sem) < cap(srv.sem) {
		if time.Now().After(deadline) {
			_ = c.Close()
			t.Fatal("the accept loop did not take the slot within 5s")
		}
		time.Sleep(time.Millisecond)
	}
	return c
}

// TestServerOverLimitSilentPeerDroppedWithoutACSETimeout covers the rejection path with the ACSE
// timeout disabled: a peer that connects while the server is full and sends nothing must still be
// dropped, so it cannot hold a rejection slot and goroutine until Shutdown.
func TestServerOverLimitSilentPeerDroppedWithoutACSETimeout(t *testing.T) {
	ae, err := NewAE(AETitle("RADX-SCP"), WithACSETimeout(0))
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	srv := NewServer(ae, echoAndStorageContexts(), &serverTestHandler{echoStatus: StatusEchoSuccess}, WithMaxAssociations(1))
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
	_ = raw.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 64)
	for {
		if _, err := raw.Read(buf); err != nil {
			if ne, ok := errors.AsType[net.Error](err); ok && ne.Timeout() {
				t.Fatal("server did not drop a silent over-limit peer within 5s with the ACSE timeout disabled")
			}
			break
		}
	}
}

// panicEchoHandler panics on every C-ECHO.
type panicEchoHandler struct{}

func (panicEchoHandler) Echo(context.Context, OpInfo) Status { panic(syntheticPanic) }

// TestAbortAfterPanicBoundedWithoutACSETimeout covers the A-ABORT the Server sends after a handler
// panic, with the ACSE timeout disabled, to a peer that has stopped reading. Over a synchronous pipe
// the write can never complete; the association goroutine must return anyway.
func TestAbortAfterPanicBoundedWithoutACSETimeout(t *testing.T) {
	_ = captureDefaultLog(t)
	serverSide, clientSide := net.Pipe()
	defer func() { _ = clientSide.Close() }()
	defer func() { _ = serverSide.Close() }()

	params := acse.AcceptParams{
		CalledAETitle: "RADX-SCP",
		MaxPDULength:  16384,
		Supported:     toSupportedContexts(echoAndStorageContexts()),
	}
	done := make(chan error, 1)
	go func() {
		done <- dispatchAssociation(context.Background(), dul.NewConn(serverSide, 0), params,
			0, 0, defaultReceiveLimits(), panicEchoHandler{}, moveSupport{}, faultSink{report: func(error, ServerErrorInfo) {}})
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	clientConn := dul.NewConn(clientSide, 0)
	req, err := acse.Associate(ctx, clientConn, acse.Request{
		CalledAETitle:  "RADX-SCP",
		CallingAETitle: "RADX-SCU",
		MaxPDULength:   16384,
		Contexts: []pdu.PresentationContextRQ{{
			ID: 1, AbstractSyntax: string(verificationSOPClass), TransferSyntaxes: []string{string(dicom.ImplicitVRLittleEndian)},
		}},
	})
	if err != nil {
		t.Fatalf("Associate over the pipe: %v", err)
	}
	cmd, err := CommandSet{
		CommandField:        CommandCEchoRQ,
		MessageID:           1,
		AffectedSOPClassUID: dicom.UID(verificationSOPClass),
		CommandDataSetType:  CommandDataSetNotPresent,
	}.Encode()
	if err != nil {
		t.Fatalf("encode C-ECHO-RQ: %v", err)
	}
	if _, _, err := req.Machine().Apply(dul.Evt9); err != nil {
		t.Fatalf("advance SCU machine: %v", err)
	}
	if err := clientConn.WritePDU(ctx, &pdu.DataTF{Items: []pdu.PresentationDataValue{{
		PresentationContextID: 1,
		MessageControlHeader:  pdu.MakeControlHeader(true, true),
		Data:                  cmd,
	}}}); err != nil {
		t.Fatalf("write C-ECHO-RQ: %v", err)
	}
	// The client never reads again, so the A-ABORT after the panic cannot be written.
	select {
	case err := <-done:
		if _, ok := errors.AsType[*HandlerPanicError](err); !ok {
			t.Errorf("dispatchAssociation = %v, want *HandlerPanicError", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("dispatchAssociation did not return within 5s: the A-ABORT after a panic is unbounded")
	}
}
