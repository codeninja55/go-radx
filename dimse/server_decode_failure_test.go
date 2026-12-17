package dimse

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/codeninja55/go-radx/dicom"
	"github.com/codeninja55/go-radx/dimse/dul"
	"github.com/codeninja55/go-radx/dimse/pdu"
)

const ctImageStorage dicom.SOPClassUID = "1.2.840.10008.5.1.4.1.1.2"

// decodePHISentinel is a synthetic patient name placed in the undecodable data set so a test can prove
// no data set value reaches the error hook.
const decodePHISentinel = "SENTINEL^NOTFORLOGS"

type reportedError struct {
	err  error
	info ServerErrorInfo
}

func collectServerErrors() (chan reportedError, ServerOption) {
	ch := make(chan reportedError, 8)
	return ch, WithErrorHandler(func(err error, info ServerErrorInfo) {
		ch <- reportedError{err: err, info: info}
	})
}

func awaitReported(t *testing.T, ch chan reportedError) reportedError {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("error handler was not called")
		return reportedError{}
	}
}

// writeRawPDVs writes hand-built PDVs on the SCU side of an established association, one PDV per
// P-DATA-TF, advancing the SCU state machine as sendMessage does.
func writeRawPDVs(ctx context.Context, t *testing.T, assoc *Association, pdvs ...pdu.PresentationDataValue) {
	t.Helper()
	conn, m := assoc.requestor.Conn(), assoc.requestor.Machine()
	for _, pdv := range pdvs {
		if _, _, err := m.Apply(dul.Evt9); err != nil {
			t.Fatalf("advance SCU machine: %v", err)
		}
		if err := conn.WritePDU(ctx, &pdu.DataTF{Items: []pdu.PresentationDataValue{pdv}}); err != nil {
			t.Fatalf("write P-DATA-TF: %v", err)
		}
	}
}

// overrunDataSet returns an Explicit VR Little Endian data set holding one Patient Name element
// whose declared length (256) runs past the end of the data set; its value bytes are decodePHISentinel.
// An element that overruns the data set is structurally broken whatever the value rules are, and
// putting the sentinel in the offending element proves the decode error does not echo it.
func overrunDataSet(t *testing.T, ts dicom.TransferSyntax) []byte {
	t.Helper()
	if ts != dicom.ExplicitVRLittleEndian {
		t.Fatalf("accepted transfer syntax %s, want Explicit VR Little Endian for the hand-built bytes", ts)
	}
	b := []byte{0x10, 0x00, 0x10, 0x00, 'P', 'N', 0x00, 0x01}
	return append(b, decodePHISentinel...)
}

func associateForStore(ctx context.Context, t *testing.T, srv *Server) (*Association, uint8, dicom.TransferSyntax) {
	t.Helper()
	scu, err := NewAE(AETitle("RADX-SCU"))
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	assoc, err := scu.Associate(ctx, srv.Addr().String(), AETitle("RADX-SCP"), echoAndStorageContexts())
	if err != nil {
		t.Fatalf("Associate: %v", err)
	}
	pcID, ts, ok := assoc.contextForStorage(ctImageStorage, "", false)
	if !ok {
		t.Fatalf("no accepted context for %s", ctImageStorage)
	}
	return assoc, pcID, ts
}

// TestServerUndecodableStoreDataSetGetsFailureResponse covers a C-STORE whose command set is
// readable but whose data set is not: the SCP answers with a 0xC210 C-STORE-RSP (in the "Error:
// Cannot understand" Cxxx range of PS3.4 Table B.2-1), does not call the handler, reports the
// failure to the error hook without any data set value, and keeps the association usable.
func TestServerUndecodableStoreDataSetGetsFailureResponse(t *testing.T) {
	h := &serverTestHandler{echoStatus: StatusEchoSuccess, storeStatus: StatusStoreSuccess}
	reported, opt := collectServerErrors()
	srv, _ := startServer(t, h, opt)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	assoc, pcID, ts := associateForStore(ctx, t, srv)

	const msgID uint16 = 7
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

	rsp, _, err := receiveCommand(ctx, assoc.requestor.Conn(), assoc.requestor.Machine(), defaultReceiveLimits())
	if err != nil {
		t.Fatalf("no C-STORE-RSP for the undecodable data set: %v", err)
	}
	if rsp.CommandField != CommandCStoreRSP || !rsp.HasStatus || rsp.Status != StatusStoreDecodeFailure.Code {
		t.Fatalf("response = field 0x%04X status 0x%04X, want C-STORE-RSP 0x%04X",
			rsp.CommandField, rsp.Status, StatusStoreDecodeFailure.Code)
	}
	if rsp.MessageIDBeingRespondedTo != msgID {
		t.Errorf("MessageIDBeingRespondedTo = %d, want %d", rsp.MessageIDBeingRespondedTo, msgID)
	}

	got := awaitReported(t, reported)
	if _, ok := errors.AsType[*DataSetDecodeError](got.err); !ok {
		t.Errorf("reported error = %T %v, want *DataSetDecodeError", got.err, got.err)
	}
	if !errors.Is(got.err, io.ErrUnexpectedEOF) {
		t.Errorf("reported error %v does not unwrap to io.ErrUnexpectedEOF", got.err)
	}
	want := ServerErrorInfo{CallingAETitle: "RADX-SCU", CalledAETitle: "RADX-SCP", SOPClassUID: ctImageStorage, MessageID: msgID}
	if got.info != want {
		t.Errorf("reported info = %+v, want %+v", got.info, want)
	}
	if strings.Contains(got.err.Error(), "SENTINEL") {
		t.Errorf("reported error carries a data set value: %v", got.err)
	}

	h.mu.Lock()
	stored := h.storedDS
	h.mu.Unlock()
	if stored != nil {
		t.Error("handler was called for an undecodable data set")
	}

	status, err := assoc.Echo(ctx)
	if err != nil || !status.IsSuccess() {
		t.Fatalf("C-ECHO after the failure response: status %s, err %v; the association should stay usable", status, err)
	}
	if err := assoc.Release(ctx); err != nil {
		t.Fatalf("Release: %v", err)
	}
}

