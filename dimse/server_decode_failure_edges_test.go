package dimse

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/codeninja55/go-radx/dicom"
	"github.com/codeninja55/go-radx/dimse/pdu"
)

// mppsSOPClass is Modality Performed Procedure Step, an N-service SOP Class whose N-SET names it in
// Requested SOP Class UID rather than Affected.
const mppsSOPClass = "1.2.840.10008.3.1.2.3.3"

// sendUndecodable writes cmd followed by a data set that overruns its declared length.
func sendUndecodable(ctx context.Context, t *testing.T, assoc *Association, pcID uint8, ts dicom.TransferSyntax, cmd CommandSet) {
	t.Helper()
	raw, err := cmd.Encode()
	if err != nil {
		t.Fatalf("encode command: %v", err)
	}
	writeRawPDVs(ctx, t, assoc,
		pdu.PresentationDataValue{PresentationContextID: pcID, MessageControlHeader: pdu.MakeControlHeader(true, true), Data: raw},
		pdu.PresentationDataValue{PresentationContextID: pcID, MessageControlHeader: pdu.MakeControlHeader(false, true), Data: overrunDataSet(t, ts)},
	)
}

// TestServerUndecodableStoreOnOtherSOPClassContextIsAborted covers an undecodable C-STORE whose
// Affected SOP Class differs from the abstract syntax of the context it arrived on. That is a
// protocol fault whatever the data set holds, so the SCP aborts rather than answering it.
func TestServerUndecodableStoreOnOtherSOPClassContextIsAborted(t *testing.T) {
	h := &serverTestHandler{echoStatus: StatusEchoSuccess, storeStatus: StatusStoreSuccess}
	reported, opt := collectServerErrors()
	srv, _ := startServer(t, h, opt)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	assoc, ctPCID, ts := associateForStore(ctx, t, srv)

	sendUndecodable(ctx, t, assoc, ctPCID, ts, CommandSet{
		CommandField:           CommandCStoreRQ,
		MessageID:              5,
		AffectedSOPClassUID:    dicom.UID("1.2.840.10008.5.1.4.1.1.4"), // MR, on the CT context
		AffectedSOPInstanceUID: "1.2.3.4.5",
		Priority:               PriorityMedium,
		CommandDataSetType:     CommandDataSetPresent,
	})

	p, err := assoc.requestor.Conn().ReadPDU(ctx)
	if err != nil {
		t.Fatalf("SCP sent nothing before closing: %v", err)
	}
	if _, ok := p.(*pdu.Abort); !ok {
		t.Fatalf("SCP sent %s for a C-STORE on another SOP Class's context, want A-ABORT", p.Type())
	}
	got := awaitReported(t, reported)
	if _, ok := errors.AsType[*ProtocolError](got.err); !ok {
		t.Errorf("reported %T %v, want *ProtocolError", got.err, got.err)
	}
}

// TestValidateStoreInstanceKeepsUIDsOutOfDetail covers the instance mismatch fault: its detail
// reaches the error handler, so it must not carry either SOP Instance UID.
func TestValidateStoreInstanceKeepsUIDsOutOfDetail(t *testing.T) {
	const commandUID = "1.2.826.0.1.3680043.10.999.111"
	const dataSetUID = "1.2.826.0.1.3680043.10.999.222"
	ds := dicom.NewDataSet()
	ds.SetString(tagSOPInstanceUID, dataSetUID)
	err := validateStoreInstance(CommandSet{AffectedSOPInstanceUID: commandUID}, ds, Sta6)
	if err == nil {
		t.Fatal("validateStoreInstance accepted mismatched instance UIDs")
	}
	if strings.Contains(err.Error(), commandUID) || strings.Contains(err.Error(), dataSetUID) {
		t.Fatalf("fault detail carries a SOP Instance UID: %v", err)
	}
}

// TestServerUndecodableNSetReportsRequestedSOPClass covers a fault on an N-service request, which
// names its SOP Class in Requested SOP Class UID: the error handler must still receive it.
func TestServerUndecodableNSetReportsRequestedSOPClass(t *testing.T) {
	h := &serverTestHandler{echoStatus: StatusEchoSuccess, storeStatus: StatusStoreSuccess}
	reported, opt := collectServerErrors()
	srv, _ := startServer(t, h, opt)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	assoc, pcID, ts := associateForStore(ctx, t, srv)

	const msgID uint16 = 11
	sendUndecodable(ctx, t, assoc, pcID, ts, CommandSet{
		CommandField:            CommandNSetRQ,
		MessageID:               msgID,
		RequestedSOPClassUID:    dicom.UID(mppsSOPClass),
		RequestedSOPInstanceUID: "1.2.3.4.6",
		CommandDataSetType:      CommandDataSetPresent,
	})

	got := awaitReported(t, reported)
	if got.info.SOPClassUID != mppsSOPClass || got.info.MessageID != msgID {
		t.Fatalf("reported info = %+v, want SOP Class %s and Message ID %d", got.info, mppsSOPClass, msgID)
	}
}
