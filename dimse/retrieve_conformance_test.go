package dimse

import (
	"context"
	"iter"
	"math"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/codeninja55/go-radx/dicom"
)

type retrieveOutcome struct {
	terminal  Status
	failed    []string
	counts    SubOperationCounts
	remaining []uint16
	unknown   int
}

func collectRetrieve(t *testing.T, assoc *Association, responses iter.Seq2[Status, *dicom.DataSet]) retrieveOutcome {
	t.Helper()
	var out retrieveOutcome
	for status, identifier := range responses {
		if status.IsPending() {
			counts := assoc.SubOperationCounts()
			if counts.RemainingKnown {
				out.remaining = append(out.remaining, counts.Remaining)
			} else {
				out.unknown++
			}
			continue
		}
		out.terminal = status
		if identifier != nil {
			out.failed, _ = identifier.GetStrings(dicom.TagFailedSOPInstanceUIDList)
		}
	}
	if err := assoc.LastError(); err != nil {
		t.Fatalf("retrieve error type = %T", err)
	}
	out.counts = assoc.SubOperationCounts()
	return out
}

func runMove(t *testing.T, handler any, destAddr string) retrieveOutcome {
	t.Helper()
	moveAddr := startMoveServer(t, handler, map[AETitle]string{moveFixtureDestination: destAddr})
	assoc, ctx, cancel := dialMoveServerSCU(t, moveAddr)
	defer cancel()
	query := dicom.NewDataSet()
	query.SetString(dicom.TagStudyInstanceUID, "1.2.3")
	out := collectRetrieve(t, assoc, assoc.Move(ctx, query, QueryLevelStudy, moveFixtureDestination))
	if err := assoc.Release(ctx); err != nil {
		t.Fatalf("release of C-MOVE association: %v", err)
	}
	return out
}

func closedAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return address
}

func TestMoveCountsEachInstanceWhenDestinationDoesNotOpen(t *testing.T) {
	handler := &movingFindHandler{instances: []*dicom.DataSet{instanceDataset("1.2.3.1"), instanceDataset("1.2.3.2")}}
	out := runMove(t, handler, closedAddress(t))
	if !out.terminal.IsFailure() {
		t.Errorf("terminal status = %s, want a Failure", out.terminal)
	}
	if out.counts.Failed != 2 || out.counts.Completed != 0 {
		t.Errorf("counts = %+v, want two failed sub-operations", out.counts)
	}
	if !slices.Equal(out.failed, []string{"1.2.3.1", "1.2.3.2"}) {
		t.Errorf("Failed SOP Instance UID List = %v, want both instances", out.failed)
	}
}

func TestMoveReportsFailedSOPInstanceUIDList(t *testing.T) {
	for _, tt := range []struct {
		name       string
		failUID    string
		wantStatus Status
		wantFailed []string
	}{
		{"one failure", "1.2.3.2", StatusMoveSubOpsCompleteWithFailures, []string{"1.2.3.2"}},
		{"no failure", "9.9.9", StatusMoveSuccess, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, destAddr, _ := startFailingDestinationSCP(t, tt.failUID)
			handler := &movingFindHandler{instances: []*dicom.DataSet{
				instanceDataset("1.2.3.1"), instanceDataset("1.2.3.2"), instanceDataset("1.2.3.3"),
			}}
			moveAddr := startMoveServer(t, handler, map[AETitle]string{"RADX-DEST": destAddr})
			assoc, ctx, cancel := dialMoveServerSCU(t, moveAddr)
			defer cancel()
			out := collectRetrieve(t, assoc, assoc.Move(ctx, dicom.NewDataSet(), QueryLevelStudy, "RADX-DEST"))
			_ = assoc.Release(ctx)
			if out.terminal != tt.wantStatus || !slices.Equal(out.failed, tt.wantFailed) {
				t.Errorf("terminal = %s, failed list = %v, want %s, %v", out.terminal, out.failed, tt.wantStatus, tt.wantFailed)
			}
		})
	}
}

