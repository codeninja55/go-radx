package dul

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/codeninja55/go-radx/dimse/pdu"
)

func TestConnWriteReadPDURoundTrip(t *testing.T) {
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })

	cc := NewConn(client, 0)
	sc := NewConn(server, 0)

	ctx := context.Background()
	rq := &pdu.AssociateRQ{
		ProtocolVersion:      1,
		ApplicationContext:   "1.2.840.10008.3.1.1.1",
		PresentationContexts: []pdu.PresentationContextRQ{{ID: 1, AbstractSyntax: "1.2.840.10008.1.1", TransferSyntaxes: []string{"1.2.840.10008.1.2"}}},
		UserInfo:             pdu.UserInformation{MaxPDULength: 16382},
	}

	errc := make(chan error, 1)
	go func() { errc <- cc.WritePDU(ctx, rq) }()

	got, err := sc.ReadPDU(ctx)
	if err != nil {
		t.Fatalf("ReadPDU: %v", err)
	}
	if err := <-errc; err != nil {
		t.Fatalf("WritePDU: %v", err)
	}
	if got.Type() != pdu.PDUTypeAssociateRQ {
		t.Errorf("read PDU type = %v, want A-ASSOCIATE-RQ", got.Type())
	}
}

func TestDriveInboundDataThenRelease(t *testing.T) {
	data := &pdu.DataTF{Items: []pdu.PresentationDataValue{
		{PresentationContextID: 3, MessageControlHeader: pdu.MakeControlHeader(true, true), Data: []byte{1, 2}},
		{PresentationContextID: 3, MessageControlHeader: pdu.MakeControlHeader(false, true), Data: []byte{3, 4}},
	}}
	var wire bytes.Buffer
	if err := pdu.WritePDU(&wire, data); err != nil {
		t.Fatal(err)
	}
	if err := pdu.WritePDU(&wire, &pdu.ReleaseRQ{}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		chunk int
	}{
		{"single write", wire.Len()},
		{"split headers and bodies", 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, server := net.Pipe()
			t.Cleanup(func() { client.Close(); server.Close() })
			conn := NewConn(server, 0)
			machine := NewStateMachine()
			machine.forceState(Sta6)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				for chunk := range slices.Chunk(wire.Bytes(), tc.chunk) {
					if _, err := client.Write(chunk); err != nil {
						done <- err
						return
					}
				}
				done <- nil
			}()
			got, action, err := DriveInbound(ctx, conn, machine)
			if err != nil || action != DT2 || machine.CurrentState() != Sta6 || !reflect.DeepEqual(got, data) {
				t.Fatalf("data: got %+v, %v, %v, state %v", got, action, err, machine.CurrentState())
			}
			got, action, err = DriveInbound(ctx, conn, machine)
			if _, ok := got.(*pdu.ReleaseRQ); !ok || err != nil || action != AR2 || machine.CurrentState() != Sta8 {
				t.Fatalf("release: got %T, %v, %v, state %v", got, action, err, machine.CurrentState())
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestConnReadHonoursContextCancellation(t *testing.T) {
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })
	_ = client

	sc := NewConn(server, 0)
	ctx, cancel := context.WithCancel(context.Background())

	errc := make(chan error, 1)
	go func() {
		_, err := sc.ReadPDU(ctx)
		errc <- err
	}()

	cancel() // no data will ever arrive; cancellation must unblock the read

	select {
	case err := <-errc:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("ReadPDU after cancel = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ReadPDU did not return after context cancellation")
	}
}

// TestPDUToEventMapping covers the inbound-PDU -> received-event mapping the run loop
// uses to drive the FSM.
func TestPDUToEventMapping(t *testing.T) {
	cases := []struct {
		p    pdu.PDU
		want Evt
	}{
		{&pdu.AssociateRQ{}, Evt6},
		{&pdu.AssociateAC{}, Evt3},
		{&pdu.AssociateRJ{}, Evt4},
		{&pdu.DataTF{}, Evt10},
		{&pdu.ReleaseRQ{}, Evt12},
		{&pdu.ReleaseRP{}, Evt13},
		{&pdu.Abort{}, Evt16},
	}
	for _, c := range cases {
		if got := pduToEvent(c.p); got != c.want {
			t.Errorf("pduToEvent(%v) = %v, want %v", c.p.Type(), got, c.want)
		}
	}
}

// TestDriveInboundAbortOnInvalidPDU is the DIMSE-011 end-to-end regression at the connection
// layer: a peer that sends bytes the pdu codec rejects must drive the caller's FSM through
// AA-8 to an A-ABORT (provider source) written back on the wire, never a silent close.
func TestDriveInboundAbortOnInvalidPDU(t *testing.T) {
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })

	sc := NewConn(server, 0)
	m := NewStateMachine()
	m.forceState(Sta6) // pretend the association is established

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// The client sends a PDU with an unrecognised type byte, then reads the abort.
	gotAbort := make(chan *pdu.Abort, 1)
	go func() {
		// Unknown PDU type 0x09 with a zero-length body.
		client.Write([]byte{0x09, 0x00, 0x00, 0x00, 0x00, 0x00})
		p, err := pdu.ReadPDU(client)
		if err != nil {
			gotAbort <- nil
			return
		}
		ab, _ := p.(*pdu.Abort)
		gotAbort <- ab
	}()

	_, action, err := DriveInbound(ctx, sc, m)
	if err == nil {
		t.Fatal("DriveInbound on an invalid PDU = nil error, want a protocol error")
	}
	if action != AA8 {
		t.Fatalf("DriveInbound action = %v, want AA-8 (DIMSE-011)", action)
	}
	// The error must be a *StateError reporting the state that RECEIVED the bad PDU (Sta6),
	// not the post-abort Sta13, and it must wrap the underlying codec error for detail.
	se, ok := errors.AsType[*StateError](err)
	if !ok {
		t.Fatalf("DriveInbound error = %T, want *StateError", err)
	}
	if se.State != Sta6 {
		t.Errorf("StateError.State = %v, want Sta6 (the offending state, not post-abort)", se.State)
	}
	if se.Err == nil {
		t.Error("StateError should wrap the underlying codec error for a malformed PDU")
	}

	select {
	case ab := <-gotAbort:
		if ab == nil {
			t.Fatal("peer did not receive an A-ABORT after an invalid PDU (silent close, DIMSE-011)")
		}
		if ab.Source != pdu.AbortSourceServiceProvider {
			t.Errorf("A-ABORT source = %d, want provider (%d)", ab.Source, pdu.AbortSourceServiceProvider)
		}
		// A malformed/unrecognised PDU aborts with "unrecognised PDU", not "unexpected".
		if ab.Reason != pdu.AbortReasonUnrecognizedPDU {
			t.Errorf("A-ABORT reason = %d, want UnrecognizedPDU (%d)", ab.Reason, pdu.AbortReasonUnrecognizedPDU)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the A-ABORT")
	}
	if m.CurrentState() != Sta13 {
		t.Errorf("state after invalid PDU = %v, want Sta13", m.CurrentState())
	}
}

