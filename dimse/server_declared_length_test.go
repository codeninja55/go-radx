package dimse

import (
	"bytes"
	"compress/flate"
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/codeninja55/go-radx/dicom"
	"github.com/codeninja55/go-radx/dimse/pdu"
)

// TestServerDeflatedDeclaredLengthBoundsAllocation checks that a Server's allocation for a received
// data set follows the bytes received, not a length the data set declares, and that the Server
// answers and keeps the association.
func TestServerDeflatedDeclaredLengthBoundsAllocation(t *testing.T) {
	const declared = 200 << 20
	const stores = 5

	var raw bytes.Buffer
	fw, err := flate.NewWriter(&raw, flate.BestCompression)
	if err != nil {
		t.Fatalf("flate.NewWriter: %v", err)
	}
	if _, err := fw.Write(declaredPixelDataHeader(declared)); err != nil {
		t.Fatalf("deflate: %v", err)
	}
	if err := fw.Close(); err != nil {
		t.Fatalf("deflate close: %v", err)
	}

	h := &storeOnlyHandler{status: StatusStoreSuccess}
	addr := startLimitedStoreServerWith(t, h, nil, WithMaxMessageBytes(64<<10))
	scu, err := NewAE(AETitle("RADX-SCU"))
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	assoc, err := scu.Associate(ctx, addr, AETitle("RADX-SCP"), deflatedContexts())
	if err != nil {
		t.Fatalf("Associate: %v", err)
	}
	defer func() { _ = assoc.Release(ctx) }()
	const pcID = 3

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for i := range stores {
		cmd, err := CommandSet{
			CommandField:           CommandCStoreRQ,
			MessageID:              uint16(i + 1),
			AffectedSOPClassUID:    dicom.UID("1.2.840.10008.5.1.4.1.1.4"),
			AffectedSOPInstanceUID: "1.2.826.0.1.3680043.10.999.9",
			Priority:               PriorityMedium,
			CommandDataSetType:     CommandDataSetPresent,
		}.Encode()
		if err != nil {
			t.Fatalf("encode command: %v", err)
		}
		writeRawPDVs(ctx, t, assoc,
			pdu.PresentationDataValue{PresentationContextID: pcID, MessageControlHeader: pdu.MakeControlHeader(true, true), Data: cmd},
			pdu.PresentationDataValue{PresentationContextID: pcID, MessageControlHeader: pdu.MakeControlHeader(false, true), Data: raw.Bytes()},
		)
		rsp, _, err := receiveCommand(ctx, assoc.requestor.Conn(), assoc.requestor.Machine(), defaultReceiveLimits())
		if err != nil {
			t.Fatalf("store %d: no C-STORE-RSP: %v", i+1, err)
		}
		if rsp.Status != StatusStoreDecodeFailure.Code {
			t.Fatalf("store %d: status 0x%04X, want 0x%04X", i+1, rsp.Status, StatusStoreDecodeFailure.Code)
		}
	}
	runtime.ReadMemStats(&after)
	if n := after.TotalAlloc - before.TotalAlloc; n > 64<<20 {
		t.Fatalf("%d C-STOREs whose values never arrived allocated %d MiB; allocation must follow the bytes received", stores, n>>20)
	}
}