func TestGetReportsFailedSOPInstanceUIDList(t *testing.T) {
	const sopClass = dicom.SOPClassUID("1.2.840.10008.5.1.4.1.1.7")
	first, second := instanceDatasetWithClass(sopClass, "1.2.3.1"), instanceDatasetWithClass(sopClass, "1.2.3.2")
	assoc := associateToGetServer(t, &gettingHandler{instances: []*dicom.DataSet{first, second}},
		sopClass, dicom.ExplicitVRLittleEndian)
	sink := &funcStoreHandler{fn: func(_ context.Context, ds *dicom.DataSet, _ OpInfo) Status {
		if uid, _ := ds.GetString(tagSOPInstanceUID); uid == "1.2.3.2" {
			return StatusStoreCannotUnderstand
		}
		return StatusStoreSuccess
	}}
	query := dicom.NewDataSet()
	query.SetString(dicom.TagStudyInstanceUID, "1.2.3")
	out := collectRetrieve(t, assoc, assoc.Get(t.Context(), query, QueryLevelStudy, sink))
	if out.terminal != StatusGetSubOpsCompleteWithFailures || !slices.Equal(out.failed, []string{"1.2.3.2"}) {
		t.Errorf("terminal = %s, failed list = %v, want a Warning that lists 1.2.3.2", out.terminal, out.failed)
	}
	if state := assoc.State(); state != Sta6 {
		t.Errorf("association state = %s, want %s", state, Sta6)
	}
}

type countingMoveHandler struct {
	*movingFindHandler
	count int
	known bool
}

func (h countingMoveHandler) CountRetrieve(context.Context, *dicom.DataSet, QueryLevel, OpInfo) (int, bool) {
	return h.count, h.known
}

func TestMovePendingResponsesReportRemaining(t *testing.T) {
	instances := []*dicom.DataSet{instanceDataset("1.2.3.1"), instanceDataset("1.2.3.2"), instanceDataset("1.2.3.3")}
	for _, tt := range []struct {
		name        string
		handler     any
		want        []uint16
		wantUnknown int
	}{
		{"count known", countingMoveHandler{&movingFindHandler{instances: instances}, 3, true}, []uint16{2, 1, 0}, 0},
		{"count too low", countingMoveHandler{&movingFindHandler{instances: instances}, 1, true}, []uint16{0, 0, 0}, 0},
		{"count unknown", countingMoveHandler{&movingFindHandler{instances: instances}, 0, false}, nil, 3},
		{"handler without a count", &movingFindHandler{instances: instances}, nil, 3},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, destAddr, _ := startDestinationSCP(t)
			moveAddr := startMoveServer(t, tt.handler, map[AETitle]string{"RADX-DEST": destAddr})
			assoc, ctx, cancel := dialMoveServerSCU(t, moveAddr)
			defer cancel()
			out := collectRetrieve(t, assoc, assoc.Move(ctx, dicom.NewDataSet(), QueryLevelStudy, "RADX-DEST"))
			_ = assoc.Release(ctx)
			if !slices.Equal(out.remaining, tt.want) || out.unknown != tt.wantUnknown {
				t.Errorf("remaining = %v with %d unknown, want %v with %d unknown",
					out.remaining, out.unknown, tt.want, tt.wantUnknown)
			}
			if out.terminal != StatusMoveSuccess || out.counts.RemainingKnown {
				t.Errorf("terminal = %s, remaining known = %t, want Success without a remaining count",
					out.terminal, out.counts.RemainingKnown)
			}
		})
	}
}

type countingGetHandler struct {
	*gettingHandler
	count int
}

func (h countingGetHandler) CountRetrieve(context.Context, *dicom.DataSet, QueryLevel, OpInfo) (int, bool) {
	return h.count, true
}

