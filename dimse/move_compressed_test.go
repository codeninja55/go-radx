package dimse

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"iter"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codeninja55/go-radx/dicom"
	"github.com/codeninja55/go-radx/dimse/pdu"
)

type moveFileTestHandler []*dicom.File

var _ MoveFileHandler = moveFileTestHandler(nil)

func (h moveFileTestHandler) MoveFile(
	_ context.Context, _ *dicom.DataSet, _ QueryLevel, _ AETitle, _ OpInfo,
) iter.Seq2[Status, *dicom.File] {
	return func(yield func(Status, *dicom.File) bool) {
		for _, file := range h {
			if !yield(StatusMovePending, file) {
				return
			}
		}
	}
}

// The shutdown test calls the file-based SCP directly with its legacy handler fixture.
func (h *blockingMoveHandler) MoveFile(
	ctx context.Context, query *dicom.DataSet, level QueryLevel, dest AETitle, info OpInfo,
) iter.Seq2[Status, *dicom.File] {
	return (dataSetMoveAdapter{h}).MoveFile(ctx, query, level, dest, info)
}

type dualMoveTestHandler struct {
	moveFileTestHandler
	dataSetCalls atomic.Int32
}

func (h *dualMoveTestHandler) Move(
	_ context.Context, _ *dicom.DataSet, _ QueryLevel, _ AETitle, _ OpInfo,
) iter.Seq2[Status, *dicom.DataSet] {
	h.dataSetCalls.Add(1)
	return func(func(Status, *dicom.DataSet) bool) {}
}

func TestMoveFilePreservesCompressedPixelData(t *testing.T) {
	const fixture = "liver_j2k.dcm"
	file := readStoreFixture(t, fixture)
	files := moveFileTestHandler{file}
	dual := &dualMoveTestHandler{moveFileTestHandler: files}
	for _, tt := range []struct {
		name    string
		handler any
	}{
		{name: "file only", handler: files},
		{name: "both handler interfaces", handler: dual},
	} {
		t.Run(tt.name, func(t *testing.T) {
			const syntax = dicom.JPEG2000Lossless
			got := runMoveFiles(t, tt.handler, moveFixtureContexts(t, file, syntax),
				StatusMoveSuccess, SubOperationCounts{Completed: 1}, 1)
			if dual.dataSetCalls.Load() != 0 {
				t.Error("dispatcher called Move on a handler that implements MoveFile")
			}
			if len(got) != 1 || got[0].info.TransferSyntax != syntax {
				t.Fatal("destination did not receive the instance with the declared transfer syntax")
			}
			if slices.ContainsFunc(StorageContexts(), func(pc PresentationContext) bool {
				return pc.ID == got[0].info.PresentationID
			}) {
				t.Fatal("destination did not receive the instance on the dedicated presentation context")
			}
			want := encodeStorePixelElement(t, file.DataSet, syntax)
			raw, err := os.ReadFile(filepath.Join("..", "testdata", "dicom", fixture))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(raw, want) {
				t.Fatal("fixture did not retain its original encapsulated pixel element")
			}
			if !bytes.Equal(encodeStorePixelElement(t, got[0].dataSet, syntax), want) {
				t.Error("destination received a different encapsulated fragment stream")
			}
		})
	}
}

const moveFixtureDestination = AETitle("RADX-DEST")

type receivedMoveInstance struct {
	dataSet *dicom.DataSet
	info    OpInfo
}

type moveDestinationTrace struct {
	mu       sync.Mutex
	opened   []*moveTraceConn
	received []receivedMoveInstance
}

func (d *moveDestinationTrace) Store(_ context.Context, ds *dicom.DataSet, info OpInfo) Status {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.received = append(d.received, receivedMoveInstance{dataSet: ds, info: info})
	return StatusStoreSuccess
}

type moveTraceListener struct {
	net.Listener
	trace        *moveDestinationTrace
	beforeAccept func()
}

func (l moveTraceListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &moveTraceConn{Conn: conn, trace: l.trace, beforeAccept: l.beforeAccept}, nil
}

type moveTraceConn struct {
	net.Conn
	trace        *moveDestinationTrace
	remaining    int
	releases     int
	beforeAccept func()
}

