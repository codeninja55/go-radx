package dimse

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codeninja55/go-radx/dicom"
	"github.com/codeninja55/go-radx/dimse/pdu"
)

func TestStoreCompressedWithoutDeclaration(t *testing.T) {
	file := readStoreFixture(t, "liver_j2k.dcm")
	assoc, count := associateToStoreServer(t, StorageContexts(), StorageContexts(), &storeOnlyHandler{
		status: StatusStoreSuccess,
	})

	_, err := assoc.Store(t.Context(), file.DataSet)
	assertStoreValidationError(t, err, "encapsulated pixel data requires an encapsulated declared transfer syntax")
	sopClass, _ := file.DataSet.GetString(tagSOPClassUID)
	assertOnlyFollowUpStoreReachedServer(t, assoc, count, nativeStoreDataSet(dicom.SOPClassUID(sopClass)))
}

func readStoreFixture(t *testing.T, name string) *dicom.File {
	t.Helper()
	file, err := dicom.ReadFile(filepath.Join("..", "testdata", "dicom", name))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return file
}

func releaseStoreAssociation(t *testing.T, assoc *Association) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := assoc.Release(ctx); err != nil {
		t.Errorf("release association: %v", err)
	}
}

func associateToStoreServer(
	t *testing.T, supported, proposed []PresentationContext, handler StoreHandler, scuOptions ...AEOption,
) (*Association, *atomic.Int32) {
	t.Helper()
	scp, err := NewAE("STORE-SCP")
	if err != nil {
		t.Fatal(err)
	}
	scu, err := NewAE("STORE-SCU", scuOptions...)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	count := new(atomic.Int32)
	server := NewServer(scp, supported, handler)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.acceptLoop(ctx, storeWireListener{Listener: listener, count: count}) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		shutdown, cancelShutdown := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancelShutdown()
		if err := server.Shutdown(shutdown); err != nil {
			t.Error(err)
		}
	})

	assoc, err := scu.Associate(ctx, listener.Addr().String(), "STORE-SCP", proposed)
	if err != nil {
		t.Fatalf("associate: %v", err)
	}
	t.Cleanup(func() { releaseStoreAssociation(t, assoc) })
	return assoc, count
}

type storeWireListener struct {
	net.Listener
	count *atomic.Int32
}

func (l storeWireListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &storeWireConn{Conn: conn, count: l.count}, nil
}

// Count command and data PDUs at the server even if neither reaches the Store handler.
type storeWireConn struct {
	net.Conn
	count     *atomic.Int32
	header    [6]byte
	headerLen int
	bodyLeft  uint32
}

func (c *storeWireConn) Read(buf []byte) (int, error) {
	n, err := c.Conn.Read(buf)
	for received := buf[:n]; len(received) != 0; {
		if c.bodyLeft != 0 {
			size := min(uint64(len(received)), uint64(c.bodyLeft))
			c.bodyLeft -= uint32(size)
			received = received[size:]
			continue
		}
		size := copy(c.header[c.headerLen:], received)
		c.headerLen += size
		received = received[size:]
		if c.headerLen == len(c.header) {
			if pdu.PDUType(c.header[0]) == pdu.PDUTypeData {
				c.count.Add(1)
			}
			c.bodyLeft = binary.BigEndian.Uint32(c.header[2:])
			c.headerLen = 0
		}
	}
	return n, err
}

func TestStoreSkipsEncapsulatedContextForNativePixels(t *testing.T) {
	const sopClass dicom.SOPClassUID = "1.2.840.10008.5.1.4.1.1.4"
	ds := nativeStoreDataSet(sopClass)
	contexts := []PresentationContext{
		NewPresentationContext(1, sopClass, dicom.JPEG2000Lossless),
		NewPresentationContext(3, sopClass, dicom.ImplicitVRLittleEndian),
	}
	handler := &serverTestHandler{storeStatus: StatusStoreSuccess}
	supported := []PresentationContext{
		NewPresentationContext(1, sopClass, dicom.JPEG2000Lossless, dicom.ImplicitVRLittleEndian),
	}
	assoc, _ := associateToStoreServer(t, supported, contexts, handler)
	status, err := assoc.Store(t.Context(), ds)
	if err != nil || !status.IsSuccess() {
		t.Fatalf("Store status = %v, error type = %T", status, err)
	}
	handler.mu.Lock()
	defer handler.mu.Unlock()
	if op := handler.storeOp; op == nil || op.PresentationID != 3 || op.TransferSyntax != dicom.ImplicitVRLittleEndian {
		t.Error("server did not receive the store on the uncompressed presentation context")
	}
}

