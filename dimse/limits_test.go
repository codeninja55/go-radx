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
		{name: "message limit as a typed int64 above 2 GiB", opts: []AEOption{WithMaxMessageBytes(int64(6) << 30)}},
		{name: "inflated limit lowered", opts: []AEOption{WithMaxInflatedBytes(1 << 20)}},
		{name: "inflated limit raised", opts: []AEOption{WithMaxInflatedBytes(int64(8) << 30)}},
		{name: "zero inflated limit", opts: []AEOption{WithMaxInflatedBytes(0)}, wantErr: true},
		{name: "negative inflated limit", opts: []AEOption{WithMaxInflatedBytes(-1)}, wantErr: true},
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
		t.Errorf("default message limit = %d, want %d", r.maxBytes, int64(defaultMaxMessageBytes))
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
		t.Errorf("zero receiveLimits message limit = %d, want the default %d", r.maxBytes, int64(defaultMaxMessageBytes))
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

// startLimitedStoreServerWith serves a store handler from an AE built with opts, on a Server built
// with srvOpts.
func startLimitedStoreServerWith(t *testing.T, h StoreHandler, srvOpts []ServerOption, opts ...AEOption) string {
	t.Helper()
	ae, err := NewAE(AETitle("RADX-SCP"), opts...)
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	srv := NewServer(ae, echoAndStorageContexts(), h, srvOpts...)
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

// storeOnceOn opens an association proposing contexts, sends one C-STORE of ds, and returns the store
// status and error. When the store returns no error it also sends a C-ECHO and reports whether it
// was answered, so a test can tell an answered refusal from an association that ended.
func storeOnceOn(t *testing.T, addr string, contexts []PresentationContext, ds *dicom.DataSet) (Status, error, bool) {
	t.Helper()
	scu, err := NewAE(AETitle("RADX-SCU"))
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	assoc, err := scu.Associate(ctx, addr, AETitle("RADX-SCP"), contexts)
	if err != nil {
		t.Fatalf("Associate: %v", err)
	}
	status, err := assoc.Store(ctx, ds)
	if err != nil {
		return status, err, false
	}
	// A store-only handler answers the C-ECHO with 0x0122; any C-ECHO-RSP proves the association is
	// still in step.
	_, echoErr := assoc.Echo(ctx)
	_ = assoc.Release(ctx)
	return status, nil, echoErr == nil
}

func TestServerHonoursReceiveLimits(t *testing.T) {
	tests := []struct {
		name      string
		opts      []AEOption
		comment   int
		wantStore bool
		// wantStatus is the failure status the C-STORE is answered with on a kept association; zero
		// means the association must end instead.
		wantStatus uint16
		// wantLimitKind is the *dicom.LimitExceededError kind the error handler must receive.
		wantLimitKind string
	}{
		{
			name: "element over lowered limit", opts: []AEOption{WithMaxElementLen(1024)}, comment: 2048,
			wantStatus: StatusStoreOutOfResources.Code, wantLimitKind: "element-length",
		},
		{name: "element under lowered limit", opts: []AEOption{WithMaxElementLen(1024)}, comment: 512, wantStore: true},
		{name: "message over lowered limit", opts: []AEOption{WithMaxMessageBytes(4096)}, comment: 6000},
		{name: "message under lowered limit", opts: []AEOption{WithMaxMessageBytes(4096)}, comment: 512, wantStore: true},
		{name: "defaults", comment: 6000, wantStore: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := &storeOnlyHandler{status: StatusStoreSuccess}
			reported, hook := collectServerErrors()
			addr := startLimitedStoreServerWith(t, h, []ServerOption{hook}, tt.opts...)

			status, err, echoOK := storeOnceOn(t, addr, echoAndStorageContexts(), storeDataSetWithComment(tt.comment))

			h.mu.Lock()
			stored := h.storedDS != nil
			h.mu.Unlock()
			if stored != tt.wantStore {
				t.Fatalf("handler called = %v, want %v (store status %s, err %v)", stored, tt.wantStore, status, err)
			}
			switch {
			case tt.wantStore:
				if err != nil || !status.IsSuccess() {
					t.Fatalf("store = %s, %v; want success", status, err)
				}
			case tt.wantStatus != 0:
				if err != nil || status.Code != tt.wantStatus {
					t.Fatalf("store over the limit = %s, %v; want status 0x%04X", status, err, tt.wantStatus)
				}
				if !echoOK {
					t.Fatal("C-ECHO after the refused C-STORE failed; the association should stay usable")
				}
				got := awaitReported(t, reported)
				if _, ok := errors.AsType[*DataSetDecodeError](got.err); !ok {
					t.Errorf("reported %T %v, want *DataSetDecodeError", got.err, got.err)
				}
				if lim, ok := errors.AsType[*dicom.LimitExceededError](got.err); !ok || lim.Kind != tt.wantLimitKind {
					t.Errorf("reported %v, want a *dicom.LimitExceededError of kind %q", got.err, tt.wantLimitKind)
				}
			default:
				// The rest of an over-size message is never read, so the association cannot stay in
				// step: it ends, and the fault is reported.
				if err == nil {
					t.Fatalf("store over the message limit returned status %s and no error; want the association to end", status)
				}
				got := awaitReported(t, reported)
				if _, ok := errors.AsType[*ProtocolError](got.err); !ok {
					t.Errorf("reported %T %v, want *ProtocolError", got.err, got.err)
				}
			}
		})
	}
}