func (c *moveTraceConn) Write(b []byte) (int, error) {
	if c.remaining == 0 {
		// DUL passes this connection directly to the PDU encoder, whose writeHeader
		// writes the six-byte header separately from the body.
		if len(b) != 6 {
			return 0, fmt.Errorf("expected a six-byte PDU header, got %d bytes", len(b))
		}
		if pdu.PDUType(b[0]) == pdu.PDUTypeAssociateAC && c.beforeAccept != nil {
			c.beforeAccept()
		}
	}
	n, err := c.Conn.Write(b)
	if err != nil || n != len(b) {
		return n, err
	}
	if c.remaining > 0 {
		c.remaining -= n
		return n, nil
	}
	c.remaining = int(binary.BigEndian.Uint32(b[2:6]))
	c.trace.mu.Lock()
	defer c.trace.mu.Unlock()
	switch pdu.PDUType(b[0]) {
	case pdu.PDUTypeAssociateAC:
		c.trace.opened = append(c.trace.opened, c)
	case pdu.PDUTypeReleaseRP:
		c.releases++
	}
	return n, nil
}

func startTracedMoveDestination(
	t *testing.T, contexts []PresentationContext, beforeAccept func(),
) (string, *moveDestinationTrace) {
	t.Helper()
	ae, err := NewAE(moveFixtureDestination)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	trace := &moveDestinationTrace{}
	srv := NewServer(ae, contexts, trace)
	ctx, cancel := context.WithCancel(t.Context())
	srv.listener, srv.cancelHandlers = ln, cancel
	served := make(chan error, 1)
	listener := moveTraceListener{Listener: ln, trace: trace, beforeAccept: beforeAccept}
	srv.wg.Go(func() { served <- srv.acceptLoop(ctx, listener) })
	t.Cleanup(func() {
		defer cancel()
		cleanupCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if err := srv.Shutdown(cleanupCtx); err != nil {
			t.Error(err)
		}
		if err := <-served; err != nil {
			t.Error(err)
		}
	})
	return ln.Addr().String(), trace
}

func moveFixtureContexts(t *testing.T, file *dicom.File, syntaxes ...dicom.TransferSyntax) []PresentationContext {
	t.Helper()
	sop, ok := file.DataSet.GetString(tagSOPClassUID)
	if !ok {
		t.Fatal("fixture has no SOP Class UID")
	}
	return []PresentationContext{NewPresentationContext(1, dicom.SOPClassUID(sop),
		append([]dicom.TransferSyntax{dicom.ExplicitVRLittleEndian}, syntaxes...)...)}
}

func runMoveFiles(
	t *testing.T, handler any, contexts []PresentationContext,
	wantStatus Status, wantCounts SubOperationCounts, wantOpens int,
) []receivedMoveInstance {
	t.Helper()
	destAddr, trace := startTracedMoveDestination(t, contexts, nil)
	moveAddr := startMoveServer(t, handler, map[AETitle]string{moveFixtureDestination: destAddr})
	return checkMoveFiles(t, moveAddr, trace, wantStatus, wantCounts, wantOpens)
}

func checkMoveFiles(
	t *testing.T, moveAddr string, trace *moveDestinationTrace,
	wantStatus Status, wantCounts SubOperationCounts, wantOpens int,
) []receivedMoveInstance {
	t.Helper()
	assoc, ctx, cancel := dialMoveServerSCU(t, moveAddr)
	defer cancel()

	query := dicom.NewDataSet()
	query.SetString(dicom.TagStudyInstanceUID, "1.2.3")
	var terminal Status
	var terminalSeen bool
	for status := range assoc.Move(ctx, query, QueryLevelStudy, moveFixtureDestination) {
		if !status.IsPending() {
			terminal, terminalSeen = status, true
		}
	}
	if err := assoc.LastError(); err != nil {
		t.Fatalf("C-MOVE error type = %T", err)
	}
	if err := assoc.Release(ctx); err != nil {
		t.Fatalf("release of C-MOVE association: %v", err)
	}
	if !terminalSeen || terminal.Code != wantStatus.Code || assoc.SubOperationCounts() != wantCounts {
		t.Errorf("terminal seen = %t, status = %s, counts = %+v, want %s, %+v",
			terminalSeen, terminal, assoc.SubOperationCounts(), wantStatus, wantCounts)
	}
	trace.mu.Lock()
	defer trace.mu.Unlock()
	if got := len(trace.opened); got != wantOpens {
		t.Errorf("destination association count = %d, want %d", got, wantOpens)
	}
	return append([]receivedMoveInstance(nil), trace.received...)
}