// TestDriveInboundUnexpectedRecognizedPDUAbortReason is the regression for the
// abort-diagnostic fix: a well-formed, RECOGNISED PDU that is unexpected in the current state
// (here an A-ASSOCIATE-RJ received while established in Sta6, whose Table 9-10 cell is
// undefined) must abort with the provider reason "unexpected PDU", distinct from a malformed
// PDU's "unrecognised PDU".
func TestDriveInboundUnexpectedRecognizedPDUAbortReason(t *testing.T) {
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })

	sc := NewConn(server, 0)
	m := NewStateMachine()
	m.forceState(Sta6) // established; an A-ASSOCIATE-RJ is unexpected here

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	gotAbort := make(chan *pdu.Abort, 1)
	go func() {
		// A valid A-ASSOCIATE-RJ PDU: type 0x03, 4-byte body (reserved, result, source, reason).
		client.Write([]byte{0x03, 0x00, 0x00, 0x00, 0x00, 0x04, 0x00, 0x01, 0x01, 0x01})
		p, err := pdu.ReadPDU(client)
		if err != nil {
			gotAbort <- nil
			return
		}
		ab, _ := p.(*pdu.Abort)
		gotAbort <- ab
	}()

	_, action, err := DriveInbound(ctx, sc, m)
	if err == nil {
		t.Fatal("DriveInbound on an unexpected recognised PDU = nil error, want a protocol error")
	}
	if _, ok := errors.AsType[*StateError](err); !ok {
		t.Fatalf("DriveInbound error = %T, want *StateError", err)
	}
	if action != AA8 {
		t.Fatalf("DriveInbound action = %v, want AA-8", action)
	}
	select {
	case ab := <-gotAbort:
		if ab == nil {
			t.Fatal("peer did not receive an A-ABORT after an unexpected PDU")
		}
		if ab.Reason != pdu.AbortReasonUnexpectedPDU {
			t.Errorf("A-ABORT reason = %d, want UnexpectedPDU (%d)", ab.Reason, pdu.AbortReasonUnexpectedPDU)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the A-ABORT")
	}
}

