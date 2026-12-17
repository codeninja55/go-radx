package dul

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/codeninja55/go-radx/dimse/pdu"
)

// Conn is the socket owner at the DUL layer: it wraps a net.Conn and frames PDUs through
// the pdu codec. It owns the ARTIM timer. It performs no state-machine logic of its own:
// the association layer owns the StateMachine and drives inbound reads through DriveInbound,
// which shares the PS3.8 hardening across every consumer. Conn knows only PDUs, never DICOM
// messages, and imports only the pdu package and the standard library, keeping the layering
// acyclic (dimse.md "Overview of the layers").
//
// Reads and writes are serialised by separate mutexes so a reader and a writer may run
// concurrently (full-duplex) but two writers (or two readers) cannot interleave a half-framed
// PDU. context.Context cancels a blocked read or write by setting a past deadline on the
// connection.
type Conn struct {
	nc    net.Conn
	artim *artim

	writeMu sync.Mutex
	readMu  sync.Mutex
	// partial holds the bytes of a PDU that a read took before its context ended. The next read
	// continues from them. readMu guards it.
	partial []byte
}

// NewConn wraps a net.Conn. artimTimeout configures the ARTIM timer; zero disables it.
func NewConn(nc net.Conn, artimTimeout time.Duration) *Conn {
	return &Conn{
		nc:    nc,
		artim: newARTIM(artimTimeout),
	}
}

// Close closes the underlying transport and stops the ARTIM timer.
func (c *Conn) Close() error {
	c.artim.stop()
	return c.nc.Close()
}

// RemoteAddr reports the peer's network address, so the acceptor can surface it to an
// association authorizer alongside the negotiated Calling AE Title.
func (c *Conn) RemoteAddr() net.Addr {
	return c.nc.RemoteAddr()
}

// WritePDU encodes one PDU onto the connection, bounded by ctx: if ctx is cancelled the
// write is interrupted and ctx's error is returned. Writes are serialised so a PDU is
// never interleaved with another on the wire.
func (c *Conn) WritePDU(ctx context.Context, p pdu.PDU) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}
	stop := c.watchContext(ctx, c.nc.SetWriteDeadline)
	defer stop()

	if err := pdu.WritePDU(c.nc, p); err != nil {
		return c.translateDeadline(ctx, fmt.Errorf("dimse/dul: write %s: %w", p.Type(), err))
	}
	return nil
}

// ReadPDU reads one complete PDU from the connection, bounded by ctx. A clean transport
// close surfaces as io.EOF; a malformed PDU surfaces as the pdu codec's error (the caller
// turns that into Evt19). Reads are serialised.
func (c *Conn) ReadPDU(ctx context.Context) (pdu.PDU, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stop := c.watchContext(ctx, c.nc.SetReadDeadline)
	defer stop()

	p, err := c.readPDU()
	if err != nil {
		err = c.translateDeadline(ctx, err)
		if ctxErr := ctx.Err(); ctxErr == nil || !errors.Is(err, ctxErr) {
			// Only a read that its context ended can continue. After any other error the
			// stream is not in step, and the association ends.
			c.partial = nil
		}
		return nil, err
	}
	return p, nil
}

// HasPartialPDU reports whether an earlier read took the first bytes of a PDU and its context ended
// before the PDU was complete. The peer has then started a PDU, and the next read continues it.
func (c *Conn) HasPartialPDU() bool {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	return len(c.partial) > 0
}

// maxRetainedReadBuffer is the largest read buffer that a connection keeps between two PDUs.
const maxRetainedReadBuffer = 64 << 10