func TestGetPendingResponsesReportRemaining(t *testing.T) {
	const sopClass = dicom.SOPClassUID("1.2.840.10008.5.1.4.1.1.7")
	handler := countingGetHandler{&gettingHandler{instances: []*dicom.DataSet{
		instanceDatasetWithClass(sopClass, "1.2.3.1"), instanceDatasetWithClass(sopClass, "1.2.3.2"),
	}}, 2}
	assoc := associateToGetServer(t, handler, sopClass, dicom.ExplicitVRLittleEndian)
	query := dicom.NewDataSet()
	query.SetString(dicom.TagStudyInstanceUID, "1.2.3")
	out := collectRetrieve(t, assoc, assoc.Get(t.Context(), query, QueryLevelStudy, &recordingGetSink{}))
	if !slices.Equal(out.remaining, []uint16{1, 0}) || out.terminal != StatusGetSuccess || out.counts.RemainingKnown {
		t.Errorf("remaining = %v, terminal = %s, want [1 0] and Success without a remaining count",
			out.remaining, out.terminal)
	}
}

func TestRetrieveTerminalStatusWhenAllFailed(t *testing.T) {
	progress := &retrieveProgress{failures: 2}
	if got := moveTerminalStatus(progress); got.Code != 0xC000 || !got.IsFailure() {
		t.Errorf("C-MOVE terminal status = %s, want 0xC000 Failure", got)
	}
	if got := getTerminalStatus(progress); got.Code != 0xC000 || !got.IsFailure() {
		t.Errorf("C-GET terminal status = %s, want 0xC000 Failure", got)
	}
}

// The wire counts are 16-bit. A count that wrapped to zero made the final status of 65,536 failed
// sub-operations read as Success.
func TestRetrieveStatusPastTheSixteenBitCounts(t *testing.T) {
	progress := &retrieveProgress{}
	for range math.MaxUint16 + 1 {
		progress.fail(nil)
	}
	if got := moveTerminalStatus(progress); got.Code != 0xC000 {
		t.Errorf("C-MOVE terminal status after 65,536 failures = %s, want 0xC000 Failure", got)
	}
	if got := getTerminalStatus(progress); got.Code != 0xC000 {
		t.Errorf("C-GET terminal status after 65,536 failures = %s, want 0xC000 Failure", got)
	}
	if counts := progress.counts(); counts.Failed != math.MaxUint16 {
		t.Errorf("failed count on the wire = %d, want the largest 16-bit value", counts.Failed)
	}
	progress.complete()
	if got := moveTerminalStatus(progress); got != StatusMoveSubOpsCompleteWithFailures {
		t.Errorf("C-MOVE terminal status with one completion = %s, want the Warning", got)
	}
	if got := getTerminalStatus(progress); got != StatusGetSubOpsCompleteWithFailures {
		t.Errorf("C-GET terminal status with one completion = %s, want the Warning", got)
	}
}

type countBlockingMoveHandler struct {
	*movingFindHandler
	entered chan struct{}
}

func (h countBlockingMoveHandler) CountRetrieve(ctx context.Context, _ *dicom.DataSet, _ QueryLevel, _ OpInfo) (int, bool) {
	select {
	case h.entered <- struct{}{}:
	case <-ctx.Done():
	}
	<-ctx.Done()
	return 0, false
}