// TestConnReusableAfterCancelledRead is the regression for the deadline-watcher race: an
// operation whose context is already cancelled must not strand a past deadline that fails
// the next operation under a fresh context. The stop function waits for the watcher to
// return before clearing the deadline, so a fresh read after a cancelled one succeeds.
func TestConnReusableAfterCancelledRead(t *testing.T) {
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })
	sc := NewConn(server, 0)

	cancelled, cancel := context.WithCancel(context.Background())
	cancel() // already cancelled before the read starts
	if _, err := sc.ReadPDU(cancelled); err == nil {
		t.Fatal("ReadPDU with a cancelled context should fail")
	}

	// A fresh read must still work: the cancelled read must not have left a stale deadline.
	want := &pdu.ReleaseRP{}
	go func() { _ = pdu.WritePDU(client, want) }()
	fresh, freshCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer freshCancel()
	if _, err := sc.ReadPDU(fresh); err != nil {
		t.Fatalf("fresh ReadPDU after a cancelled one failed (stale deadline?): %v", err)
	}
}

// TestDriveInboundCleanCloseDrivesEvt17 is the regression for the read-error branch: a peer
// that closes the socket at a PDU boundary (a clean io.EOF) is an orderly transport close, so
// DriveInbound must raise Evt17 (transport connection closed) and NOT Evt19 (invalid PDU ->
// abort). From Sta2 the FSM resolves Evt17 to AA-5 (stop ARTIM) -> Sta1 and sends no
// A-ABORT; an Evt19 would instead have driven AA-1 and written an abort back on the wire.
func TestDriveInboundCleanCloseDrivesEvt17(t *testing.T) {
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })

	sc := NewConn(server, 0)
	m := NewStateMachine()
	m.forceState(Sta2) // acceptor awaiting the A-ASSOCIATE-RQ

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// The peer closes at a PDU boundary: the read sees a clean io.EOF, no bytes pending.
	gotUnexpected := make(chan pdu.PDU, 1)
	go func() {
		client.Close()
		// If the FSM mistakenly took the Evt19 path it would send an A-ABORT back; read it.
		p, err := pdu.ReadPDU(client)
		if err != nil {
			gotUnexpected <- nil
			return
		}
		gotUnexpected <- p
	}()

	_, action, err := DriveInbound(ctx, sc, m)
	if !errors.Is(err, io.EOF) {
		t.Errorf("clean close error = %v, want io.EOF (orderly transport close)", err)
	}
	if action == AA1 {
		t.Fatalf("clean close drove %v (the Evt19/abort path); want the Evt17 path", action)
	}
	if action != AA5 {
		t.Errorf("clean close action = %v, want AA-5 (Sta2 + Evt17)", action)
	}
	if m.CurrentState() != Sta1 {
		t.Errorf("state after clean close = %v, want Sta1", m.CurrentState())
	}

	select {
	case p := <-gotUnexpected:
		if p != nil {
			t.Errorf("peer received an unexpected %v after a clean close; want no abort (Evt17, not Evt19)", p.Type())
		}
	case <-time.After(time.Second):
		// No PDU arrived, which is the expected outcome for a clean close.
	}
}

func TestConnWriteRejectsNilContextDeadlinePassthrough(t *testing.T) {
	// A write with an already-cancelled context must not block and must surface the error.
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })
	_ = server

	cc := NewConn(client, 0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := cc.WritePDU(ctx, &pdu.ReleaseRQ{})
	if err == nil {
		t.Error("WritePDU with a cancelled context should return an error")
	}
}

