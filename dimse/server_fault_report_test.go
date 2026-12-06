package dimse

import (
	"bytes"
	"context"
	"log"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codeninja55/go-radx/dicom"
	"github.com/codeninja55/go-radx/dimse/acse"
	"github.com/codeninja55/go-radx/dimse/dul"
	"github.com/codeninja55/go-radx/dimse/pdu"
)

// hookPanicValue is the type a test error handler panics with, so a test can check the default log
// names the type but never the value.
type hookPanicValue struct{ detail string }

// lockedBuffer is a log destination safe for the concurrent writes of the server goroutines.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// captureDefaultLog redirects the standard library logger for the test and restores it afterwards.
func captureDefaultLog(t *testing.T) *lockedBuffer {
	t.Helper()
	out := &lockedBuffer{}
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(out)
	t.Cleanup(func() {
		log.SetOutput(prevOut)
		log.SetFlags(prevFlags)
	})
	return out
}

// sendUndecodableStore writes a C-STORE-RQ whose data set overruns its declared length.
func sendUndecodableStore(ctx context.Context, t *testing.T, assoc *Association, pcID uint8, ts dicom.TransferSyntax, msgID uint16) {
	t.Helper()
	cmdBytes, err := CommandSet{
		CommandField:           CommandCStoreRQ,
		MessageID:              msgID,
		AffectedSOPClassUID:    dicom.UID(ctImageStorage),
		AffectedSOPInstanceUID: "1.2.3.4.5",
		Priority:               PriorityMedium,
		CommandDataSetType:     CommandDataSetPresent,
	}.Encode()
	if err != nil {
		t.Fatalf("encode command: %v", err)
	}
	writeRawPDVs(ctx, t, assoc,
		pdu.PresentationDataValue{PresentationContextID: pcID, MessageControlHeader: pdu.MakeControlHeader(true, true), Data: cmdBytes},
		pdu.PresentationDataValue{PresentationContextID: pcID, MessageControlHeader: pdu.MakeControlHeader(false, true), Data: overrunDataSet(t, ts)},
	)
}

// TestServerErrorHandlerPanicIsContained covers an error handler that panics: the panic must not end
// the process or the association. The C-STORE is still answered, the association still carries a
// C-ECHO, and the default log names the panic value's type but never the value.
func TestServerErrorHandlerPanicIsContained(t *testing.T) {
	out := captureDefaultLog(t)
	h := &serverTestHandler{echoStatus: StatusEchoSuccess, storeStatus: StatusStoreSuccess}
	srv, _ := startServer(t, h, WithErrorHandler(func(error, ServerErrorInfo) {
		panic(hookPanicValue{detail: decodePHISentinel})
	}))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	assoc, pcID, ts := associateForStore(ctx, t, srv)
	sendUndecodableStore(ctx, t, assoc, pcID, ts, 3)

	rsp, _, err := receiveCommand(ctx, assoc.requestor.Conn(), assoc.requestor.Machine(), defaultReceiveLimits())
	if err != nil {
		t.Fatalf("no C-STORE-RSP after the error handler panicked: %v", err)
	}
	if rsp.CommandField != CommandCStoreRSP || rsp.Status != StatusStoreDecodeFailure.Code {
		t.Fatalf("response = field 0x%04X status 0x%04X, want C-STORE-RSP 0x%04X",
			rsp.CommandField, rsp.Status, StatusStoreDecodeFailure.Code)
	}
	status, err := assoc.Echo(ctx)
	if err != nil || !status.IsSuccess() {
		t.Fatalf("C-ECHO after the error handler panicked: status %s, err %v; the association should stay usable", status, err)
	}
	if err := assoc.Release(ctx); err != nil {
		t.Fatalf("Release: %v", err)
	}

	logged := out.String()
	if !strings.Contains(logged, "dimse.hookPanicValue") {
		t.Errorf("default log does not name the error handler's panic value type:\n%s", logged)
	}
	if strings.Contains(logged, decodePHISentinel) {
		t.Errorf("default log contains the error handler's panic value:\n%s", logged)
	}
}

// TestFaultReporterSilentAfterClose covers the Shutdown guarantee at the reporter: once closed, no
// further call reaches the error handler.
func TestFaultReporterSilentAfterClose(t *testing.T) {
	var calls atomic.Int32
	r := newFaultReporter(func(error, ServerErrorInfo) { calls.Add(1) })
	r.report(errUnitTest, ServerErrorInfo{})
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls before close = %d, want 1", got)
	}
	r.close()
	r.report(errUnitTest, ServerErrorInfo{})
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls after close = %d, want 1: the handler ran after Shutdown", got)
	}
}