// readPDU reads one PDU into c.partial and decodes it. It keeps the bytes that it took when the
// read ends early, so a caller whose context ended inside a PDU loses none of them. The buffer
// grows as the bytes arrive, never from the declared length alone.
func (c *Conn) readPDU() (pdu.PDU, error) {
	if err := c.fill(pdu.HeaderLength); err != nil {
		if len(c.partial) == 0 && errors.Is(err, io.EOF) {
			return nil, io.EOF // clean EOF at a PDU boundary
		}
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("pdu: read header: %w", io.ErrUnexpectedEOF)
		}
		return nil, err
	}
	_, length, err := pdu.ParseHeader([pdu.HeaderLength]byte(c.partial[:pdu.HeaderLength]))
	if err != nil {
		return nil, err
	}
	if err := c.fill(pdu.HeaderLength + int(length)); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("pdu: read body: %w", io.ErrUnexpectedEOF)
		}
		return nil, err
	}
	// The decoders copy what they keep, so the buffer is free for the next PDU.
	p, err := pdu.ReadPDU(bytes.NewReader(c.partial))
	if cap(c.partial) > maxRetainedReadBuffer {
		c.partial = nil
	} else {
		c.partial = c.partial[:0]
	}
	return p, err
}

// fill reads from the transport until c.partial holds n bytes.
func (c *Conn) fill(n int) error {
	for len(c.partial) < n {
		have := len(c.partial)
		c.partial = slices.Grow(c.partial, min(n-have, maxRetainedReadBuffer))
		read, err := c.nc.Read(c.partial[have:min(n, cap(c.partial))])
		c.partial = c.partial[:have+read]
		if err != nil && len(c.partial) < n {
			return err
		}
	}
	return nil
}

// DriveInbound reads one PDU on conn and advances the caller's state machine m by the event
// the read represents, sharing the PS3.8 inbound hardening across every consumer (acse drives
// its own StateMachine through this one path). On a successful read it maps the PDU to its
// received-event and applies it. A clean io.EOF at a PDU boundary (the peer closed the socket
// in an orderly way) raises Evt17 (transport connection closed), an orderly close that sends
// no A-ABORT; a genuinely malformed or unrecognised PDU raises Evt19 (invalid PDU received),
// which the FSM turns into the AA-8 path that sends the provider-source A-ABORT the standard
// requires, so an invalid PDU never causes a silent socket close (Codex DIMSE-011).
//
// It returns the decoded PDU (nil on a read error), the action the FSM selected, and the
// error: a context error or io.EOF verbatim, or a typed *StateError when the event was a
// protocol violation (else nil). A recognised PDU that is unexpected in the current state is a
// violation whether the Table 9-10 cell is undefined (Apply returns the *StateError) or an
// explicit fault-abort cell (e.g. Sta6 + Evt6 -> AA-8, which Apply returns with a nil error);
// in both cases the provider A-ABORT is sent and a *StateError is returned so the caller never
// mistakes the aborting PDU for a valid response. m must be the StateMachine the caller
// advances for this connection so the inbound transition stays consistent with the caller's
// local-primitive transitions.
func DriveInbound(ctx context.Context, conn *Conn, m *StateMachine) (pdu.PDU, Action, error) {
	p, readErr := conn.ReadPDU(ctx)
	if readErr != nil {
		// A context error is not a protocol violation; surface it directly, no FSM change.
		if errors.Is(readErr, context.Canceled) || errors.Is(readErr, context.DeadlineExceeded) {
			return nil, ActionNone, readErr
		}
		// A clean io.EOF at a PDU boundary is an orderly transport close: Evt17, not Evt19,
		// and never an A-ABORT.
		if errors.Is(readErr, io.EOF) {
			action, _, smErr := m.Apply(Evt17)
			if smErr != nil {
				return nil, action, smErr
			}
			return nil, action, readErr
		}
		// Any other read error is treated as an invalid/unrecognised PDU: Evt19.
		from := m.CurrentState()
		action, _, smErr := m.Apply(Evt19)
		sendFaultAbort(ctx, conn, action, pdu.AbortReasonUnrecognizedPDU)
		if smErr != nil || isFaultAbort(action) {
			// A malformed PDU is a protocol violation. Report the state that RECEIVED it (not the
			// post-abort Sta13), wrapping the codec error for detail. Apply returns its own
			// StateError for an undefined cell, or a nil error for a defined fault-abort cell
			// (e.g. Sta6 + Evt19 -> AA-8); synthesise a consistent StateError either way so the
			// caller's error translation always sees the offending state, matching the
			// recognised-PDU path.
			return nil, action, &StateError{State: from, Event: Evt19, Err: readErr}
		}
		return nil, action, readErr
	}

	event := pduToEvent(p)
	from := m.CurrentState()
	action, _, smErr := m.Apply(event)
	if isFaultAbort(action) {
		// A recognised-but-unexpected PDU drives AA-8 (or AA-7/AA-1); the provider abort reason
		// is "unexpected PDU", distinct from a malformed PDU's "unrecognised". Apply may return
		// this with a nil error (an explicit fault-abort cell); synthesise the *StateError so
		// the violation surfaces consistently.
		sendFaultAbort(ctx, conn, action, pdu.AbortReasonUnexpectedPDU)
		if smErr == nil {
			smErr = &StateError{State: from, Event: event}
		}
	}
	return p, action, smErr
}