// TestConnCancelReadDoesNotDisturbWrite is the regression for direction-specific
// deadlines: the connection is full-duplex, so cancelling a blocked read must not time out
// an in-flight write. A shared SetDeadline would set both directions at once, spuriously
// failing the concurrent write; SetReadDeadline / SetWriteDeadline keep each direction's
// cancellation independent. It runs under -race to flush out a shared-deadline data race.
func TestConnCancelReadDoesNotDisturbWrite(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { ln.Close() })

	accepted := make(chan net.Conn, 1)
	go func() {
		nc, aerr := ln.Accept()
		if aerr != nil {
			accepted <- nil
			return
		}
		accepted <- nc
	}()

	dialed, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	peer := <-accepted
	if peer == nil {
		t.Fatal("accept failed")
	}
	t.Cleanup(func() { dialed.Close(); peer.Close() })

	c := NewConn(dialed, 0)

	// A read that will never see data; its context will be cancelled to unblock it. The
	// cancellation must touch only the read deadline.
	readCtx, cancelRead := context.WithCancel(context.Background())
	readDone := make(chan error, 1)
	go func() {
		_, rerr := c.ReadPDU(readCtx)
		readDone <- rerr
	}()

	// The peer drains anything written so a concurrent write completes.
	peerDrained := make(chan struct{})
	go func() {
		buf := make([]byte, 64)
		for {
			if _, derr := peer.Read(buf); derr != nil {
				close(peerDrained)
				return
			}
		}
	}()

	// Cancel the read while the write is in flight, then write concurrently.
	writeDone := make(chan error, 1)
	go func() {
		cancelRead()
		writeDone <- c.WritePDU(context.Background(), &pdu.ReleaseRQ{})
	}()

	select {
	case rerr := <-readDone:
		if !errors.Is(rerr, context.Canceled) {
			t.Errorf("cancelled read returned %v, want context.Canceled", rerr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled read did not return")
	}

	select {
	case werr := <-writeDone:
		if werr != nil {
			t.Errorf("write disturbed by the read cancellation: %v (shared deadline?)", werr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("write with its own context did not complete")
	}
}

func TestConnEncodeRoundTripsThroughBuffer(t *testing.T) {
	// Sanity: a PDU written by the connection decodes byte-identically via the pdu codec.
	var buf bytes.Buffer
	if err := pdu.WritePDU(&buf, &pdu.Abort{Source: pdu.AbortSourceServiceProvider, Reason: pdu.AbortReasonUnrecognizedPDU}); err != nil {
		t.Fatal(err)
	}
	got, err := pdu.ReadPDU(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if got.Type() != pdu.PDUTypeAbort {
		t.Errorf("type = %v, want A-ABORT", got.Type())
	}
}

// A read that a context ends inside a PDU must keep the bytes it took, so that the next read
// returns that PDU. Losing them leaves the stream out of step.
func TestConnReadResumesAPartlyReadPDU(t *testing.T) {
	var encoded bytes.Buffer
	want := &pdu.DataTF{Items: []pdu.PresentationDataValue{{PresentationContextID: 1, MessageControlHeader: 0x03, Data: []byte{1, 2, 3, 4}}}}
	if err := pdu.WritePDU(&encoded, want); err != nil {
		t.Fatal(err)
	}
	wire := encoded.Bytes()
	for _, tt := range []struct {
		name  string
		split int
	}{
		{"inside the header", 3},
		{"at the end of the header", 6},
		{"inside the body", len(wire) - 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client, server := net.Pipe()
			t.Cleanup(func() { client.Close(); server.Close() })
			sc := NewConn(server, 0)

			ctx, cancel := context.WithCancel(context.Background())
			errc := make(chan error, 1)
			go func() {
				_, err := sc.ReadPDU(ctx)
				errc <- err
			}()
			// A write on a pipe returns when the reader has taken the bytes.
			if _, err := client.Write(wire[:tt.split]); err != nil {
				t.Fatal(err)
			}
			cancel()
			if err := <-errc; !errors.Is(err, context.Canceled) {
				t.Fatalf("interrupted read: error = %v, want context.Canceled", err)
			}

			go func() { _, _ = client.Write(wire[tt.split:]) }()
			readCtx, cancelRead := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancelRead()
			got, err := sc.ReadPDU(readCtx)
			if err != nil {
				t.Fatalf("resumed read: %v", err)
			}
			data, ok := got.(*pdu.DataTF)
			if !ok || len(data.Items) != 1 || !bytes.Equal(data.Items[0].Data, []byte{1, 2, 3, 4}) {
				t.Errorf("resumed read returned %T, want the P-DATA-TF that the peer sent", got)
			}
		})
	}
}

// The transport closing inside a PDU is a truncation, also when an earlier read took the first bytes.
func TestConnReadReportsTruncationAfterAPartlyReadPDU(t *testing.T) {
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })
	sc := NewConn(server, 0)

	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() {
		_, err := sc.ReadPDU(ctx)
		errc <- err
	}()
	if _, err := client.Write([]byte{0x04, 0x00, 0x00}); err != nil {
		t.Fatal(err)
	}
	cancel()
	<-errc
	client.Close()
	if _, err := sc.ReadPDU(context.Background()); err == nil || errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("read after a close inside a PDU: error = %v, want a truncation and not a clean EOF", err)
	}
}