var errUnitTest = &ProtocolError{State: Sta6, Detail: "unit test"}

// TestServerShutdownTimeoutStopsReports covers a Shutdown whose deadline expires while an
// association is still running: after Shutdown returns, that association's later fault must not
// reach the error handler.
func TestServerShutdownTimeoutStopsReports(t *testing.T) {
	var afterShutdown atomic.Bool
	var lateCalls atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	hook := func(error, ServerErrorInfo) {
		if afterShutdown.Load() {
			lateCalls.Add(1)
		}
	}
	h := &funcStoreHandler{fn: func(context.Context, *dicom.DataSet, OpInfo) Status {
		once.Do(func() { close(entered) })
		<-release // ignores its context, so Shutdown cannot join this association in time
		return StatusStoreSuccess
	}}
	ae, err := NewAE(AETitle("RADX-SCP"))
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	srv := NewServer(ae, echoAndStorageContexts(), h, WithErrorHandler(hook))
	served := make(chan error, 1)
	go func() { served <- srv.ListenAndServe(context.Background(), "127.0.0.1:0") }()
	waitForAddr(t, srv)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	assoc, _, _ := associateForStore(ctx, t, srv)
	go func() { _, _ = assoc.Store(ctx, instanceDataset("1.2.826.0.1.3680043.10.999.7")) }()
	<-entered

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer shutdownCancel()
	if err := srv.Shutdown(shutdownCtx); err == nil {
		t.Fatal("Shutdown joined an association whose handler ignores its context")
	}
	afterShutdown.Store(true)
	srv.reporter.report(errUnitTest, ServerErrorInfo{})
	close(release)

	final, finalCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer finalCancel()
	if err := srv.Shutdown(final); err != nil {
		t.Fatalf("second Shutdown: %v", err)
	}
	<-served
	if n := lateCalls.Load(); n != 0 {
		t.Fatalf("error handler called %d times after Shutdown returned", n)
	}
}

// TestStoreDecodeFailureStatusCode pins the wire value: 0xC210 is in the "Error: Cannot understand"
// Cxxx range of PS3.4 Table B.2-1 and matches the code pynetdicom sends for a data set it could not
// decode.
func TestStoreDecodeFailureStatusCode(t *testing.T) {
	if StatusStoreDecodeFailure.Code != 0xC210 {
		t.Fatalf("StatusStoreDecodeFailure = 0x%04X, want 0xC210", StatusStoreDecodeFailure.Code)
	}
	if !StatusStoreDecodeFailure.IsFailure() {
		t.Fatalf("StatusStoreDecodeFailure category = %s, want Failure", StatusStoreDecodeFailure.Category())
	}
}

// TestAbortOnFaultBoundedWithoutNetworkTimeout covers a fault on an association with no idle network
// timeout, from a peer that has stopped reading. The A-ABORT write must still be bounded: over a
// synchronous pipe it can never complete, and the association goroutine must return anyway.
func TestAbortOnFaultBoundedWithoutNetworkTimeout(t *testing.T) {
	serverSide, clientSide := net.Pipe()
	defer func() { _ = clientSide.Close() }()
	defer func() { _ = serverSide.Close() }()

	params := acse.AcceptParams{
		CalledAETitle: "RADX-SCP",
		MaxPDULength:  16384,
		Supported:     toSupportedContexts(echoAndStorageContexts()),
	}
	h := &serverTestHandler{echoStatus: StatusEchoSuccess}
	done := make(chan error, 1)
	go func() {
		done <- dispatchAssociation(context.Background(), dul.NewConn(serverSide, 0), params,
			5*time.Second, 0, defaultReceiveLimits(), h, moveSupport{}, faultSink{report: func(error, ServerErrorInfo) {}})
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
	if _, _, err := req.Machine().Apply(dul.Evt9); err != nil {
		t.Fatalf("advance SCU machine: %v", err)
	}
	// A data set PDV with no command set before it is a message the SCP cannot process.
	if err := clientConn.WritePDU(ctx, &pdu.DataTF{Items: []pdu.PresentationDataValue{{
		PresentationContextID: 1,
		MessageControlHeader:  pdu.MakeControlHeader(false, true),
		Data:                  []byte{0x08, 0x00, 0x18, 0x00},
	}}}); err != nil {
		t.Fatalf("write P-DATA-TF: %v", err)
	}
	// The client never reads again, so the SCP's A-ABORT write over the pipe cannot complete.
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("dispatchAssociation did not return within 5s: the A-ABORT write to a peer that stopped reading is unbounded")
	}
}