func TestStoreExplicitDeclarationUsesImplicitContext(t *testing.T) {
	ds := sampleStoreDataSet()
	sopClass, _ := ds.GetString(tagSOPClassUID)
	const syntax = dicom.ImplicitVRLittleEndian
	supported := []PresentationContext{NewPresentationContext(1, dicom.SOPClassUID(sopClass), syntax)}
	proposed := []PresentationContext{
		NewPresentationContext(1, dicom.SOPClassUID(sopClass), dicom.ExplicitVRLittleEndian),
		NewPresentationContext(3, dicom.SOPClassUID(sopClass), syntax),
	}
	handler := &serverTestHandler{storeStatus: StatusStoreSuccess}
	assoc, _ := associateToStoreServer(t, supported, proposed, handler)
	status, err := assoc.Store(t.Context(), ds, WithStoreTransferSyntax(dicom.ExplicitVRLittleEndian))
	if err != nil || !status.IsSuccess() {
		t.Fatalf("Store status = %v, error type = %T", status, err)
	}

	handler.mu.Lock()
	defer handler.mu.Unlock()
	if op := handler.storeOp; op == nil || op.PresentationID != 3 || op.TransferSyntax != syntax {
		t.Fatal("server did not receive the Store on the Implicit VR Little Endian context")
	}
	if handler.storedDS == nil {
		t.Fatal("server received no data set")
	}
	for _, tag := range []dicom.Tag{tagSOPClassUID, tagSOPInstanceUID, dicom.TagPatientName} {
		want, _ := ds.GetString(tag)
		if got, ok := handler.storedDS.GetString(tag); !ok || got != want {
			t.Errorf("server did not decode the sent value for %v", tag)
		}
	}
}

func TestStoreOnlyEncapsulatedContextAccepted(t *testing.T) {
	const sopClass dicom.SOPClassUID = "1.2.840.10008.5.1.4.1.1.4"
	contexts := []PresentationContext{NewPresentationContext(1, sopClass, dicom.JPEG2000Lossless)}
	tests := []struct {
		name    string
		dataSet *dicom.DataSet
		options []StoreOption
		wantSOP dicom.SOPClassUID
		wantTS  dicom.TransferSyntax
	}{
		{name: "native pixels without declaration", dataSet: nativeStoreDataSet(sopClass), wantSOP: sopClass},
		{
			name:    "no exact or fallback without pixels",
			dataSet: sampleStoreDataSet(),
			options: []StoreOption{WithStoreTransferSyntax(dicom.JPEGLSLossless)},
			wantSOP: sopClass,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assoc, count := associateToStoreServer(t, contexts, contexts, &storeOnlyHandler{status: StatusStoreSuccess})
			_, err := assoc.Store(t.Context(), tt.dataSet, tt.options...)
			assocErr, ok := errors.AsType[*AssociationError](err)
			if !ok || assocErr.Kind != AssociationNoAcceptedContext {
				t.Errorf("Store error type = %T, want *AssociationError of kind AssociationNoAcceptedContext", err)
			} else if assocErr.SOPClassUID != tt.wantSOP || assocErr.TransferSyntax != tt.wantTS {
				t.Errorf("Store error context = (%q, %q), want (%q, %q)",
					assocErr.SOPClassUID, assocErr.TransferSyntax, tt.wantSOP, tt.wantTS)
			}
			releaseStoreAssociation(t, assoc)
			if got := count.Load(); got != 0 {
				t.Errorf("server received %d P-DATA-TF PDUs, want 0", got)
			}
		})
	}
}