// A C-CANCEL-RQ that arrives during the count ends the retrieve with the Cancel status, also when
// the handler has its first answer ready. The retrieve repeats so that a change in goroutine timing
// cannot hide another final status.
func TestServeMoveCancelDuringCountAnswersCancel(t *testing.T) {
	_, destAddr, _ := startDestinationSCP(t)
	handler := countBlockingMoveHandler{&movingFindHandler{}, make(chan struct{})}
	moveAddr := startMoveServer(t, handler, map[AETitle]string{"RADX-DEST": destAddr})
	assoc, ctx, cancel := dialMoveServerSCU(t, moveAddr)
	defer cancel()
	t.Cleanup(func() { _ = assoc.Abort(context.Background()) })

	pcID, ts, ok := assoc.contextForQuery(studyRootMoveSOPClass)
	if !ok {
		t.Fatal("no accepted Study Root MOVE presentation context")
	}
	conn := assoc.requestor.Conn()
	m := assoc.requestor.Machine()
	identifier := dicom.NewDataSet()
	identifier.SetString(dicom.TagQueryRetrieveLevel, QueryLevelStudy.String())

	for msgID := uint16(1); msgID <= 50; msgID++ {
		rq := CommandSet{
			CommandField:        CommandCMoveRQ,
			MessageID:           msgID,
			AffectedSOPClassUID: dicom.UID(studyRootMoveSOPClass),
			HasPriority:         true,
			Priority:            PriorityMedium,
			MoveDestination:     "RADX-DEST",
			CommandDataSetType:  CommandDataSetPresent,
		}
		if err := sendMessage(ctx, conn, m, pcID, rq, identifier, ts, assoc.sendCap()); err != nil {
			t.Fatalf("send C-MOVE-RQ: error type = %T", err)
		}
		select {
		case <-handler.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("the handler never started the count")
		}
		cancelRQ := CommandSet{
			CommandField:              CommandCCancelRQ,
			MessageIDBeingRespondedTo: msgID,
			CommandDataSetType:        CommandDataSetNotPresent,
		}
		if err := sendCommand(ctx, conn, m, pcID, cancelRQ); err != nil {
			t.Fatalf("send C-CANCEL-RQ: error type = %T", err)
		}
		rsp, _, _, err := receiveMessage(ctx, conn, m, newMessageReassembler(ts))
		if err != nil {
			t.Fatalf("read C-MOVE-RSP: error type = %T", err)
		}
		if rsp.Status != StatusMoveCancel.Code {
			t.Fatalf("retrieve %d: final status = %#04x, want 0xFE00 Cancel", msgID, rsp.Status)
		}
	}
}

// singleSlotMoveHandler models a handler whose count and match stream share one resource, such as a
// pool with one connection. The stream holds the slot from the MoveFile call until its iterator ends.
type singleSlotMoveHandler struct {
	*movingFindHandler
	slot chan struct{}
}

func (h singleSlotMoveHandler) CountRetrieve(ctx context.Context, _ *dicom.DataSet, _ QueryLevel, _ OpInfo) (int, bool) {
	select {
	case h.slot <- struct{}{}:
		<-h.slot
		return len(h.instances), true
	case <-time.After(300 * time.Millisecond):
	case <-ctx.Done():
	}
	return 0, false
}

func (h singleSlotMoveHandler) MoveFile(
	_ context.Context, _ *dicom.DataSet, _ QueryLevel, _ AETitle, _ OpInfo,
) iter.Seq2[Status, *dicom.File] {
	h.slot <- struct{}{}
	return func(yield func(Status, *dicom.File) bool) {
		defer func() { <-h.slot }()
		for _, ds := range h.instances {
			if !yield(StatusMovePending, &dicom.File{DataSet: ds}) {
				return
			}
		}
	}
}

func TestServeMoveCountsBeforeItStartsTheMatches(t *testing.T) {
	handler := singleSlotMoveHandler{
		&movingFindHandler{instances: []*dicom.DataSet{instanceDataset("1.2.3.1"), instanceDataset("1.2.3.2")}},
		make(chan struct{}, 1),
	}
	_, destAddr, _ := startDestinationSCP(t)
	moveAddr := startMoveServer(t, handler, map[AETitle]string{"RADX-DEST": destAddr})
	assoc, ctx, cancel := dialMoveServerSCU(t, moveAddr)
	defer cancel()
	out := collectRetrieve(t, assoc, assoc.Move(ctx, dicom.NewDataSet(), QueryLevelStudy, "RADX-DEST"))
	_ = assoc.Release(ctx)
	if !slices.Equal(out.remaining, []uint16{1, 0}) || out.terminal != StatusMoveSuccess {
		t.Errorf("remaining = %v with %d unknown, terminal = %s, want [1 0] and Success",
			out.remaining, out.unknown, out.terminal)
	}
}