// deflatedContexts proposes Verification and MR Image Storage with Deflated Explicit VR Little Endian
// only, so the accepted context carries the data set deflated.
func deflatedContexts() []PresentationContext {
	return []PresentationContext{
		{ID: 1, AbstractSyntax: verificationSOPClass, TransferSyntaxes: []dicom.TransferSyntax{dicom.ImplicitVRLittleEndian}},
		{ID: 3, AbstractSyntax: "1.2.840.10008.5.1.4.1.1.4", TransferSyntaxes: []dicom.TransferSyntax{dicom.DeflatedExplicitVRLittleEndian}},
	}
}

// storeDataSetWithPixels builds a minimal storable dataset carrying an OB Pixel Data value of n zero
// bytes. A run of zeros deflates to a tiny fraction of its size, which is what the inflated-limit
// tests need.
func storeDataSetWithPixels(n int) *dicom.DataSet {
	ds := sampleStoreDataSet()
	ds.Set(dicom.Element{Tag: dicom.TagPixelData, VR: dicom.VROB, Value: dicom.NewBytes(dicom.VROB, make([]byte, n))})
	return ds
}

// encodeDeflated encodes ds as a Deflated Explicit VR Little Endian element stream.
func encodeDeflated(t *testing.T, ds *dicom.DataSet) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := dicom.EncodeDataSet(&buf, ds, dicom.DeflatedExplicitVRLittleEndian); err != nil {
		t.Fatalf("EncodeDataSet: %v", err)
	}
	return buf.Bytes()
}

// newDeflatedReassembler builds a reassembler for the deflated syntax with the AE's resolved limits.
func newDeflatedReassembler(t *testing.T, opts ...AEOption) *messageReassembler {
	t.Helper()
	ae, err := NewAE(AETitle("LIMITS"), opts...)
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	return newMessageReassembler(dicom.DeflatedExplicitVRLittleEndian).withLimits(ae.config().limits)
}

func TestReceiveLimitsInflatedLimit(t *testing.T) {
	// 1 MiB of one repeated byte deflates to about a kilobyte: a small message that inflates far
	// past a 64 KiB inflated limit.
	bomb := encodeDeflated(t, storeDataSetWithPixels(1<<20))
	if len(bomb) > 16<<10 {
		t.Fatalf("deflated test data is %d bytes; want a small message", len(bomb))
	}
	err := reassemble(t, newDeflatedReassembler(t, WithMaxInflatedBytes(64<<10)), bomb)
	lim, ok := errors.AsType[*dicom.LimitExceededError](err)
	if !ok || lim.Kind != "inflated-bytes" || lim.Limit != 64<<10 {
		t.Fatalf("1 MiB inflated under a 64 KiB inflated limit: error = %v, want an inflated-bytes *dicom.LimitExceededError at 64 KiB", err)
	}

	if err := reassemble(t, newDeflatedReassembler(t, WithMaxInflatedBytes(64<<10)), encodeDeflated(t, storeDataSetWithComment(512))); err != nil {
		t.Fatalf("small deflated data set under a 64 KiB inflated limit: error = %v, want nil", err)
	}
}

// TestReceiveLimitsInflatedLimitManySmallElements covers a deflated data set that inflates past the
// limit through many small elements rather than one large value, so the limit trips while an element
// header is being read. The typed limit error must still reach the caller.
func TestReceiveLimitsInflatedLimitManySmallElements(t *testing.T) {
	ds := sampleStoreDataSet()
	for i := range 0x2000 {
		ds.Set(dicom.Element{
			Tag:   dicom.NewTag(0x0011, uint16(0x1000+i)),
			VR:    dicom.VRLO,
			Value: dicom.NewStrings(dicom.VRLO, "SYNTHETIC VALUE"),
		})
	}
	bomb := encodeDeflated(t, ds)
	err := reassemble(t, newDeflatedReassembler(t, WithMaxInflatedBytes(16<<10)), bomb)
	lim, ok := errors.AsType[*dicom.LimitExceededError](err)
	if !ok || lim.Kind != "inflated-bytes" {
		t.Fatalf("%d-byte deflated data set of small elements under a 16 KiB inflated limit: error = %v, want an inflated-bytes *dicom.LimitExceededError", len(bomb), err)
	}
	if got := storeRefusalStatus(&DataSetDecodeError{Err: err}); got != StatusStoreOutOfResources {
		t.Fatalf("storeRefusalStatus = %s, want 0xA700", got)
	}
}