func TestMoveFileSubOperations(t *testing.T) {
	first := readStoreFixture(t, "liver_j2k.dcm")
	second := readStoreFixture(t, "MR_small_jpeg_ls_lossless.dcm")
	sop, ok := first.DataSet.GetString(tagSOPClassUID)
	if !ok {
		t.Fatal("fixture has no SOP Class UID")
	}
	second.DataSet.SetString(tagSOPClassUID, sop)
	native := nativeStoreDataSet(dicom.SOPClassUID(sop))
	nativeFile := &dicom.File{DataSet: native}
	rle := rleStoreFixture(t, "MR2_UNCI.dcm")
	rle.DataSet.SetString(tagSOPClassUID, sop)
	// A lossy instance is never decompressed, in any build.
	lossy := readStoreFixture(t, "JPGExtended.dcm")
	lossy.DataSet.SetString(tagSOPClassUID, sop)
	const explicit = dicom.ExplicitVRLittleEndian
	const j2k = dicom.JPEG2000Lossless
	const jls = dicom.JPEGLSLossless
	for _, tt := range []struct {
		name       string
		handler    any
		supports   []dicom.TransferSyntax
		wantSyntax []dicom.TransferSyntax
		failed     uint16
		opens      int
	}{
		{
			name: "later instance needs another pair", handler: moveFileTestHandler{first, second, first},
			supports: []dicom.TransferSyntax{j2k, jls}, wantSyntax: []dicom.TransferSyntax{j2k, jls, j2k}, opens: 2,
		},
		{
			name: "uncompressed legacy retrieve", handler: &movingFindHandler{instances: []*dicom.DataSet{native, native}},
			wantSyntax: []dicom.TransferSyntax{explicit, explicit}, opens: 1,
		},
		{
			name: "compressed presentation context refused", handler: moveFileTestHandler{lossy, nativeFile},
			wantSyntax: []dicom.TransferSyntax{explicit}, failed: 1, opens: 1,
		},
		{
			name:       "lossless pixel data decompressed for a refused presentation context",
			handler:    moveFileTestHandler{rle, nativeFile},
			wantSyntax: []dicom.TransferSyntax{explicit, explicit}, opens: 1,
		},
		{
			name: "native instance before a new pair", handler: moveFileTestHandler{nativeFile, first},
			supports: []dicom.TransferSyntax{j2k}, wantSyntax: []dicom.TransferSyntax{explicit, j2k}, opens: 2,
		},
		{
			name: "native pixel data with encapsulated declaration",
			handler: moveFileTestHandler{
				{DataSet: native, Meta: &dicom.FileMeta{TransferSyntaxUID: j2k}}, nativeFile,
			},
			supports: []dicom.TransferSyntax{j2k}, wantSyntax: []dicom.TransferSyntax{explicit}, failed: 1, opens: 1,
		},
		{
			name: "unrecognised declared transfer syntax",
			handler: moveFileTestHandler{
				{DataSet: first.DataSet, Meta: &dicom.FileMeta{TransferSyntaxUID: "1.2.3.4"}}, nativeFile,
			},
			supports: []dicom.TransferSyntax{j2k}, wantSyntax: []dicom.TransferSyntax{explicit}, failed: 1, opens: 1,
		},
		{
			name:     "encapsulated pixel data with nil Meta",
			handler:  moveFileTestHandler{{DataSet: first.DataSet}, nativeFile},
			supports: []dicom.TransferSyntax{j2k}, wantSyntax: []dicom.TransferSyntax{explicit}, failed: 1, opens: 1,
		},
		{
			name: "nil file", handler: moveFileTestHandler{nil, nativeFile},
			wantSyntax: []dicom.TransferSyntax{explicit}, failed: 1, opens: 1,
		},
		{
			name: "nil data set", handler: moveFileTestHandler{{Meta: first.Meta}, nativeFile},
			wantSyntax: []dicom.TransferSyntax{explicit}, failed: 1, opens: 1,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			status := StatusMoveSuccess
			if tt.failed > 0 {
				status = StatusMoveSubOpsCompleteWithFailures
			}
			counts := SubOperationCounts{Completed: uint16(len(tt.wantSyntax)), Failed: tt.failed}
			received := runMoveFiles(t, tt.handler, moveFixtureContexts(t, first, tt.supports...),
				status, counts, tt.opens)
			if len(received) != len(tt.wantSyntax) {
				t.Fatalf("received %d instances, want %d", len(received), len(tt.wantSyntax))
			}
			for i, want := range tt.wantSyntax {
				if got := received[i].info.TransferSyntax; got != want {
					t.Errorf("instance %d used transfer syntax %s, want %s", i+1, got, want)
				}
			}
		})
	}
}

