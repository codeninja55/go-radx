package dimse

import (
	"context"
	"testing"
	"time"

	"github.com/codeninja55/go-radx/dicom"
)

// readResponse reads the next DIMSE command the SCP sends on assoc.
func readResponse(ctx context.Context, t *testing.T, assoc *Association) (CommandSet, error) {
	t.Helper()
	rsp, _, err := receiveCommand(ctx, assoc.requestor.Conn(), assoc.requestor.Machine(), defaultReceiveLimits())
	return rsp, err
}

// TestServerUndecodableStoreWithoutStoreHandlerIsNotSupported covers an undecodable C-STORE to a
// Server whose handler does not store. It gets the same answer a decodable one gets, 0x0122 "Refused:
// SOP Class Not Supported", because the data set is irrelevant to that refusal; the association
// continues.
func TestServerUndecodableStoreWithoutStoreHandlerIsNotSupported(t *testing.T) {
	srv, _ := startServer(t, &echoOnlyHandler{status: StatusEchoSuccess})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	assoc, pcID, ts := associateForStore(ctx, t, srv)

	sendUndecodable(ctx, t, assoc, pcID, ts, CommandSet{
		CommandField:           CommandCStoreRQ,
		MessageID:              6,
		AffectedSOPClassUID:    dicom.UID(ctImageStorage),
		AffectedSOPInstanceUID: "1.2.3.4.5",
		Priority:               PriorityMedium,
		CommandDataSetType:     CommandDataSetPresent,
	})
	rsp, err := readResponse(ctx, t, assoc)
	if err != nil {
		t.Fatalf("no C-STORE-RSP: %v", err)
	}
	if rsp.Status != StatusSOPClassNotSupported.Code {
		t.Fatalf("status 0x%04X, want 0x%04X", rsp.Status, StatusSOPClassNotSupported.Code)
	}
	if status, err := assoc.Echo(ctx); err != nil || !status.IsSuccess() {
		t.Fatalf("C-ECHO after the refusal: %s, %v; the association should stay usable", status, err)
	}
	_ = assoc.Release(ctx)
}
