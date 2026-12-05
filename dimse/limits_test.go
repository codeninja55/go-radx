package dimse

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/codeninja55/go-radx/dicom"
	"github.com/codeninja55/go-radx/dimse/pdu"
)

// tagImageComments is (0020,4000) Image Comments, an LT element the limit tests size freely: a long
// text value is the cheapest way to build an element of a chosen length without pixel data.
var tagImageComments = dicom.NewTag(0x0020, 0x4000)

// storeDataSetWithComment builds a minimal storable dataset carrying an Image Comments value of n
// bytes, so a test controls the size of one element (and of the whole message) exactly.
func storeDataSetWithComment(n int) *dicom.DataSet {
	ds := sampleStoreDataSet()
	ds.SetString(tagImageComments, strings.Repeat("A", n))
	return ds
}

// datasetPDV wraps raw dataset bytes in one last-fragment dataset PDV on context 1.
func datasetPDV(data []byte) pdu.PresentationDataValue {
	return pdu.PresentationDataValue{
		PresentationContextID: 1,
		MessageControlHeader:  pdu.MakeControlHeader(false, true),
		Data:                  data,
	}
}

// commandPDVWithDataset is a complete C-STORE-RQ command PDV that declares a dataset follows.
func commandPDVWithDataset(t *testing.T) pdu.PresentationDataValue {
	t.Helper()
	cmd := CommandSet{
		CommandField:           CommandCStoreRQ,
		MessageID:              1,
		AffectedSOPClassUID:    dicom.UID("1.2.840.10008.5.1.4.1.1.4"),
		AffectedSOPInstanceUID: dicom.UID("1.2.3.4"),
		CommandDataSetType:     CommandDataSetPresent,
	}
	raw, err := cmd.Encode()
	if err != nil {
		t.Fatalf("encode command: %v", err)
	}
	return pdu.PresentationDataValue{
		PresentationContextID: 1,
		MessageControlHeader:  pdu.MakeControlHeader(true, true),
		Data:                  raw,
	}
}

// encodeExplicit encodes ds as a bare Explicit VR Little Endian element stream.
func encodeExplicit(t *testing.T, ds *dicom.DataSet) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := dicom.EncodeDataSet(&buf, ds, dicom.ExplicitVRLittleEndian); err != nil {
		t.Fatalf("EncodeDataSet: %v", err)
	}
	return buf.Bytes()
}

// declaredPixelDataHeader is an Explicit VR LE (7FE0,0010) OW header declaring a value of n bytes
// with no value bytes after it. It lets a test present a huge declared length to the decoder without
// allocating it.
func declaredPixelDataHeader(n uint32) []byte {
	h := make([]byte, 12)
	binary.LittleEndian.PutUint16(h[0:], 0x7FE0)
	binary.LittleEndian.PutUint16(h[2:], 0x0010)
	copy(h[4:], "OW")
	binary.LittleEndian.PutUint32(h[8:], n)
	return h
}

// reassemble feeds a command PDV and one dataset PDV to r and returns the dataset error, if any.
func reassemble(t *testing.T, r *messageReassembler, data []byte) error {
	t.Helper()
	if _, err := r.add(commandPDVWithDataset(t)); err != nil {
		t.Fatalf("command PDV: %v", err)
	}
	_, err := r.add(datasetPDV(data))
	return err
}

func newLimitedReassembler(t *testing.T, opts ...AEOption) *messageReassembler {
	t.Helper()
	ae, err := NewAE(AETitle("LIMITS"), opts...)
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	return newMessageReassembler(dicom.ExplicitVRLittleEndian).withLimits(ae.config().limits)
}