func TestMoveDestinationReopenACSETimeoutCountsFailure(t *testing.T) {
	file := readStoreFixture(t, "liver_j2k.dcm")
	var attempts atomic.Int32
	unblock := make(chan struct{})
	defer close(unblock)
	destAddr, trace := startTracedMoveDestination(t, moveFixtureContexts(t, file, dicom.JPEG2000Lossless), func() {
		if attempts.Add(1) == 2 {
			<-unblock
		}
	})

	ae, err := NewAE("RADX-MOVESCP", WithACSETimeout(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	sop, _ := file.DataSet.GetString(tagSOPClassUID)
	native := &dicom.File{DataSet: nativeStoreDataSet(dicom.SOPClassUID(sop))}
	srv := NewServer(ae, QueryRetrieveContexts(), moveFileTestHandler{native, file},
		WithMoveDestinations(map[AETitle]string{moveFixtureDestination: destAddr}))
	served := make(chan error, 1)
	go func() { served <- srv.ListenAndServe(t.Context(), "127.0.0.1:0") }()
	waitForAddr(t, srv)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			t.Error(err)
		}
		if err := <-served; err != nil {
			t.Error(err)
		}
	})

	received := checkMoveFiles(t, srv.Addr().String(), trace, StatusMoveSubOpsCompleteWithFailures,
		SubOperationCounts{Completed: 1, Failed: 1}, 1)
	if len(received) != 1 || attempts.Load() != 2 {
		t.Errorf("received = %d, negotiations = %d, want one store and two negotiations",
			len(received), attempts.Load())
	}
}

type blockingMoveFileTestHandler []*dicom.File

func (h blockingMoveFileTestHandler) MoveFile(
	ctx context.Context, _ *dicom.DataSet, _ QueryLevel, _ AETitle, _ OpInfo,
) iter.Seq2[Status, *dicom.File] {
	return func(yield func(Status, *dicom.File) bool) {
		for _, file := range h {
			if !yield(StatusMovePending, file) {
				return
			}
		}
		<-ctx.Done()
	}
}

func TestMoveCancelReleasesBothDestinationAssociations(t *testing.T) {
	checkMoveCancel(t, nil, nil, 2, 2)
}

func TestMoveCancelDuringDestinationReopen(t *testing.T) {
	negotiating := make(chan struct{})
	unblock := make(chan struct{})
	defer close(unblock)
	var attempts atomic.Int32
	beforeAccept := func() {
		if attempts.Add(1) == 2 {
			close(negotiating)
			<-unblock
		}
	}
	checkMoveCancel(t, beforeAccept, negotiating, 1, 1)
}