// TestReceiveLimitsMessageLimitBoundsInflated covers a caller who sets only WithMaxMessageBytes: the
// inflated size of a deflated data set is held to the same bound, so a data set the message limit
// would refuse uncompressed is not accepted because the peer deflated it.
func TestReceiveLimitsMessageLimitBoundsInflated(t *testing.T) {
	bomb := encodeDeflated(t, storeDataSetWithPixels(1<<20))
	if len(bomb) > 4096-256 {
		t.Fatalf("deflated test data is %d bytes; want it under the 4 KiB message limit", len(bomb))
	}
	err := reassemble(t, newDeflatedReassembler(t, WithMaxMessageBytes(4096)), bomb)
	lim, ok := errors.AsType[*dicom.LimitExceededError](err)
	if !ok || lim.Kind != "inflated-bytes" || lim.Limit != 4096 {
		t.Fatalf("1 MiB inflated under a 4 KiB message limit: error = %v, want an inflated-bytes *dicom.LimitExceededError at 4096", err)
	}

	// An explicit inflated limit wins over the derived one.
	if err := reassemble(t, newDeflatedReassembler(t, WithMaxMessageBytes(4096), WithMaxInflatedBytes(2<<20)), bomb); err != nil {
		t.Fatalf("1 MiB inflated under an explicit 2 MiB inflated limit: error = %v, want nil", err)
	}
}

// TestReceiveLimitsInflatedDefaultUnchanged covers the defaults: with no limit option, or with a
// message limit at or above the dicom package's 4 GiB inflated default, no read option is passed, so
// the dicom default stays the single source.
func TestReceiveLimitsInflatedDefaultUnchanged(t *testing.T) {
	for _, opts := range [][]AEOption{nil, {WithMaxMessageBytes(int64(8) << 30)}} {
		ae, err := NewAE(AETitle("LIMITS"), opts...)
		if err != nil {
			t.Fatalf("NewAE: %v", err)
		}
		if n := len(ae.config().limits.readOpts); n != 0 {
			t.Errorf("options %d: %d dicom read options, want none", len(opts), n)
		}
	}
}

func TestServerRefusesInflatedOverLimit(t *testing.T) {
	h := &storeOnlyHandler{status: StatusStoreSuccess}
	reported, hook := collectServerErrors()
	addr := startLimitedStoreServerWith(t, h, []ServerOption{hook}, WithMaxInflatedBytes(64<<10))

	status, err, echoOK := storeOnceOn(t, addr, deflatedContexts(), storeDataSetWithPixels(1<<20))
	if err != nil || status.Code != StatusStoreOutOfResources.Code {
		t.Fatalf("deflated store over the inflated limit = %s, %v; want status 0xA700", status, err)
	}
	if !echoOK {
		t.Fatal("C-ECHO after the refused C-STORE failed; the association should stay usable")
	}
	got := awaitReported(t, reported)
	if lim, ok := errors.AsType[*dicom.LimitExceededError](got.err); !ok || lim.Kind != "inflated-bytes" {
		t.Fatalf("reported %v, want an inflated-bytes *dicom.LimitExceededError", got.err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.storedDS != nil {
		t.Error("handler was called for a refused data set")
	}
}

func TestStoreRefusalStatus(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want Status
	}{
		{"element length over the limit", &dicom.LimitExceededError{Kind: "element-length", Limit: 1024, Actual: 2048}, StatusStoreOutOfResources},
		{"inflated bytes over the limit", &dicom.LimitExceededError{Kind: "inflated-bytes", Limit: 1024, Actual: 1025}, StatusStoreOutOfResources},
		// The decoder reports an undefined length where none is allowed as an element-length limit
		// error; that is malformed input, not a size refusal.
		{"undefined-length marker", &dicom.LimitExceededError{Kind: "element-length", Limit: 1024, Actual: 0xFFFFFFFF}, StatusStoreDecodeFailure},
		{"sequence depth", &dicom.LimitExceededError{Kind: "sequence-depth", Limit: 64, Actual: 65}, StatusStoreDecodeFailure},
		{"truncation", io.ErrUnexpectedEOF, StatusStoreDecodeFailure},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := storeRefusalStatus(&DataSetDecodeError{Err: tt.err}); got != tt.want {
				t.Errorf("storeRefusalStatus = %s, want %s", got, tt.want)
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