func TestNewAEValidatesReceiveLimits(t *testing.T) {
	tests := []struct {
		name    string
		opts    []AEOption
		wantErr bool
	}{
		{name: "defaults", opts: nil},
		{name: "element limit lowered", opts: []AEOption{WithMaxElementLen(1024)}},
		{name: "element limit raised", opts: []AEOption{WithMaxElementLen(512 << 20)}},
		{name: "message limit lowered alone", opts: []AEOption{WithMaxMessageBytes(4096)}},
		{name: "message limit raised", opts: []AEOption{WithMaxMessageBytes(4 << 30)}},
		{name: "both lowered and consistent", opts: []AEOption{WithMaxElementLen(1024), WithMaxMessageBytes(4096)}},
		{name: "message equal to element", opts: []AEOption{WithMaxElementLen(4096), WithMaxMessageBytes(4096)}},
		{name: "zero element limit", opts: []AEOption{WithMaxElementLen(0)}, wantErr: true},
		{name: "zero message limit", opts: []AEOption{WithMaxMessageBytes(0)}, wantErr: true},
		{name: "negative message limit", opts: []AEOption{WithMaxMessageBytes(-1)}, wantErr: true},
		{name: "message smaller than element", opts: []AEOption{WithMaxElementLen(8192), WithMaxMessageBytes(4096)}, wantErr: true},
		{name: "message smaller than element, reverse order", opts: []AEOption{WithMaxMessageBytes(4096), WithMaxElementLen(8192)}, wantErr: true},
		{name: "element above the default message limit", opts: []AEOption{WithMaxElementLen(3 << 30)}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewAE(AETitle("LIMITS"), tt.opts...)
			if tt.wantErr {
				if _, ok := errors.AsType[*ValidationError](err); !ok {
					t.Fatalf("NewAE error = %v (%T), want *ValidationError", err, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("NewAE error = %v, want nil", err)
			}
		})
	}
}

func TestReceiveLimitsDefaultsUnchanged(t *testing.T) {
	r := newLimitedReassembler(t)
	if r.maxBytes != defaultMaxMessageBytes {
		t.Errorf("default message limit = %d, want %d", r.maxBytes, defaultMaxMessageBytes)
	}

	err := reassemble(t, r, declaredPixelDataHeader(256<<20+1))
	lim, ok := errors.AsType[*dicom.LimitExceededError](err)
	if !ok {
		t.Fatalf("declared 256 MiB + 1 element: error = %v, want *dicom.LimitExceededError", err)
	}
	if lim.Kind != "element-length" || lim.Limit != 256<<20 {
		t.Errorf("limit error = %+v, want element-length at 256 MiB", lim)
	}
}

func TestReceiveLimitsZeroValueKeepsDefaults(t *testing.T) {
	r := newMessageReassembler(dicom.ExplicitVRLittleEndian).withLimits(receiveLimits{})
	if r.maxBytes != defaultMaxMessageBytes {
		t.Errorf("zero receiveLimits message limit = %d, want the default %d", r.maxBytes, defaultMaxMessageBytes)
	}
	if err := reassemble(t, r, encodeExplicit(t, storeDataSetWithComment(512))); err != nil {
		t.Fatalf("zero receiveLimits refused a small message: %v", err)
	}
}

func TestReceiveLimitsElementLimitLowered(t *testing.T) {
	over := encodeExplicit(t, storeDataSetWithComment(2048))
	err := reassemble(t, newLimitedReassembler(t, WithMaxElementLen(1024)), over)
	lim, ok := errors.AsType[*dicom.LimitExceededError](err)
	if !ok {
		t.Fatalf("2 KiB element under a 1 KiB limit: error = %v, want *dicom.LimitExceededError", err)
	}
	if lim.Kind != "element-length" || lim.Limit != 1024 || lim.Actual != 2048 {
		t.Errorf("limit error = %+v, want element-length 2048 > 1024", lim)
	}

	under := encodeExplicit(t, storeDataSetWithComment(512))
	if err := reassemble(t, newLimitedReassembler(t, WithMaxElementLen(1024)), under); err != nil {
		t.Fatalf("512-byte element under a 1 KiB limit: error = %v, want nil", err)
	}
}

func TestReceiveLimitsElementLimitRaised(t *testing.T) {
	const declared = 300 << 20
	err := reassemble(t, newLimitedReassembler(t, WithMaxElementLen(512<<20)), declaredPixelDataHeader(declared))
	if _, ok := errors.AsType[*dicom.LimitExceededError](err); ok {
		t.Fatalf("declared 300 MiB element under a 512 MiB limit: got a limit error %v", err)
	}
	// Only the header is present, so the decoder must reach the truncation check that runs after the
	// element-length check.
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("declared 300 MiB element with no value bytes: error = %v, want io.ErrUnexpectedEOF", err)
	}
}

func TestReceiveLimitsMessageLimitLowered(t *testing.T) {
	r := newLimitedReassembler(t, WithMaxMessageBytes(4096))
	err := reassemble(t, r, encodeExplicit(t, storeDataSetWithComment(6000)))
	if _, ok := errors.AsType[*ProtocolError](err); !ok || !strings.Contains(err.Error(), "4096-byte maximum message size") {
		t.Fatalf("6 KB dataset under a 4 KiB message limit: error = %v, want the message-size *ProtocolError", err)
	}
	if len(r.datasetBytes) != 0 {
		t.Errorf("over-limit dataset was appended (%d bytes); the limit must refuse before allocating", len(r.datasetBytes))
	}

	under := encodeExplicit(t, storeDataSetWithComment(512))
	if err := reassemble(t, newLimitedReassembler(t, WithMaxMessageBytes(4096)), under); err != nil {
		t.Fatalf("small dataset under a 4 KiB message limit: error = %v, want nil", err)
	}
}

