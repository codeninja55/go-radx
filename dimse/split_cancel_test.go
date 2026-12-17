package dimse

import (
	"context"
	"iter"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/codeninja55/go-radx/dicom"
)

// gateConn delivers inbound bytes normally until a test arms it. Then it delivers the next three
// bytes, which is half of a PDU header, and holds the rest until the test opens the gate. It models
// a message that arrives in two parts, with a server event between them.
type gateConn struct {
	net.Conn
	mu          sync.Mutex
	armed       bool
	held        bool
	open        chan struct{}
	deadline    chan struct{}
	delivered   chan struct{}
	interrupted chan struct{}
}

func newGateConn(conn net.Conn) *gateConn {
	return &gateConn{
		Conn: conn, open: make(chan struct{}), deadline: make(chan struct{}),
		delivered: make(chan struct{}), interrupted: make(chan struct{}),
	}
}

func (c *gateConn) arm() {
	c.mu.Lock()
	c.armed = true
	c.mu.Unlock()
}

func (c *gateConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	if !t.IsZero() && t.Before(time.Now()) {
		select {
		case <-c.deadline:
		default:
			close(c.deadline)
		}
	} else {
		c.deadline = make(chan struct{})
	}
	c.mu.Unlock()
	return c.Conn.SetReadDeadline(t)
}

func (c *gateConn) Read(buf []byte) (int, error) {
	c.mu.Lock()
	armed, held, deadline := c.armed, c.held, c.deadline
	c.mu.Unlock()
	if held {
		select {
		case <-c.open:
			return c.Conn.Read(buf)
		case <-deadline:
			select {
			case <-c.interrupted:
			default:
				close(c.interrupted)
			}
			return 0, os.ErrDeadlineExceeded
		}
	}
	if !armed {
		return c.Conn.Read(buf)
	}
	n, err := c.Conn.Read(buf[:min(len(buf), 3)])
	if n > 0 {
		c.mu.Lock()
		c.held = true
		c.mu.Unlock()
		close(c.delivered)
	}
	return n, err
}

type gateListener struct {
	net.Listener
	conns chan *gateConn
}

func (l gateListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	gate := newGateConn(conn)
	l.conns <- gate
	return gate, nil
}