func checkMoveCancel(
	t *testing.T, beforeAccept func(), negotiating <-chan struct{}, wantOpens int, wantCompleted uint16,
) {
	t.Helper()
	file := readStoreFixture(t, "liver_j2k.dcm")
	contexts := moveFixtureContexts(t, file, dicom.JPEG2000Lossless)
	destAddr, trace := startTracedMoveDestination(t, contexts, beforeAccept)
	sop, _ := file.DataSet.GetString(tagSOPClassUID)
	native := &dicom.File{DataSet: nativeStoreDataSet(dicom.SOPClassUID(sop))}
	// The native instance opens the first destination association, and the compressed instance
	// needs a second one.
	moveAddr := startMoveServer(t, blockingMoveFileTestHandler{native, file}, map[AETitle]string{
		moveFixtureDestination: destAddr,
	})
	assoc, ctx, cancel := dialMoveServerSCU(t, moveAddr)
	defer cancel()
	t.Cleanup(func() { _ = assoc.Abort(context.Background()) })

	pcID, ts, ok := assoc.contextForQuery(studyRootMoveSOPClass)
	if !ok {
		t.Fatal("no accepted Study Root MOVE presentation context")
	}
	conn, machine := assoc.requestor.Conn(), assoc.requestor.Machine()
	query := dicom.NewDataSet()
	query.SetString(dicom.TagStudyInstanceUID, "1.2.3")
	query.SetString(dicom.TagQueryRetrieveLevel, QueryLevelStudy.String())
	rq := CommandSet{
		CommandField:        CommandCMoveRQ,
		MessageID:           assoc.nextMessageID(),
		AffectedSOPClassUID: dicom.UID(studyRootMoveSOPClass),
		HasPriority:         true,
		Priority:            PriorityMedium,
		MoveDestination:     moveFixtureDestination,
		CommandDataSetType:  CommandDataSetPresent,
	}
	if err := sendMessage(ctx, conn, machine, pcID, rq, query, ts, assoc.sendCap()); err != nil {
		t.Fatal(err)
	}
	for completed := uint16(0); completed < wantCompleted; {
		pending, _, _, err := receiveMessage(ctx, conn, machine, newMessageReassembler(ts))
		if err != nil {
			t.Fatal(err)
		}
		if pending.CommandField != CommandCMoveRSP || pending.Status != StatusMovePending.Code ||
			!pending.HasSubOpCounts || pending.CompletedSubOperations != completed+1 {
			t.Fatal("expected one more completed sub-operation before sending C-CANCEL")
		}
		completed = pending.CompletedSubOperations
	}
	if negotiating != nil {
		select {
		case <-negotiating:
		case <-ctx.Done():
			t.Fatal("destination did not reach its second negotiation")
		}
	}
	trace.mu.Lock()
	opened := len(trace.opened)
	trace.mu.Unlock()
	if opened != wantOpens {
		t.Errorf("destination associations opened before C-CANCEL = %d, want %d", opened, wantOpens)
	}

	cancelRQ := CommandSet{
		CommandField:              CommandCCancelRQ,
		MessageIDBeingRespondedTo: rq.MessageID,
		CommandDataSetType:        CommandDataSetNotPresent,
	}
	if err := sendCommand(ctx, conn, machine, pcID, cancelRQ); err != nil {
		t.Fatal(err)
	}
	rsp, _, _, err := receiveMessage(ctx, conn, machine, newMessageReassembler(ts))
	if err != nil {
		t.Fatal(err)
	}
	if rsp.CommandField != CommandCMoveRSP || !rsp.HasStatus || rsp.Status != StatusMoveCancel.Code {
		t.Errorf("reply to C-CANCEL = %#04x, status %#04x, want C-MOVE Cancel", rsp.CommandField, rsp.Status)
	}
	if !rsp.HasSubOpCounts || rsp.CompletedSubOperations != wantCompleted ||
		rsp.FailedSubOperations != 0 || rsp.WarningSubOperations != 0 || rsp.HasRemainingSubOp {
		t.Errorf("Cancel counts (completed/failed/warning) = %d/%d/%d, want %d/0/0",
			rsp.CompletedSubOperations, rsp.FailedSubOperations, rsp.WarningSubOperations, wantCompleted)
	}
	if err := assoc.Release(ctx); err != nil {
		t.Fatal(err)
	}
	trace.mu.Lock()
	defer trace.mu.Unlock()
	if got := len(trace.opened); got != wantOpens {
		t.Errorf("destination associations opened = %d, want %d", got, wantOpens)
	}
	for i, conn := range trace.opened {
		if conn.releases != 1 {
			t.Errorf("destination association %d answered %d A-RELEASE-RQs, want 1", i+1, conn.releases)
		}
	}
}

// startProposalFilter listens in front of a destination and closes each association whose
// A-ASSOCIATE-RQ proposes refused. It models a destination that rejects a whole proposal.
func startProposalFilter(t *testing.T, destAddr string, refused dicom.TransferSyntax) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
	})
	serve := func(client net.Conn) {
		defer func() { _ = client.Close() }()
		header := make([]byte, 6)
		if _, err := io.ReadFull(client, header); err != nil {
			return
		}
		body := make([]byte, binary.BigEndian.Uint32(header[2:6]))
		if _, err := io.ReadFull(client, body); err != nil || bytes.Contains(body, []byte(refused)) {
			return
		}
		dest, err := net.Dial("tcp", destAddr)
		if err != nil {
			return
		}
		defer func() { _ = dest.Close() }()
		if _, err := dest.Write(append(header, body...)); err != nil {
			return
		}
		wg.Go(func() {
			_, _ = io.Copy(client, dest)
			_ = client.Close()
		})
		_, _ = io.Copy(dest, client)
	}
	wg.Go(func() {
		for {
			client, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Go(func() { serve(client) })
		}
	})
	return ln.Addr().String()
}

func TestMoveContinuesAfterRefusedReplacementAssociation(t *testing.T) {
	compressed := readStoreFixture(t, "liver_j2k.dcm")
	sop, _ := compressed.DataSet.GetString(tagSOPClassUID)
	native := &dicom.File{DataSet: nativeStoreDataSet(dicom.SOPClassUID(sop))}

	destAddr, trace := startTracedMoveDestination(t, moveFixtureContexts(t, compressed), nil)
	filterAddr := startProposalFilter(t, destAddr, dicom.JPEG2000Lossless)
	moveAddr := startMoveServer(t, moveFileTestHandler{native, compressed, native, native},
		map[AETitle]string{moveFixtureDestination: filterAddr})

	received := checkMoveFiles(t, moveAddr, trace, StatusMoveSubOpsCompleteWithFailures,
		SubOperationCounts{Completed: 3, Failed: 1}, 2)
	if len(received) != 3 {
		t.Errorf("destination received %d instances, want the three with native pixel data", len(received))
	}
}
