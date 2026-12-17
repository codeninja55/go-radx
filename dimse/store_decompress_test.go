package dimse

import (
	"bytes"
	"errors"
	"testing"

	"github.com/codeninja55/go-radx/dicom"
)

func nativeStorePixels(t *testing.T, ds *dicom.DataSet, source dicom.TransferSyntax) []byte {
	t.Helper()
	pixels, err := dicom.NewPixelData(ds, source)
	if err != nil {
		t.Fatalf("pixel data: error type = %T", err)
	}
	native, err := dicom.Transcode(pixels, dicom.ExplicitVRLittleEndian)
	if err != nil {
		t.Fatalf("decode pixel data: error type = %T", err)
	}
	file := &dicom.File{Meta: &dicom.FileMeta{TransferSyntaxUID: source}, DataSet: dicom.NewDataSet()}
	if err := file.SetPixelData(native); err != nil {
		t.Fatalf("set pixel data: error type = %T", err)
	}
	element, _ := file.DataSet.Get(dicom.TagPixelData)
	value, ok := element.Value.(*dicom.Bytes)
	if !ok {
		t.Fatal("decoded pixel data is not native")
	}
	return value.Bytes()
}

// rleStoreFixture compresses a native fixture with the RLE Lossless codec, which every build has.
func rleStoreFixture(t *testing.T, name string) *dicom.File {
	t.Helper()
	file := readStoreFixture(t, name)
	if file.Meta.TransferSyntaxUID.IsEncapsulated() {
		t.Fatal("fixture is not native")
	}
	pixels, err := dicom.NewPixelData(file.DataSet, file.Meta.TransferSyntaxUID)
	if err != nil {
		t.Fatalf("pixel data: error type = %T", err)
	}
	compressed, err := dicom.Transcode(pixels, dicom.RLELossless)
	if err != nil {
		t.Fatalf("compress pixel data: error type = %T", err)
	}
	if err := file.SetPixelData(compressed); err != nil {
		t.Fatalf("set pixel data: error type = %T", err)
	}
	file.Meta.TransferSyntaxUID = dicom.RLELossless
	return file
}

func TestStoreDecompressesLosslessPixelData(t *testing.T) {
	for _, accepted := range []dicom.TransferSyntax{
		dicom.ImplicitVRLittleEndian, dicom.ExplicitVRLittleEndian, dicom.ExplicitVRBigEndian,
	} {
		t.Run(accepted.Name(), func(t *testing.T) {
			original := readStoreFixture(t, "MR2_UNCI.dcm")
			file := rleStoreFixture(t, "MR2_UNCI.dcm")
			declared := file.Meta.TransferSyntaxUID
			sop, _ := file.DataSet.GetString(tagSOPClassUID)
			sopClass := dicom.SOPClassUID(sop)
			want := nativeStorePixels(t, original.DataSet, original.Meta.TransferSyntaxUID)
			before := encodeStorePixelElement(t, file.DataSet, declared)

			supported := []PresentationContext{NewPresentationContext(1, sopClass, accepted)}
			proposed := []PresentationContext{
				NewPresentationContext(1, sopClass, accepted),
				NewPresentationContext(3, sopClass, declared),
			}
			handler := &serverTestHandler{storeStatus: StatusStoreSuccess}
			assoc, _ := associateToStoreServer(t, supported, proposed, handler)

			var sent dicom.TransferSyntax
			status, err := assoc.Store(t.Context(), file.DataSet,
				WithStoreTransferSyntax(declared), WithStoreSentTransferSyntax(&sent))
			if err != nil || !status.IsSuccess() {
				t.Fatalf("Store status = %v, error type = %T", status, err)
			}
			if sent != accepted {
				t.Errorf("sent transfer syntax = %q, want %q", sent, accepted)
			}
			if !bytes.Equal(encodeStorePixelElement(t, file.DataSet, declared), before) {
				t.Error("Store changed the caller's data set")
			}

			handler.mu.Lock()
			defer handler.mu.Unlock()
			if op := handler.storeOp; op == nil || op.PresentationID != 1 || op.TransferSyntax != accepted {
				t.Fatal("server did not receive the store on the uncompressed presentation context")
			}
			// The receiver decodes the wire bytes into its own byte order, so both sides compare as
			// Explicit VR Little Endian.
			got := nativeStorePixels(t, handler.storedDS, dicom.ExplicitVRLittleEndian)
			if !bytes.Equal(got, want) {
				t.Error("received pixel data differs from the pixel data before compression")
			}
		})
	}
}