func TestStoreErrorOmitsInvalidSOPClassUID(t *testing.T) {
	const invalidUID = "Synthetic^Sentinel"
	ds := sampleStoreDataSet()
	sopClass, _ := ds.GetString(tagSOPClassUID)
	ds.SetString(tagSOPClassUID, invalidUID)
	contexts := []PresentationContext{
		NewPresentationContext(1, dicom.SOPClassUID(sopClass), dicom.ExplicitVRLittleEndian),
	}
	assoc, _ := associateToStoreServer(t, contexts, contexts, &storeOnlyHandler{status: StatusStoreSuccess})

	_, err := assoc.Store(t.Context(), ds)
	assocErr, ok := errors.AsType[*AssociationError](err)
	if !ok || assocErr.Kind != AssociationNoAcceptedContext {
		t.Fatalf("Store error type = %T, want *AssociationError of kind AssociationNoAcceptedContext", err)
	}
	if assocErr.SOPClassUID != "" || strings.Contains(err.Error(), invalidUID) {
		t.Error("Store error exposed a non-UID value from the SOP Class UID element")
	}
}

func TestStoreRejectsInvalidTransferSyntax(t *testing.T) {
	const sopClass dicom.SOPClassUID = "1.2.840.10008.5.1.4.1.1.4"
	native := nativeStoreDataSet(sopClass)
	encapsulated := readStoreFixture(t, "liver_j2k.dcm").DataSet
	encapsulated.SetString(tagSOPClassUID, string(sopClass))
	contexts := []PresentationContext{NewPresentationContext(1, sopClass, dicom.ExplicitVRLittleEndian)}
	const mismatch = "encapsulated pixel data requires an encapsulated declared transfer syntax"
	tests := []struct {
		name     string
		dataSet  *dicom.DataSet
		declared dicom.TransferSyntax
		wantText string
	}{
		{"unrecognised syntax", native, "1.2.3.4.5.6.7", "unrecognised"},
		{"encapsulated syntax with native pixels", native, dicom.JPEG2000Lossless, "native pixel data"},
		{"explicit syntax with encapsulated pixels", encapsulated, dicom.ExplicitVRLittleEndian, mismatch},
		{"deflated syntax with encapsulated pixels", encapsulated, dicom.DeflatedExplicitVRLittleEndian, mismatch},
		{"big endian syntax with encapsulated pixels", encapsulated, dicom.ExplicitVRBigEndian, mismatch},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assoc, count := associateToStoreServer(t, contexts, contexts, &storeOnlyHandler{status: StatusStoreSuccess})
			_, err := assoc.Store(t.Context(), tt.dataSet, WithStoreTransferSyntax(tt.declared))
			assertStoreValidationError(t, err, tt.wantText)
			assertOnlyFollowUpStoreReachedServer(t, assoc, count, native)
		})
	}
}

func assertStoreValidationError(t *testing.T, err error, wantText string) {
	t.Helper()
	if validationErr, ok := errors.AsType[*ValidationError](err); !ok {
		t.Errorf("Store error = %T, want *ValidationError", err)
	} else if !strings.Contains(validationErr.Error(), wantText) {
		t.Errorf("validation error does not contain %q", wantText)
	}
}

func nativeStoreDataSet(sopClass dicom.SOPClassUID) *dicom.DataSet {
	ds := sampleStoreDataSet()
	ds.SetString(tagSOPClassUID, string(sopClass))
	ds.Set(dicom.Element{Tag: dicom.TagPixelData, VR: dicom.VROB, Value: dicom.NewBytes(dicom.VROB, []byte{1, 2})})
	return ds
}

func assertOnlyFollowUpStoreReachedServer(t *testing.T, assoc *Association, count *atomic.Int32, ds *dicom.DataSet) {
	t.Helper()
	if got := count.Load(); got != 0 {
		t.Errorf("server received %d P-DATA-TF PDUs before the follow-up, want 0", got)
	}
	status, err := assoc.Store(t.Context(), ds)
	if err != nil || !status.IsSuccess() {
		t.Fatalf("follow-up Store status = %v, error type = %T", status, err)
	}
	releaseStoreAssociation(t, assoc)
	// The small follow-up Store sends one command PDU and one data set PDU. Its response and
	// release synchronize with the server's reads, including any unexpected earlier PDUs.
	if got := count.Load(); got != 2 {
		t.Errorf("server received %d P-DATA-TF PDUs, want 2 from the follow-up Store", got)
	}
}

