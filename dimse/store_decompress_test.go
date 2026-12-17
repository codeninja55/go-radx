package dimse

import (
	"bytes"
	"context"
	"encoding/binary"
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
	for _, accepted := range []dicom.TransferSyntax{dicom.ImplicitVRLittleEndian, dicom.ExplicitVRLittleEndian} {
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

// The fixtures need the decoders of the optional build tags. A build without a decoder skips its row.
func TestStoreDecompressesWithEachLosslessDecoder(t *testing.T) {
	for _, tt := range []struct {
		fixture string
		syntax  dicom.TransferSyntax
	}{
		{"JPGLosslessP14SV1_1s_1f_8b.dcm", dicom.JPEGLosslessSV1},
		{"MR_small_jpeg_ls_lossless.dcm", dicom.JPEGLSLossless},
		{"liver_j2k.dcm", dicom.JPEG2000Lossless},
	} {
		t.Run(tt.syntax.Name(), func(t *testing.T) {
			file := readStoreFixture(t, tt.fixture)
			declared := file.Meta.TransferSyntaxUID
			if declared != tt.syntax {
				t.Fatalf("fixture transfer syntax = %q, want %q", declared, tt.syntax)
			}
			pixels, err := dicom.NewPixelData(file.DataSet, declared)
			if err != nil {
				t.Fatalf("pixel data: error type = %T", err)
			}
			if _, err := dicom.Transcode(pixels, dicom.ExplicitVRLittleEndian); errors.Is(err, dicom.ErrCodecUnavailable) {
				t.Skip("the build has no decoder for this transfer syntax")
			}
			want := nativeStorePixels(t, file.DataSet, declared)
			sop, _ := file.DataSet.GetString(tagSOPClassUID)
			sopClass := dicom.SOPClassUID(sop)
			const accepted = dicom.ExplicitVRLittleEndian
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
			handler.mu.Lock()
			defer handler.mu.Unlock()
			if op := handler.storeOp; sent != accepted || op == nil || op.TransferSyntax != accepted {
				t.Fatalf("sent transfer syntax = %q, want the store on the %q context", sent, accepted)
			}
			if !bytes.Equal(nativeStorePixels(t, handler.storedDS, accepted), want) {
				t.Error("received pixel data differs from the decoded pixel data of the fixture")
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
	if !errors.Is(assocErr.Err, dicom.ErrDecodedFrameMismatch) {
		t.Errorf("Store error cause = %T, want dicom.ErrDecodedFrameMismatch", assocErr.Err)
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

func TestStoreDoesNotDecompressForBigEndianContext(t *testing.T) {
	// The decoders give little-endian samples, so a Big Endian context would change 16-bit values.
	file := rleStoreFixture(t, "MR2_UNCI.dcm")
	declared := file.Meta.TransferSyntaxUID
	sop, _ := file.DataSet.GetString(tagSOPClassUID)
	sopClass := dicom.SOPClassUID(sop)
	supported := []PresentationContext{NewPresentationContext(1, sopClass, dicom.ExplicitVRBigEndian)}
	proposed := []PresentationContext{
		NewPresentationContext(1, sopClass, dicom.ExplicitVRBigEndian),
		NewPresentationContext(3, sopClass, declared),
	}
	assoc, _ := associateToStoreServer(t, supported, proposed, &storeOnlyHandler{status: StatusStoreSuccess})
	_, err := assoc.Store(t.Context(), file.DataSet, WithStoreTransferSyntax(declared))
	assocErr, ok := errors.AsType[*AssociationError](err)
	if !ok || assocErr.Kind != AssociationNoAcceptedContext || assocErr.TransferSyntax != declared {
		t.Fatalf("Store error = %T, want a missing exact presentation context", err)
	}
}

// rleFrame builds one RLE frame of segments byte planes, each a literal run of plane.
func rleFrame(segments int, plane []byte) []byte {
	header := make([]byte, 64)
	binary.LittleEndian.PutUint32(header, uint32(segments))
	segment := append([]byte{byte(len(plane) - 1)}, plane...)
	if len(segment)%2 != 0 {
		segment = append(segment, 0x80)
	}
	frame := header
	for i := range segments {
		binary.LittleEndian.PutUint32(frame[4+4*i:], uint32(len(frame)))
		frame = append(frame, segment...)
	}
	return frame
}

// rleRGBDataSet holds two RGB frames of one row and two columns, one RLE frame for each entry of
// segments. Three segments make a frame that matches the Image Pixel attributes.
func rleRGBDataSet(t *testing.T, segments ...int) *dicom.DataSet {
	t.Helper()
	ds := dicom.NewDataSet()
	ds.SetString(tagSOPClassUID, "1.2.840.10008.5.1.4.1.1.7")
	ds.SetString(tagSOPInstanceUID, "1.2.3.4.5")
	for tag, value := range map[dicom.Tag]int64{
		dicom.TagSamplesPerPixel: 3, dicom.TagPlanarConfiguration: 0, dicom.TagRows: 1, dicom.TagColumns: 2,
		dicom.TagBitsAllocated: 8, dicom.TagBitsStored: 8, dicom.TagHighBit: 7, dicom.TagPixelRepresentation: 0,
	} {
		ds.Set(dicom.Element{Tag: tag, VR: dicom.VRUS, Value: dicom.NewInts(dicom.VRUS, value)})
	}
	ds.SetString(dicom.TagPhotometricInterpretation, "RGB")
	ds.SetString(dicom.TagNumberOfFrames, "2")
	var encoded bytes.Buffer
	if err := dicom.EncodeDataSet(&encoded, ds, dicom.RLELossless); err != nil {
		t.Fatal(err)
	}
	item := func(tag uint16, value []byte) {
		encoded.Write([]byte{0xFE, 0xFF, byte(tag), byte(tag >> 8)})
		_ = binary.Write(&encoded, binary.LittleEndian, uint32(len(value)))
		encoded.Write(value)
	}
	encoded.Write([]byte{0xE0, 0x7F, 0x10, 0x00, 'O', 'B', 0, 0, 0xFF, 0xFF, 0xFF, 0xFF})
	item(0xE000, nil)
	for _, count := range segments {
		item(0xE000, rleFrame(count, []byte{1, 2}))
	}
	item(0xE0DD, nil)
	out, err := dicom.DecodeDataSet(&encoded, dicom.RLELossless)
	if err != nil {
		t.Fatalf("decode crafted data set: %v", err)
	}
	return out
}

func TestDecompressForStorageChecksEachFrame(t *testing.T) {
	const target = dicom.ExplicitVRLittleEndian
	valid, err := decompressForStorage(t.Context(), rleRGBDataSet(t, 3, 3), dicom.RLELossless, target, 0)
	if err != nil {
		t.Fatalf("two frames of three segments: %v", err)
	}
	pixels, _ := valid.Get(dicom.TagPixelData)
	if value, ok := pixels.Value.(*dicom.Bytes); !ok || len(value.Bytes()) != 12 {
		t.Error("two valid frames did not decompress to 12 bytes of native pixel data")
	}
	// Frames of 4 and 8 bytes total 12 bytes, the length of two valid frames, but a receiver would
	// read pixels across the frame boundary.
	_, err = decompressForStorage(t.Context(), rleRGBDataSet(t, 2, 4), dicom.RLELossless, target, 0)
	if !errors.Is(err, dicom.ErrDecodedFrameMismatch) {
		t.Errorf("frames of two and four segments: error = %v, want dicom.ErrDecodedFrameMismatch", err)
	}
}

func TestDecompressForStorageStopsWhenCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := decompressForStorage(ctx, rleRGBDataSet(t, 3, 3), dicom.RLELossless, dicom.ExplicitVRLittleEndian, 0)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
}

func TestDecompressForStorageChecksTheContextFirst(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	// A data set without Pixel Data fails in the first step of the decompression, so only a check
	// that runs before that step returns the context error.
	_, err := decompressForStorage(ctx, dicom.NewDataSet(), dicom.RLELossless, dicom.ExplicitVRLittleEndian, 0)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
}

// Each transfer syntax that permits lossy compression stays out of the decompression, in every build.
func TestPrepareStorageNeverDecompressesALossySyntax(t *testing.T) {
	const sopClass = dicom.SOPClassUID("1.2.840.10008.5.1.4.1.1.7")
	candidates := []storageContext{{id: 1, sopClass: sopClass, syntax: dicom.ExplicitVRLittleEndian}}
	for _, declared := range []dicom.TransferSyntax{
		dicom.JPEGBaseline8Bit, dicom.JPEGExtended12Bit, dicom.JPEGLSNearLossless, dicom.JPEG2000, dicom.HTJ2K,
	} {
		t.Run(declared.Name(), func(t *testing.T) {
			ds := rleRGBDataSet(t, 3, 3)
			_, _, sent, err := prepareStorage(t.Context(), ds, sopClass, declared, candidates, 0)
			assocErr, ok := errors.AsType[*AssociationError](err)
			if !ok || assocErr.Kind != AssociationNoAcceptedContext || assocErr.TransferSyntax != declared {
				t.Fatalf("error = %v, want a missing exact presentation context", err)
			}
			if assocErr.Err != nil || sent != nil {
				t.Errorf("cause = %v, data set = %v, want no decompression attempt", assocErr.Err, sent)
			}
		})
	}
}

// The decompression replaces the Pixel Data of the data set only. Encapsulated Pixel Data in a
// sequence item, such as an icon image, cannot go in an uncompressed transfer syntax.
func TestDecompressForStorageRefusesNestedEncapsulatedPixelData(t *testing.T) {
	ds := rleRGBDataSet(t, 3, 3)
	icon := dicom.NewDataSet()
	pixelData, _ := rleRGBDataSet(t, 3, 3).Get(dicom.TagPixelData)
	icon.Set(pixelData)
	ds.Set(dicom.Element{
		Tag: dicom.TagIconImageSequence, VR: dicom.VRSQ, Value: dicom.NewSequenceValue(dicom.NewSequence(icon)),
	})
	_, err := decompressForStorage(t.Context(), ds, dicom.RLELossless, dicom.ExplicitVRLittleEndian, 0)
	if _, ok := errors.AsType[*ValidationError](err); !ok {
		t.Errorf("error = %v, want *ValidationError", err)
	}
}

// rleRGBDataSet(t, 3, 3) describes two frames of 6 bytes.
func TestDecompressForStorageLimit(t *testing.T) {
	for _, tt := range []struct {
		name  string
		limit int64
		fits  bool
	}{
		{"one frame is over the limit", 5, false},
		{"two frames are over the limit", 11, false},
		{"two frames fit", 12, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := decompressForStorage(
				t.Context(), rleRGBDataSet(t, 3, 3), dicom.RLELossless, dicom.ExplicitVRLittleEndian, tt.limit)
			if _, ok := errors.AsType[*dicom.LimitExceededError](err); ok == tt.fits {
				t.Errorf("error = %v, want a limit error only over the limit", err)
			}
		})
	}
}

func TestMaxDecompressedPixelDataOption(t *testing.T) {
	ae, err := NewAE("LIMITS")
	if err != nil || ae.config().limits.maxDecompressedBytes != 256<<20 {
		t.Fatalf("default limit = %d, error = %v, want 256 MiB", ae.config().limits.maxDecompressedBytes, err)
	}
	ae, err = NewAE("LIMITS", WithMaxDecompressedPixelData(64))
	if err != nil || ae.config().limits.maxDecompressedBytes != 64 {
		t.Fatalf("limit = %d, error = %v, want 64", ae.config().limits.maxDecompressedBytes, err)
	}
	if _, err := NewAE("LIMITS", WithMaxDecompressedPixelData(0)); err == nil {
		t.Error("a limit of zero was accepted")
	}
}

// The limit of the sending AE applies to Store, and a send over the limit writes no PDU.
func TestStoreDoesNotDecompressOverTheLimit(t *testing.T) {
	file := rleStoreFixture(t, "MR2_UNCI.dcm")
	declared := file.Meta.TransferSyntaxUID
	sop, _ := file.DataSet.GetString(tagSOPClassUID)
	sopClass := dicom.SOPClassUID(sop)
	supported := []PresentationContext{NewPresentationContext(1, sopClass, dicom.ExplicitVRLittleEndian)}
	proposed := []PresentationContext{
		NewPresentationContext(1, sopClass, dicom.ExplicitVRLittleEndian),
		NewPresentationContext(3, sopClass, declared),
	}
	assoc, count := associateToStoreServer(
		t, supported, proposed, &storeOnlyHandler{status: StatusStoreSuccess}, WithMaxDecompressedPixelData(1024))
	_, err := assoc.Store(t.Context(), file.DataSet, WithStoreTransferSyntax(declared))
	assocErr, ok := errors.AsType[*AssociationError](err)
	if !ok || assocErr.Kind != AssociationNoAcceptedContext {
		t.Fatalf("Store error = %T, want a missing exact presentation context", err)
	}
	if _, ok := errors.AsType[*dicom.LimitExceededError](assocErr.Err); !ok {
		t.Errorf("Store error cause = %T, want *dicom.LimitExceededError", assocErr.Err)
	}
	assertOnlyFollowUpStoreReachedServer(t, assoc, count, nativeStoreDataSet(sopClass))
}

func TestSubByteFramesPackContinuously(t *testing.T) {
	for _, tt := range []struct {
		name     string
		geometry dicom.PixelGeometry
		want     bool
	}{
		{"8-bit", dicom.PixelGeometry{Rows: 1, Columns: 3, SamplesPerPixel: 1, BitsAllocated: 8, NumberOfFrames: 2}, true},
		{"1-bit, one frame", dicom.PixelGeometry{Rows: 1, Columns: 3, SamplesPerPixel: 1, BitsAllocated: 1}, true},
		{
			"1-bit, frames end on a byte",
			dicom.PixelGeometry{Rows: 2, Columns: 4, SamplesPerPixel: 1, BitsAllocated: 1, NumberOfFrames: 3}, true,
		},
		{
			"1-bit, frames end inside a byte",
			dicom.PixelGeometry{Rows: 1, Columns: 2, SamplesPerPixel: 1, BitsAllocated: 1, NumberOfFrames: 2}, false,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := framesEndOnByteBoundary(tt.geometry); got != tt.want {
				t.Errorf("framesEndOnByteBoundary = %t, want %t", got, tt.want)
			}
		})
	}
}
