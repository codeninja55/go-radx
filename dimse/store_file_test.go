package dimse

import (
	"bytes"
	"errors"
	"path/filepath"
	"testing"

	"github.com/codeninja55/go-radx/dicom"
)

func TestStorageSyntaxForFileUsesDataSetClassFromHeader(t *testing.T) {
	file, err := dicom.ReadFile(filepath.Join("..", "testdata", "dicom", "MR_small_jpeg_ls_lossless.dcm"),
		dicom.WithStopAtPixelData())
	if err != nil {
		t.Fatal(err)
	}
	file.Meta.MediaStorageSOPClassUID = "1.2.3"
	pair, err := StorageSyntaxForFile(file)
	if err != nil {
		t.Fatal(err)
	}
	want := StorageSyntax{SOPClass: "1.2.840.10008.5.1.4.1.1.4", TransferSyntax: dicom.JPEGLSLossless}
	if pair != want {
		t.Fatalf("StorageSyntaxForFile = %v, want %v", pair, want)
	}
	contexts, err := AddDedicatedContexts(StorageContexts(), pair)
	if err != nil {
		t.Fatal(err)
	}
	if !proposes(contexts, want) {
		t.Error("missing dedicated context for the data set's SOP Class")
	}
}

func TestStoreFileUsesFileMetaSyntax(t *testing.T) {
	for _, name := range []string{"liver_j2k.dcm", "MR_small_jpeg_ls_lossless.dcm"} {
		t.Run(name, func(t *testing.T) {
			file := readStoreFixture(t, name)
			file.Meta.MediaStorageSOPClassUID = "1.2.3"
			pair, err := StorageSyntaxForFile(file)
			if err != nil {
				t.Fatal(err)
			}
			proposed, err := AddDedicatedContexts(nil, pair)
			if err != nil {
				t.Fatal(err)
			}
			supported := []PresentationContext{NewPresentationContext(1, pair.SOPClass, pair.TransferSyntax)}
			handler := &serverTestHandler{storeStatus: StatusStoreElementDiscarded}
			assoc, _ := associateToStoreServer(t, supported, proposed, handler)
			before := encodeStorePixelElement(t, file.DataSet, pair.TransferSyntax)
			var sent dicom.TransferSyntax
			status, err := assoc.StoreFile(t.Context(), file, WithStoreTransferSyntax(dicom.ExplicitVRLittleEndian),
				WithStoreSentTransferSyntax(&sent))
			if err != nil || status.Code != StatusStoreElementDiscarded.Code || sent != pair.TransferSyntax {
				t.Fatalf("StoreFile status = %v, syntax = %q, error type = %T", status, sent, err)
			}
			handler.mu.Lock()
			defer handler.mu.Unlock()
			if !bytes.Equal(encodeStorePixelElement(t, handler.storedDS, sent), before) {
				t.Error("received pixel data differs from the file")
			}
			if file.Meta.MediaStorageSOPClassUID != "1.2.3" || file.Meta.TransferSyntaxUID != pair.TransferSyntax ||
				!bytes.Equal(encodeStorePixelElement(t, file.DataSet, sent), before) {
				t.Error("StoreFile changed the file")
			}
		})
	}
}

func TestStoreFileLosslessFallback(t *testing.T) {
	file := rleStoreFixture(t, "MR2_UNCI.dcm")
	before := encodeStorePixelElement(t, file.DataSet, dicom.RLELossless)
	want := nativeStorePixels(t, file.DataSet, dicom.RLELossless)
	handler := &serverTestHandler{storeStatus: StatusStoreSuccess}
	assoc, _ := associateToStoreServer(t, StorageContexts(), StorageContexts(), handler)
	var sent dicom.TransferSyntax
	status, err := assoc.StoreFile(t.Context(), file, WithStoreSentTransferSyntax(&sent))
	if err != nil || !status.IsSuccess() || sent == "" || sent.IsEncapsulated() {
		t.Fatalf("StoreFile status = %v, syntax = %q, error type = %T", status, sent, err)
	}
	if file.Meta.TransferSyntaxUID != dicom.RLELossless ||
		!bytes.Equal(encodeStorePixelElement(t, file.DataSet, dicom.RLELossless), before) {
		t.Error("fallback changed the file")
	}
	handler.mu.Lock()
	defer handler.mu.Unlock()
	if handler.storeOp.TransferSyntax != sent || !bytes.Equal(nativeStorePixels(t, handler.storedDS, sent), want) {
		t.Error("received syntax or pixel values differ from the expected fallback")
	}
}

func TestStoreFileRejectsInvalidInputsBeforeSending(t *testing.T) {
	assoc, count := associateToStoreServer(t, StorageContexts(), StorageContexts(), &storeOnlyHandler{
		status: StatusStoreSuccess,
	})
	ds := sampleStoreDataSet()
	for _, file := range []*dicom.File{
		nil,
		{DataSet: ds},
		{DataSet: ds, Meta: &dicom.FileMeta{}},
		{Meta: &dicom.FileMeta{TransferSyntaxUID: dicom.ExplicitVRLittleEndian}},
	} {
		_, err := assoc.StoreFile(t.Context(), file)
		if _, ok := errors.AsType[*ValidationError](err); !ok {
			t.Errorf("StoreFile error = %T, want *ValidationError", err)
		}
	}
	lossy := readStoreFixture(t, "JPGExtended.dcm")
	_, err := assoc.StoreFile(t.Context(), lossy)
	if ae, ok := errors.AsType[*AssociationError](err); !ok || ae.Kind != AssociationNoAcceptedContext ||
		ae.TransferSyntax != lossy.Meta.TransferSyntaxUID {
		t.Errorf("StoreFile error = %T, want AssociationNoAcceptedContext for the lossy syntax", err)
	}
	assertOnlyFollowUpStoreReachedServer(t, assoc, count, ds)
}

func TestStorageSyntaxForFileInvalidInput(t *testing.T) {
	meta := &dicom.FileMeta{TransferSyntaxUID: dicom.ExplicitVRLittleEndian, MediaStorageSOPClassUID: "1.2.3"}
	ds := nativeStoreDataSet("1.2.3")
	for _, tt := range []struct {
		name string
		file *dicom.File
	}{
		{"nil file", nil},
		{"nil data set", &dicom.File{Meta: meta}},
		{"nil meta", &dicom.File{DataSet: ds}},
		{"missing syntax", &dicom.File{DataSet: ds, Meta: &dicom.FileMeta{}}},
		{"unknown syntax", &dicom.File{DataSet: ds, Meta: &dicom.FileMeta{TransferSyntaxUID: "1.2.3"}}},
		{"missing class", &dicom.File{DataSet: dicom.NewDataSet(), Meta: meta}},
		{"invalid class", &dicom.File{DataSet: nativeStoreDataSet("bad"), Meta: meta}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := StorageSyntaxForFile(tt.file)
			if _, ok := errors.AsType[*ValidationError](err); !ok {
				t.Errorf("StorageSyntaxForFile error = %T, want *ValidationError", err)
			}
		})
	}
}