type countBlockingGetHandler struct {
	*gettingHandler
	entered chan struct{}
}

func (h countBlockingGetHandler) CountRetrieve(ctx context.Context, _ *dicom.DataSet, _ QueryLevel, _ OpInfo) (int, bool) {
	close(h.entered)
	select {
	case <-ctx.Done():
	case <-time.After(500 * time.Millisecond):
	}
	return 0, false
}

// A C-GET has no sub-operation in flight during the count, so nothing read a C-CANCEL-RQ then. A
// retrieve without matches answered Success after the cancel.
func TestServeGetCancelDuringCountAnswersCancel(t *testing.T) {
	handler := countBlockingGetHandler{&gettingHandler{}, make(chan struct{})}
	assoc, ctx, cancel := dialGetServerSCU(t, startGetServer(t, handler))
	defer cancel()
	t.Cleanup(func() { _ = assoc.Abort(context.Background()) })

	pcID, ts, ok := assoc.contextForQuery(studyRootGetSOPClass)
	if !ok {
		t.Fatal("no accepted Study Root GET presentation context")
	}
	conn := assoc.requestor.Conn()
	m := assoc.requestor.Machine()
	identifier := dicom.NewDataSet()
	identifier.SetString(dicom.TagQueryRetrieveLevel, QueryLevelStudy.String())
	const msgID = uint16(7)
	rq := CommandSet{
		CommandField:        CommandCGetRQ,
		MessageID:           msgID,
		AffectedSOPClassUID: dicom.UID(studyRootGetSOPClass),
		HasPriority:         true,
		Priority:            PriorityMedium,
		CommandDataSetType:  CommandDataSetPresent,
	}
	if err := sendMessage(ctx, conn, m, pcID, rq, identifier, ts, assoc.sendCap()); err != nil {
		t.Fatalf("send C-GET-RQ: error type = %T", err)
	}
	select {
	case <-handler.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the handler never started the count")
	}
	cancelRQ := CommandSet{
		CommandField:              CommandCCancelRQ,
		MessageIDBeingRespondedTo: msgID,
		CommandDataSetType:        CommandDataSetNotPresent,
	}
	if err := sendCommand(ctx, conn, m, pcID, cancelRQ); err != nil {
		t.Fatalf("send C-CANCEL-RQ: error type = %T", err)
	}
	rsp, _, _, err := receiveMessage(ctx, conn, m, newMessageReassembler(ts))
	if err != nil {
		t.Fatalf("read C-GET-RSP: error type = %T", err)
	}
	if rsp.CommandField != CommandCGetRSP || rsp.Status != StatusGetCancel.Code {
		t.Errorf("final status = %#04x, want 0xFE00 Cancel", rsp.Status)
	}
}

// A C-CANCEL-RQ that is queued when a match is ready must win, for an instance, for the end of the
// matches and for a final status of the handler.
func TestNextMoveEventPrefersAQueuedCancel(t *testing.T) {
	for _, tt := range []struct {
		name  string
		match findMatch[*dicom.File]
	}{
		{"instance", findMatch[*dicom.File]{status: StatusMovePending, identifier: &dicom.File{}, ok: true}},
		{"end of matches", findMatch[*dicom.File]{}},
		{"final status of the handler", findMatch[*dicom.File]{status: StatusMoveSuccess, ok: true}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for range 200 {
				watcher := &findCancelWatcher{result: make(chan findCancelResult, 1)}
				watcher.result <- findCancelResult{}
				matches := &findMatchPump[*dicom.File]{ch: make(chan findMatch[*dicom.File], 1)}
				matches.ch <- tt.match
				_, res, err := nextMoveEvent(t.Context(), watcher, matches)
				if err != nil || res == nil {
					t.Fatalf("event = a match with error %v, want the queued cancel", err)
				}
			}
		})
	}
}
