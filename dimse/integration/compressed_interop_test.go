//go:build interop

package integration

import (
	"bytes"
	"context"
	"encoding/binary"
	"path/filepath"
	"testing"
	"time"

	"github.com/codeninja55/go-radx/dicom"
	"github.com/codeninja55/go-radx/dimse"
	"github.com/codeninja55/go-radx/dimse/integration/dcm4chee"
	"github.com/codeninja55/go-radx/dimse/integration/orthanc"
)

func TestInteropOrthancCompressedStoreGet(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	orth := startOrthanc(ctx, t)
	testCompressedStoreGet(ctx, t, orth.DICOMAddr(), orthanc.AETitle, func(t *testing.T, uid string) bool {
		return waitForInstance(ctx, t, orth, uid)
	})
}

func TestInteropDcm4cheeCompressedStoreGet(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	defer cancel()
	arc := startDcm4chee(ctx, t)
	testCompressedStoreGet(ctx, t, arc.DICOMAddr(), dcm4chee.AETitle, func(t *testing.T, uid string) bool {
		return waitForDcm4cheeInstance(ctx, t, arc, uid)
	})
}

func testCompressedStoreGet(ctx context.Context, t *testing.T, addr, title string, persisted func(*testing.T, string) bool) {
	t.Helper()
	calling, err := dimse.ParseAETitle("RADX-SCU")
	if err != nil {
		t.Fatal(err)
	}
	called, err := dimse.ParseAETitle(title)
	if err != nil {
		t.Fatal(err)
	}
	ae, err := dimse.NewAE(calling)
	if err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		name, file string
		syntax     dicom.TransferSyntax
	}{
		{"JPEG2000", "MR_small_jp2klossless.dcm", dicom.JPEG2000Lossless},
		{"JPEGLS", "MR_small_jpeg_ls_lossless.dcm", dicom.JPEGLSLossless},
	} {
		t.Run(tt.name, func(t *testing.T) {
			file, err := dicom.ReadFile(filepath.Join("..", "..", "testdata", "dicom", tt.file))
			if err != nil {
				t.Fatal(err)
			}
			if file.Meta.TransferSyntaxUID != tt.syntax {
				t.Fatalf("fixture syntax = %s, want %s", file.Meta.TransferSyntaxUID, tt.syntax)
			}
			ds := file.DataSet
			want := pixelFragments(t, ds, tt.syntax)
			sopClass := dicom.SOPClassUID(fixtureUID(t, ds, dicom.TagSOPClassUID))
			instance := fixtureUID(t, ds, dicom.TagSOPInstanceUID)
			query := dicom.NewDataSet()
			query.SetString(dicom.TagStudyInstanceUID, fixtureUID(t, ds, dicom.TagStudyInstanceUID))
			query.SetString(dicom.TagSeriesInstanceUID, fixtureUID(t, ds, dicom.TagSeriesInstanceUID))
			query.SetString(dicom.TagSOPInstanceUID, instance)

			contexts, err := dimse.AddDedicatedContexts(dimse.QueryRetrieveContexts(),
				dimse.StorageSyntax{SOPClass: sopClass, TransferSyntax: tt.syntax})
			if err != nil {
				t.Fatal(err)
			}
			assoc, err := ae.Associate(ctx, addr, called, contexts,
				dimse.WithRoleSelection(dimse.RoleSelection{SOPClassUID: sopClass, SCURole: true, SCPRole: true}))
			if err != nil {
				t.Fatalf("associate: %v", err)
			}
			defer func() { _ = assoc.Release(ctx) }()
			requireStorageSCPRoleGranted(t, assoc, sopClass)

			var sent dicom.TransferSyntax
			status, err := assoc.Store(ctx, ds, dimse.WithStoreTransferSyntax(tt.syntax), dimse.WithStoreSentTransferSyntax(&sent))
			if err != nil || !status.IsSuccess() {
				t.Fatalf("C-STORE status=%s err=%v, want success", status, err)
			}
			if sent != tt.syntax {
				t.Fatalf("C-STORE sent %s, want %s", sent, tt.syntax)
			}
			if !persisted(t, instance) {
				t.Fatal("archive did not persist the instance before C-GET")
			}

			sink := getCompressedInstance(ctx, t, assoc, query)
			if got, _ := sink.ds.GetString(dicom.TagSOPInstanceUID); got != instance {
				t.Fatal("C-GET returned a different SOP Instance UID")
			}
			if sink.syntax != tt.syntax {
				t.Fatalf("C-GET received %s, want %s", sink.syntax, tt.syntax)
			}
			if !bytes.Equal(pixelFragments(t, sink.ds, sink.syntax), want) {
				t.Fatal("C-GET pixel fragments differ from the original fixture")
			}
		})
	}
}

func fixtureUID(t *testing.T, ds *dicom.DataSet, tag dicom.Tag) string {
	t.Helper()
	uid, ok := ds.GetString(tag)
	if !ok || uid == "" {
		t.Fatalf("missing fixture UID at %v", tag)
	}
	return uid
}

type compressedSink struct {
	count  int
	ds     *dicom.DataSet
	syntax dicom.TransferSyntax
}

func (s *compressedSink) Store(_ context.Context, ds *dicom.DataSet, info dimse.OpInfo) dimse.Status {
	s.count++
	s.ds = ds
	s.syntax = info.TransferSyntax
	return dimse.StatusStoreSuccess
}

func getCompressedInstance(ctx context.Context, t *testing.T, assoc *dimse.Association, query *dicom.DataSet) *compressedSink {
	t.Helper()
	sink := &compressedSink{}
	var success bool
	for status := range assoc.Get(ctx, query, dimse.QueryLevelImage, sink) {
		success = status.IsSuccess()
	}
	if err := assoc.LastError(); err != nil {
		t.Fatalf("C-GET: %v", err)
	}
	counts := assoc.SubOperationCounts()
	if !success || counts.Completed != 1 || counts.Failed != 0 || counts.Warning != 0 || sink.count != 1 {
		t.Fatalf("C-GET success=%t counts=%+v received=%d, want one successful instance", success, counts, sink.count)
	}
	return sink
}

// Compare the verbatim fragment items, including item lengths. The archive may
// rewrite the Pixel Data VR or Basic Offset Table without changing any fragment.
func pixelFragments(t *testing.T, ds *dicom.DataSet, syntax dicom.TransferSyntax) []byte {
	t.Helper()
	pixel, ok := ds.Get(dicom.TagPixelData)
	if !ok || !dicom.IsEncapsulatedValue(pixel.Value) {
		t.Fatal("missing encapsulated Pixel Data")
	}
	pixelOnly := dicom.NewDataSet()
	pixelOnly.Set(pixel)
	var encoded bytes.Buffer
	if err := dicom.EncodeDataSet(&encoded, pixelOnly, syntax); err != nil {
		t.Fatalf("encode Pixel Data: %v", err)
	}

	const elementHeader, itemHeader = 12, 8
	data := encoded.Bytes()
	if len(data) < elementHeader+2*itemHeader {
		t.Fatal("truncated encapsulated Pixel Data")
	}
	items := data[elementHeader : len(data)-itemHeader] // Exclude the sequence delimiter.
	tableLength := binary.LittleEndian.Uint32(items[4:8])
	if uint64(tableLength)+2*itemHeader >= uint64(len(items)) {
		t.Fatal("missing pixel fragments after Basic Offset Table")
	}
	return items[itemHeader+tableLength:]
}