func TestStorePreservesCompressedPixelData(t *testing.T) {
	for _, tt := range []struct {
		file   string
		syntax dicom.TransferSyntax
	}{
		{"liver_j2k.dcm", dicom.JPEG2000Lossless},
		{"MR_small_jpeg_ls_lossless.dcm", dicom.JPEGLSLossless},
	} {
		t.Run(tt.file, func(t *testing.T) {
			file := readStoreFixture(t, tt.file)
			if file.Meta.TransferSyntaxUID != tt.syntax {
				t.Fatal("fixture has the wrong transfer syntax")
			}
			sop, _ := file.DataSet.GetString(tagSOPClassUID)
			sopClass := dicom.SOPClassUID(sop)
			supported := []PresentationContext{NewPresentationContext(1, sopClass, dicom.ExplicitVRLittleEndian, tt.syntax)}
			proposed := []PresentationContext{
				NewPresentationContext(1, sopClass, dicom.ExplicitVRLittleEndian),
				NewPresentationContext(3, sopClass, tt.syntax),
			}
			handler := &serverTestHandler{storeStatus: StatusStoreSuccess}
			assoc, _ := associateToStoreServer(t, supported, proposed, handler)
			status, err := assoc.Store(t.Context(), file.DataSet, WithStoreTransferSyntax(file.Meta.TransferSyntaxUID))
			if err != nil || !status.IsSuccess() {
				t.Fatalf("compressed Store status = %v, error type = %T", status, err)
			}

			handler.mu.Lock()
			defer handler.mu.Unlock()
			if op := handler.storeOp; op == nil || op.PresentationID != 3 || op.TransferSyntax != tt.syntax {
				t.Fatal("server did not receive the store on the exact presentation context")
			}
			got := encodeStorePixelElement(t, handler.storedDS, tt.syntax)
			want := encodeStorePixelElement(t, file.DataSet, tt.syntax)
			raw, err := os.ReadFile(filepath.Join("..", "testdata", "dicom", tt.file))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(raw, want) {
				t.Fatal("the fixture did not retain its original encapsulated pixel element")
			}
			if !bytes.Equal(got, want) {
				t.Error("received encapsulated pixel element differs from the file")
			}
		})
	}
}

func encodeStorePixelElement(t *testing.T, ds *dicom.DataSet, syntax dicom.TransferSyntax) []byte {
	t.Helper()
	pixel, ok := ds.Get(dicom.TagPixelData)
	if !ok || !dicom.IsEncapsulatedValue(pixel.Value) {
		t.Fatal("data set has no encapsulated pixel data")
	}
	pixelOnly := dicom.NewDataSet()
	pixelOnly.Set(pixel)
	var encoded bytes.Buffer
	if err := dicom.EncodeDataSet(&encoded, pixelOnly, syntax); err != nil {
		t.Fatalf("encode pixel element: error type = %T", err)
	}
	return encoded.Bytes()
}

func TestStoreRefusesMissingCompressedContext(t *testing.T) {
	// The fixture is lossy, so no build decompresses it for an uncompressed context.
	file := readStoreFixture(t, "JPGExtended.dcm")
	sop, _ := file.DataSet.GetString(tagSOPClassUID)
	sopClass := dicom.SOPClassUID(sop)
	declared := file.Meta.TransferSyntaxUID
	proposed := []PresentationContext{
		NewPresentationContext(1, sopClass, dicom.ExplicitVRLittleEndian),
		NewPresentationContext(3, sopClass, declared),
		NewPresentationContext(5, sopClass, dicom.JPEGLSLossless),
	}
	for _, tt := range []struct {
		name      string
		supported []dicom.TransferSyntax
	}{
		{"uncompressed only", []dicom.TransferSyntax{dicom.ExplicitVRLittleEndian}},
		{
			"also accepts a different compressed syntax",
			[]dicom.TransferSyntax{dicom.ExplicitVRLittleEndian, dicom.JPEGLSLossless},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			supported := []PresentationContext{NewPresentationContext(1, sopClass, tt.supported...)}
			assoc, count := associateToStoreServer(t, supported, proposed, &storeOnlyHandler{status: StatusStoreSuccess})
			_, err := assoc.Store(t.Context(), file.DataSet, WithStoreTransferSyntax(declared))
			if assocErr, ok := errors.AsType[*AssociationError](err); !ok {
				t.Errorf("Store error = %T, want *AssociationError", err)
			} else {
				if assocErr.Kind != AssociationNoAcceptedContext ||
					assocErr.SOPClassUID != sopClass || assocErr.TransferSyntax != declared {
					t.Error("Store error did not identify the missing exact presentation context")
				}
				want := "dimse: association no accepted presentation context: SOP Class " + sop +
					", transfer syntax " + string(declared)
				if assocErr.Error() != want {
					t.Error("Store error text must contain only the kind, SOP Class UID and required transfer syntax")
				}
			}
			assertOnlyFollowUpStoreReachedServer(t, assoc, count, nativeStoreDataSet(sopClass))
		})
	}
}