// isFaultAbort reports whether an action is one of the abort actions sendFaultAbort writes an
// A-ABORT for: AA-8 and AA-7 (provider source) and AA-1 (user source).
func isFaultAbort(action Action) bool {
	switch action {
	case AA8, AA7, AA1:
		return true
	default:
		return false
	}
}

// sendFaultAbort sends the A-ABORT a fault action requires. AA-8 and AA-7 send a
// provider-source A-ABORT carrying providerReason (which distinguishes a malformed PDU
// from a well-formed-but-unexpected one); AA-1 sends a user-source A-ABORT. Other actions
// send nothing here (the association layer performs the non-abort sends, which need
// association state the DUL does not hold). Conn still owns the ARTIM, so the abort arms it.
func sendFaultAbort(ctx context.Context, conn *Conn, action Action, providerReason uint8) {
	switch action {
	case AA8, AA7:
		_ = conn.WritePDU(ctx, &pdu.Abort{
			Source: pdu.AbortSourceServiceProvider,
			Reason: providerReason,
		})
		conn.artim.start()
	case AA1:
		_ = conn.WritePDU(ctx, &pdu.Abort{
			Source: pdu.AbortSourceServiceUser,
			Reason: pdu.AbortReasonNotSpecified,
		})
		conn.artim.start()
	}
}

// pduToEvent maps a received PDU to the PS3.8 event it raises in the state machine.
func pduToEvent(p pdu.PDU) Evt {
	switch p.Type() {
	case pdu.PDUTypeAssociateRQ:
		return Evt6
	case pdu.PDUTypeAssociateAC:
		return Evt3
	case pdu.PDUTypeAssociateRJ:
		return Evt4
	case pdu.PDUTypeData:
		return Evt10
	case pdu.PDUTypeReleaseRQ:
		return Evt12
	case pdu.PDUTypeReleaseRP:
		return Evt13
	case pdu.PDUTypeAbort:
		return Evt16
	default:
		return Evt19
	}
}

// watchContext arms a goroutine that, on ctx cancellation, sets a past deadline on the
// connection so a blocked Read/Write returns immediately. setDeadline is the
// direction-specific setter (SetReadDeadline on the read path, SetWriteDeadline on the
// write path) so cancelling a read cannot disturb an in-flight write and vice versa: the
// connection is full-duplex and each direction's cancellation is independent. The returned
// stop function tears the watcher down and clears that direction's deadline.
func (c *Conn) watchContext(ctx context.Context, setDeadline func(time.Time) error) func() {
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		select {
		case <-ctx.Done():
			// A past deadline interrupts an in-flight Read or Write on the net.Conn.
			_ = setDeadline(time.Unix(1, 0))
		case <-done:
		}
	}()
	return func() {
		close(done)
		// Wait for the watcher to return before clearing the deadline. Otherwise a watcher
		// that observed ctx.Done() at about the same time the operation completed could set
		// a past deadline AFTER this clear, stranding a stale deadline that fails the next
		// operation under a fresh context with a spurious timeout.
		<-finished
		_ = setDeadline(time.Time{})
	}
}

// translateDeadline converts the deadline-driven interruption from watchContext back into
// the originating context error, so callers see context.Canceled / DeadlineExceeded
// rather than an opaque timeout.
func (c *Conn) translateDeadline(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		if ne, ok := errors.AsType[net.Error](err); ok && ne.Timeout() {
			return ctxErr
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return ctxErr
		}
	}
	return err
}