func TestStoreRefusesInconsistentDecompressedPixelData(t *testing.T) {
	// The fixture holds a 1-bit image as one RLE byte for each pixel, so its decoded frames are
	// eight times longer than its Image Pixel attributes describe.
	file := readStoreFixture(t, "liver_rle.dcm")
	declared := file.Meta.TransferSyntaxUID
	sop, _ := file.DataSet.GetString(tagSOPClassUID)
	sopClass := dicom.SOPClassUID(sop)
	supported := []PresentationContext{NewPresentationContext(1, sopClass, dicom.ExplicitVRLittleEndian)}
	proposed := []PresentationContext{
		NewPresentationContext(1, sopClass, dicom.ExplicitVRLittleEndian),
		NewPresentationContext(3, sopClass, declared),
	}
	assoc, count := associateToStoreServer(t, supported, proposed, &storeOnlyHandler{status: StatusStoreSuccess})
	_, err := assoc.Store(t.Context(), file.DataSet, WithStoreTransferSyntax(declared))
	assocErr, ok := errors.AsType[*AssociationError](err)
	if !ok || assocErr.Kind != AssociationNoAcceptedContext || assocErr.TransferSyntax != declared {
		t.Fatalf("Store error = %T, want a missing exact presentation context", err)
	}
	if _, ok := errors.AsType[*ValidationError](assocErr.Err); !ok {
		t.Errorf("Store error cause = %T, want *ValidationError", assocErr.Err)
	}
	assertOnlyFollowUpStoreReachedServer(t, assoc, count, nativeStoreDataSet(sopClass))
}

func TestStoreReportsSentTransferSyntaxOnExactContext(t *testing.T) {
	file := rleStoreFixture(t, "MR2_UNCI.dcm")
	declared := file.Meta.TransferSyntaxUID
	sop, _ := file.DataSet.GetString(tagSOPClassUID)
	sopClass := dicom.SOPClassUID(sop)
	contexts := []PresentationContext{
		NewPresentationContext(1, sopClass, dicom.ExplicitVRLittleEndian),
		NewPresentationContext(3, sopClass, declared),
	}
	supported := []PresentationContext{NewPresentationContext(1, sopClass, dicom.ExplicitVRLittleEndian, declared)}
	assoc, _ := associateToStoreServer(t, supported, contexts, &storeOnlyHandler{status: StatusStoreSuccess})
	var sent dicom.TransferSyntax
	status, err := assoc.Store(t.Context(), file.DataSet,
		WithStoreTransferSyntax(declared), WithStoreSentTransferSyntax(&sent))
	if err != nil || !status.IsSuccess() {
		t.Fatalf("Store status = %v, error type = %T", status, err)
	}
	if sent != declared {
		t.Errorf("sent transfer syntax = %q, want the declared syntax", sent)
	}
}

func TestStoreDoesNotDecompressLossyPixelData(t *testing.T) {
	file := readStoreFixture(t, "JPGExtended.dcm")
	declared := file.Meta.TransferSyntaxUID
	if !declared.IsLossy() {
		t.Fatal("fixture is not lossy")
	}
	sop, _ := file.DataSet.GetString(tagSOPClassUID)
	sopClass := dicom.SOPClassUID(sop)
	supported := []PresentationContext{NewPresentationContext(1, sopClass, dicom.ExplicitVRLittleEndian)}
	proposed := []PresentationContext{
		NewPresentationContext(1, sopClass, dicom.ExplicitVRLittleEndian),
		NewPresentationContext(3, sopClass, declared),
	}
	assoc, count := associateToStoreServer(t, supported, proposed, &storeOnlyHandler{status: StatusStoreSuccess})
	_, err := assoc.Store(t.Context(), file.DataSet, WithStoreTransferSyntax(declared))
	assocErr, ok := errors.AsType[*AssociationError](err)
	if !ok || assocErr.Kind != AssociationNoAcceptedContext || assocErr.TransferSyntax != declared {
		t.Fatalf("Store error = %T, want a missing exact presentation context", err)
	}
	assertOnlyFollowUpStoreReachedServer(t, assoc, count, nativeStoreDataSet(sopClass))
}

func TestNativePixelDataLength(t *testing.T) {
	for _, tt := range []struct {
		name     string
		geometry dicom.PixelGeometry
		want     int64
		fits     bool
	}{
		{"one frame", dicom.PixelGeometry{Rows: 4, Columns: 4, SamplesPerPixel: 1, BitsAllocated: 16}, 32, true},
		{"frame count absent", dicom.PixelGeometry{Rows: 2, Columns: 2, SamplesPerPixel: 3, BitsAllocated: 8}, 12, true},
		{
			"longest defined length",
			dicom.PixelGeometry{Rows: 1, Columns: 2, SamplesPerPixel: 1, BitsAllocated: 8, NumberOfFrames: 0x7FFFFFFF},
			0xFFFFFFFE, true,
		},
		{
			"one byte too long",
			dicom.PixelGeometry{Rows: 1, Columns: 0xFFFF, SamplesPerPixel: 1, BitsAllocated: 8, NumberOfFrames: 0x10002},
			0, false,
		},
		{
			"product overflows 64 bits",
			dicom.PixelGeometry{
				Rows: 0xFFFF, Columns: 0xFFFF, SamplesPerPixel: 0xFFFF, BitsAllocated: 0xFFF8, NumberOfFrames: 0x7FFFFFFF,
			},
			0, false,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, fits := nativePixelDataLength(tt.geometry)
			if got != tt.want || fits != tt.fits {
				t.Errorf("length = %d, fits = %t, want %d, %t", got, fits, tt.want, tt.fits)
			}
		})
	}
}