// startLimitedStoreServer serves a store handler from an AE built with opts.
func startLimitedStoreServer(t *testing.T, h StoreHandler, opts ...AEOption) string {
	t.Helper()
	ae, err := NewAE(AETitle("RADX-SCP"), opts...)
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	srv := NewServer(ae, echoAndStorageContexts(), h)
	served := make(chan error, 1)
	go func() { served <- srv.ListenAndServe(context.Background(), "127.0.0.1:0") }()
	waitForAddr(t, srv)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		<-served
	})
	return srv.Addr().String()
}

// storeOnce opens an association, sends one C-STORE of ds, and returns the store status and error.
func storeOnce(t *testing.T, addr string, ds *dicom.DataSet) (Status, error) {
	t.Helper()
	scu, err := NewAE(AETitle("RADX-SCU"))
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	assoc, err := scu.Associate(ctx, addr, AETitle("RADX-SCP"), echoAndStorageContexts())
	if err != nil {
		t.Fatalf("Associate: %v", err)
	}
	status, err := assoc.Store(ctx, ds)
	if err == nil {
		_ = assoc.Release(ctx)
	}
	return status, err
}

func TestServerHonoursReceiveLimits(t *testing.T) {
	tests := []struct {
		name      string
		opts      []AEOption
		comment   int
		wantStore bool
	}{
		{name: "element over lowered limit", opts: []AEOption{WithMaxElementLen(1024)}, comment: 2048},
		{name: "element under lowered limit", opts: []AEOption{WithMaxElementLen(1024)}, comment: 512, wantStore: true},
		{name: "message over lowered limit", opts: []AEOption{WithMaxMessageBytes(4096)}, comment: 6000},
		{name: "message under lowered limit", opts: []AEOption{WithMaxMessageBytes(4096)}, comment: 512, wantStore: true},
		{name: "defaults", comment: 6000, wantStore: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := &storeOnlyHandler{status: StatusStoreSuccess}
			addr := startLimitedStoreServer(t, h, tt.opts...)

			status, err := storeOnce(t, addr, storeDataSetWithComment(tt.comment))

			h.mu.Lock()
			stored := h.storedDS != nil
			h.mu.Unlock()
			if stored != tt.wantStore {
				t.Fatalf("handler called = %v, want %v (store status %s, err %v)", stored, tt.wantStore, status, err)
			}
			if tt.wantStore && (err != nil || !status.IsSuccess()) {
				t.Fatalf("store = %s, %v; want success", status, err)
			}
			if !tt.wantStore && err == nil {
				t.Fatalf("store over the server's limit returned status %s and no error; want the association to fail", status)
			}
		})
	}
}

func TestAssociationHonoursReceiveLimits(t *testing.T) {
	tests := []struct {
		name      string
		comment   int
		wantLimit bool
	}{
		{name: "identifier element over lowered limit", comment: 2048, wantLimit: true},
		{name: "identifier element under lowered limit", comment: 512},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			match := dicom.NewDataSet()
			match.SetString(dicom.TagStudyInstanceUID, "1.2.3.1")
			match.SetString(tagImageComments, strings.Repeat("A", tt.comment))
			canned := &cannedFindHandler{results: []findResponse{
				{status: StatusFindPending.Code, identifier: match},
				{status: StatusFindSuccess.Code},
			}}
			addr := startFindServer(t, &findScpHandler{h: canned})

			ae, err := NewAE(AETitle("FINDSCU"), WithDIMSETimeout(3*time.Second), WithMaxElementLen(1024))
			if err != nil {
				t.Fatalf("NewAE: %v", err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			assoc, err := ae.Associate(ctx, addr, AETitle("RADX-SCP"), QueryRetrieveContexts())
			if err != nil {
				t.Fatalf("Associate: %v", err)
			}
			defer func() { _ = assoc.Abort(ctx) }()

			query := dicom.NewDataSet()
			query.SetEmpty(dicom.TagStudyInstanceUID)
			matches := 0
			for status, ds := range assoc.Find(ctx, query, QueryLevelStudy) {
				if status.IsPending() && ds != nil {
					matches++
				}
			}
			err = assoc.LastError()
			_, isLimit := errors.AsType[*dicom.LimitExceededError](err)
			if isLimit != tt.wantLimit {
				t.Fatalf("Find LastError = %v; want limit error = %v", err, tt.wantLimit)
			}
			if !tt.wantLimit && matches != 1 {
				t.Errorf("matches = %d, want 1", matches)
			}
		})
	}
}