// TestServerUnprocessableMessageIsAborted covers a message the SCP cannot process at all (a data
// set PDV with no command set before it): the SCP sends an A-ABORT (PS3.8 §9.3.8) instead of only
// closing the transport, and reports the fault to the error hook.
func TestServerUnprocessableMessageIsAborted(t *testing.T) {
	h := &serverTestHandler{echoStatus: StatusEchoSuccess, storeStatus: StatusStoreSuccess}
	reported, opt := collectServerErrors()
	srv, _ := startServer(t, h, opt)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	assoc, pcID, _ := associateForStore(ctx, t, srv)

	writeRawPDVs(ctx, t, assoc, pdu.PresentationDataValue{
		PresentationContextID: pcID,
		MessageControlHeader:  pdu.MakeControlHeader(false, true),
		Data:                  []byte{0x08, 0x00, 0x18, 0x00},
	})

	p, err := assoc.requestor.Conn().ReadPDU(ctx)
	if err != nil {
		t.Fatalf("SCP sent no A-ABORT before closing: %v", err)
	}
	ab, ok := p.(*pdu.Abort)
	if !ok {
		t.Fatalf("SCP sent %s, want A-ABORT", p.Type())
	}
	if ab.Source != pdu.AbortSourceServiceUser {
		t.Errorf("A-ABORT source = %d, want %d (service-user)", ab.Source, pdu.AbortSourceServiceUser)
	}

	got := awaitReported(t, reported)
	if _, ok := errors.AsType[*ProtocolError](got.err); !ok {
		t.Errorf("reported error = %T %v, want *ProtocolError", got.err, got.err)
	}
	if got.info.CallingAETitle != "RADX-SCU" || got.info.CalledAETitle != "RADX-SCP" {
		t.Errorf("reported info = %+v, want the association's AE titles", got.info)
	}
}

// TestServerUndecodableDataSetOnOtherCommandIsAborted covers an undecodable data set that comes
// with a command other than C-STORE (here a C-FIND-RQ): no failure response is defined for it on
// this path, so the SCP aborts and reports the *DataSetDecodeError with the command's identity.
func TestServerUndecodableDataSetOnOtherCommandIsAborted(t *testing.T) {
	h := &serverTestHandler{echoStatus: StatusEchoSuccess, storeStatus: StatusStoreSuccess}
	reported, opt := collectServerErrors()
	srv, _ := startServer(t, h, opt)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	assoc, pcID, ts := associateForStore(ctx, t, srv)

	const msgID uint16 = 9
	cmdBytes, err := CommandSet{
		CommandField:        CommandCFindRQ,
		MessageID:           msgID,
		AffectedSOPClassUID: dicom.UID(ctImageStorage),
		Priority:            PriorityMedium,
		CommandDataSetType:  CommandDataSetPresent,
	}.Encode()
	if err != nil {
		t.Fatalf("encode command: %v", err)
	}
	writeRawPDVs(ctx, t, assoc,
		pdu.PresentationDataValue{PresentationContextID: pcID, MessageControlHeader: pdu.MakeControlHeader(true, true), Data: cmdBytes},
		pdu.PresentationDataValue{PresentationContextID: pcID, MessageControlHeader: pdu.MakeControlHeader(false, true), Data: overrunDataSet(t, ts)},
	)

	p, err := assoc.requestor.Conn().ReadPDU(ctx)
	if err != nil {
		t.Fatalf("SCP sent no A-ABORT before closing: %v", err)
	}
	if _, ok := p.(*pdu.Abort); !ok {
		t.Fatalf("SCP sent %s, want A-ABORT", p.Type())
	}

	got := awaitReported(t, reported)
	if _, ok := errors.AsType[*DataSetDecodeError](got.err); !ok {
		t.Errorf("reported error = %T %v, want *DataSetDecodeError", got.err, got.err)
	}
	want := ServerErrorInfo{CallingAETitle: "RADX-SCU", CalledAETitle: "RADX-SCP", SOPClassUID: ctImageStorage, MessageID: msgID}
	if got.info != want {
		t.Errorf("reported info = %+v, want %+v", got.info, want)
	}
	if strings.Contains(got.err.Error(), "SENTINEL") {
		t.Errorf("reported error carries a data set value: %v", got.err)
	}
}