func TestStoreDeclaredCompressedWithoutPixelData(t *testing.T) {
	ds := sampleStoreDataSet()
	sop, _ := ds.GetString(tagSOPClassUID)
	sopClass := dicom.SOPClassUID(sop)
	const declared = dicom.JPEG2000Lossless
	proposed := []PresentationContext{
		NewPresentationContext(1, sopClass, dicom.ExplicitVRLittleEndian),
		NewPresentationContext(3, sopClass, declared),
	}
	for _, tt := range []struct {
		name      string
		supported []dicom.TransferSyntax
		wantID    uint8
		wantTS    dicom.TransferSyntax
	}{
		{"exact syntax also accepted", []dicom.TransferSyntax{dicom.ExplicitVRLittleEndian, declared}, 1, dicom.ExplicitVRLittleEndian},
		{"only uncompressed accepted", []dicom.TransferSyntax{dicom.ExplicitVRLittleEndian}, 1, dicom.ExplicitVRLittleEndian},
	} {
		t.Run(tt.name, func(t *testing.T) {
			supported := []PresentationContext{NewPresentationContext(1, sopClass, tt.supported...)}
			handler := &serverTestHandler{storeStatus: StatusStoreSuccess}
			assoc, _ := associateToStoreServer(t, supported, proposed, handler)
			status, err := assoc.Store(t.Context(), ds, WithStoreTransferSyntax(declared))
			if err != nil || !status.IsSuccess() {
				t.Fatalf("Store without pixel data status = %v, error type = %T", status, err)
			}
			handler.mu.Lock()
			defer handler.mu.Unlock()
			if op := handler.storeOp; op == nil || op.PresentationID != tt.wantID || op.TransferSyntax != tt.wantTS {
				t.Error("server did not receive the store on the expected presentation context")
			}
		})
	}
	t.Run("dedicated contexts for a SOP Class outside the base", func(t *testing.T) {
		contexts, err := AddDedicatedContexts(nil, StorageSyntax{SOPClass: sopClass, TransferSyntax: declared})
		if err != nil {
			t.Fatal(err)
		}
		supported := []PresentationContext{
			NewPresentationContext(1, sopClass, dicom.ImplicitVRLittleEndian, declared),
		}
		handler := &serverTestHandler{storeStatus: StatusStoreSuccess}
		assoc, _ := associateToStoreServer(t, supported, contexts, handler)
		status, err := assoc.Store(t.Context(), ds, WithStoreTransferSyntax(declared))
		if err != nil || !status.IsSuccess() {
			t.Fatalf("Store without pixel data status = %v, error type = %T", status, err)
		}
		handler.mu.Lock()
		defer handler.mu.Unlock()
		if op := handler.storeOp; op == nil || op.TransferSyntax != dicom.ImplicitVRLittleEndian {
			t.Error("server did not receive the store in Implicit VR Little Endian")
		}
	})
	t.Run("only exact syntax accepted", func(t *testing.T) {
		supported := []PresentationContext{NewPresentationContext(1, sopClass, declared)}
		assoc, count := associateToStoreServer(t, supported, proposed, &storeOnlyHandler{status: StatusStoreSuccess})
		_, err := assoc.Store(t.Context(), ds, WithStoreTransferSyntax(declared))
		assocErr, ok := errors.AsType[*AssociationError](err)
		if !ok || assocErr.Kind != AssociationNoAcceptedContext || assocErr.TransferSyntax != "" {
			t.Errorf("Store error = %v, want AssociationNoAcceptedContext with no transfer syntax", err)
		}
		releaseStoreAssociation(t, assoc)
		if got := count.Load(); got != 0 {
			t.Errorf("server received %d P-DATA-TF PDUs, want 0", got)
		}
	})
}