// associateThroughGate starts a server for handler and returns an association to it with the gate
// of the server side of its connection.
func associateThroughGate(t *testing.T, handler any, model dicom.SOPClassUID) (*Association, *gateConn) {
	t.Helper()
	scp, err := NewAE("GATE-SCP")
	if err != nil {
		t.Fatal(err)
	}
	scu, err := NewAE("GATE-SCU", WithDIMSETimeout(5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	conns := make(chan *gateConn, 1)
	server := NewServer(scp, QueryRetrieveWithStorageContexts(), handler)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.acceptLoop(ctx, gateListener{Listener: listener, conns: conns}) }()
	t.Cleanup(func() {
		cancel()
		<-done
		shutdown, cancelShutdown := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancelShutdown()
		_ = server.Shutdown(shutdown)
	})
	assoc, err := scu.Associate(ctx, listener.Addr().String(), "GATE-SCP",
		[]PresentationContext{NewPresentationContext(1, model, dicom.ImplicitVRLittleEndian)})
	if err != nil {
		t.Fatalf("associate: error type = %T", err)
	}
	t.Cleanup(func() { _ = assoc.Abort(context.Background()) })
	return assoc, <-conns
}

// splitCancel sends a query or retrieve request, lets the server reach the point where its handler
// waits, and then sends a C-CANCEL-RQ of which the server takes three bytes. It calls proceed, which
// makes the handler go on, waits until the server stops the read that took those bytes, and opens
// the gate. It returns the status of the final response.
func splitCancel(
	t *testing.T, assoc *Association, gate *gateConn, model dicom.SOPClassUID, request, response CommandField,
	waiting <-chan struct{}, proceed func(),
) uint16 {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pcID, ts, ok := assoc.contextForQuery(model)
	if !ok {
		t.Fatal("no accepted presentation context for the model")
	}
	conn := assoc.requestor.Conn()
	m := assoc.requestor.Machine()
	identifier := dicom.NewDataSet()
	identifier.SetString(dicom.TagQueryRetrieveLevel, QueryLevelStudy.String())
	const msgID = uint16(7)
	rq := CommandSet{
		CommandField: request, MessageID: msgID, AffectedSOPClassUID: dicom.UID(model),
		HasPriority: true, Priority: PriorityMedium, CommandDataSetType: CommandDataSetPresent,
	}
	if err := sendMessage(ctx, conn, m, pcID, rq, identifier, ts, assoc.sendCap()); err != nil {
		t.Fatalf("send request: error type = %T", err)
	}
	select {
	case <-waiting:
	case <-ctx.Done():
		t.Fatal("the handler never waited")
	}
	gate.arm()
	cancelRQ := CommandSet{
		CommandField: CommandCCancelRQ, MessageIDBeingRespondedTo: msgID, CommandDataSetType: CommandDataSetNotPresent,
	}
	if err := sendCommand(ctx, conn, m, pcID, cancelRQ); err != nil {
		t.Fatalf("send C-CANCEL-RQ: error type = %T", err)
	}
	select {
	case <-gate.delivered:
	case <-ctx.Done():
		t.Fatal("the server never took the first bytes of the C-CANCEL-RQ")
	}
	proceed()
	select {
	case <-gate.interrupted:
	case <-ctx.Done():
		t.Fatal("the server never stopped the read that took the first bytes")
	}
	close(gate.open)
	rsp, _, _, err := receiveMessage(ctx, conn, m, newMessageReassembler(ts))
	if err != nil {
		t.Fatalf("read the final response: %v", err)
	}
	if rsp.CommandField != response {
		t.Fatalf("response command field = %#04x, want %#04x", uint16(rsp.CommandField), uint16(response))
	}
	return rsp.Status
}

type gatedCountGetHandler struct {
	*gettingHandler
	waiting chan struct{}
	proceed chan struct{}
}

func (h gatedCountGetHandler) CountRetrieve(context.Context, *dicom.DataSet, QueryLevel, OpInfo) (int, bool) {
	close(h.waiting)
	<-h.proceed
	return 0, false
}

// The count of a C-GET ends while a C-CANCEL-RQ is partly received.
func TestServeGetCancelSplitAcrossTheEndOfTheCount(t *testing.T) {
	handler := gatedCountGetHandler{&gettingHandler{}, make(chan struct{}), make(chan struct{})}
	assoc, gate := associateThroughGate(t, handler, studyRootGetSOPClass)
	status := splitCancel(t, assoc, gate, studyRootGetSOPClass, CommandCGetRQ, CommandCGetRSP,
		handler.waiting, func() { close(handler.proceed) })
	if status != StatusGetCancel.Code {
		t.Errorf("final status = %#04x, want 0xFE00 Cancel", status)
	}
	if err := assoc.Release(t.Context()); err != nil {
		t.Errorf("release after the cancel: %v", err)
	}
}

type gatedFindHandler struct {
	waiting chan struct{}
	proceed chan struct{}
}

func (h gatedFindHandler) Find(context.Context, *dicom.DataSet, QueryLevel, OpInfo) iter.Seq2[Status, *dicom.DataSet] {
	return func(func(Status, *dicom.DataSet) bool) {
		close(h.waiting)
		<-h.proceed
	}
}

// The matches of a C-FIND end while a C-CANCEL-RQ is partly received.
func TestServeFindCancelSplitAcrossTheEndOfTheMatches(t *testing.T) {
	handler := gatedFindHandler{make(chan struct{}), make(chan struct{})}
	assoc, gate := associateThroughGate(t, &findScpHandler{h: handler}, studyRootFindSOPClass)
	status := splitCancel(t, assoc, gate, studyRootFindSOPClass, CommandCFindRQ, CommandCFindRSP,
		handler.waiting, func() { close(handler.proceed) })
	if status != StatusCancel.Code {
		t.Errorf("final status = %#04x, want 0xFE00 Cancel", status)
	}
	if err := assoc.Release(t.Context()); err != nil {
		t.Errorf("release after the cancel: %v", err)
	}
}
