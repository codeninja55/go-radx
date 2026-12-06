package dicomweb

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/codeninja55/go-radx/dicom"
)

// The helpers below assemble a Part 10 object by hand, so an input never comes from
// the writer under test.

const (
	postedFixSOPClass    = "1.2.840.10008.5.1.4.1.1.2"
	postedFixSOPInstance = "1.2.826.0.1.3680043.8.498.200000003"
	postedFixStudy       = "1.2.826.0.1.3680043.8.498.200000001"
	postedFixJPEG        = "1.2.840.10008.1.2.4.50"
)

func postedFixElement(group, element uint16, vr string, length uint32, value []byte) []byte {
	bo := binary.LittleEndian
	b := bo.AppendUint16(nil, group)
	b = bo.AppendUint16(b, element)
	b = append(b, vr...)
	switch vr {
	case "OB", "OW", "SQ", "UN":
		b = append(b, 0, 0)
		b = bo.AppendUint32(b, length)
	default:
		b = bo.AppendUint16(b, uint16(length))
	}
	return append(b, value...)
}

func postedFixUI(group, element uint16, uid string) []byte {
	v := []byte(uid)
	if len(v)%2 == 1 {
		v = append(v, 0x00)
	}
	return postedFixElement(group, element, "UI", uint32(len(v)), v)
}

func postedFixItem(content []byte) []byte {
	bo := binary.LittleEndian
	b := bo.AppendUint32(bo.AppendUint16(bo.AppendUint16(nil, 0xFFFE), 0xE000), uint32(len(content)))
	return append(b, content...)
}

// postedFixCompressedFile is a synthetic Part 10 object in JPEG Baseline: encapsulated
// pixel data with an empty Basic Offset Table and one fragment of arbitrary bytes.
func postedFixCompressedFile() []byte {
	bo := binary.LittleEndian
	pixels := slices.Concat(
		postedFixItem(nil),
		postedFixItem([]byte{0xFF, 0xD8, 0x11, 0x22, 0x33, 0x44, 0xFF, 0xD9}),
		bo.AppendUint32(bo.AppendUint16(bo.AppendUint16(nil, 0xFFFE), 0xE0DD), 0),
	)
	return postedFixPart10(postedFixJPEG, slices.Concat(
		postedFixUI(0x0008, 0x0016, postedFixSOPClass),
		postedFixUI(0x0008, 0x0018, postedFixSOPInstance),
		postedFixUI(0x0020, 0x000D, postedFixStudy),
		postedFixUI(0x0020, 0x000E, "1.2.826.0.1.3680043.8.498.200000002"),
		postedFixElement(0x7FE0, 0x0010, "OB", 0xFFFFFFFF, pixels),
	))
}

// postedFixPart10 wraps the main data set bytes, written as given, in a preamble and a
// File Meta group naming postedFixSOPClass, postedFixSOPInstance and transfer syntax ts.
func postedFixPart10(ts string, mainDataSet []byte) []byte {
	return postedFixPart10Group(slices.Concat(
		postedFixElement(0x0002, 0x0001, "OB", 2, []byte{0x00, 0x01}),
		postedFixUI(0x0002, 0x0002, postedFixSOPClass),
		postedFixUI(0x0002, 0x0003, postedFixSOPInstance),
		postedFixUI(0x0002, 0x0010, ts),
		postedFixUI(0x0002, 0x0012, "1.2.826.0.1.3680043.8.498.1"),
	), mainDataSet)
}

// postedFixPart10Group wraps File Meta group elements and main data set bytes, both
// written as given, with a (0002,0000) group length that covers group exactly.
func postedFixPart10Group(group, mainDataSet []byte) []byte {
	bo := binary.LittleEndian
	return slices.Concat(
		make([]byte, 128), []byte("DICM"),
		postedFixElement(0x0002, 0x0000, "UL", 4, bo.AppendUint32(nil, uint32(len(group)))),
		group, mainDataSet,
	)
}

// postedBackend records what the server hands an InstanceStoreBackend.
type postedBackend struct {
	mu       sync.Mutex
	posted   []PostedInstance
	dataSets int
	result   StoreResult
	err      error
}

func (b *postedBackend) Store(context.Context, *dicom.DataSet) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.dataSets++
	return nil
}

func (b *postedBackend) StoreInstance(_ context.Context, inst PostedInstance) (StoreResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.posted = append(b.posted, inst)
	return b.result, b.err
}

// postObjects POSTs each object as one application/dicom part to path on a server
// that stores through backend, and returns the status and the response body.
func postObjects(t *testing.T, backend StoreBackend, path string, objects ...[]byte) (int, string) {
	t.Helper()
	srv, err := NewServer(WithStoreBackend(backend))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	hs := httptest.NewServer(srv.Handler())
	t.Cleanup(hs.Close)

	const boundary = "synthboundary"
	var body bytes.Buffer
	for _, object := range objects {
		body.WriteString("--" + boundary + "\r\nContent-Type: application/dicom\r\n\r\n")
		body.Write(object)
		body.WriteString("\r\n")
	}
	body.WriteString("--" + boundary + "--\r\n")
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, hs.URL+path, &body)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", `multipart/related; type="application/dicom"; boundary=`+boundary)
	req.Header.Set("Accept", "application/dicom+json")
	resp, err := hs.Client().Do(req)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	rb, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(rb)
}

func TestServerHandsBackendThePostedObject(t *testing.T) {
	backend := &postedBackend{}
	object := postedFixCompressedFile()

	status, body := postObjects(t, backend, "/studies", object)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", status, body)
	}
	if len(backend.posted) != 1 || backend.dataSets != 0 {
		t.Fatalf("backend got %d posted instances and %d bare data sets, want 1 and 0", len(backend.posted), backend.dataSets)
	}
	got := backend.posted[0]
	if got.TransferSyntax != postedFixJPEG {
		t.Errorf("TransferSyntax = %q, want %q", got.TransferSyntax, postedFixJPEG)
	}
	if !bytes.Equal(got.Encoded, object) {
		t.Errorf("Encoded differs from the posted object (%d bytes, want %d)", len(got.Encoded), len(object))
	}
	if cap(got.Encoded) != len(got.Encoded) {
		t.Errorf("Encoded capacity %d, want its length %d", cap(got.Encoded), len(got.Encoded))
	}
	if got.File == nil || got.File.Meta == nil || got.File.DataSet == nil {
		t.Fatalf("File is incomplete: %+v", got.File)
	}
	if got.File.Meta.MediaStorageSOPInstanceUID != postedFixSOPInstance {
		t.Errorf("File Meta SOP Instance UID = %q", got.File.Meta.MediaStorageSOPInstanceUID)
	}
	if uid, _ := got.File.DataSet.GetString(dicom.TagSOPInstanceUID); uid != postedFixSOPInstance {
		t.Errorf("data set SOP Instance UID = %q", uid)
	}
}

func TestServerReportsPostedInstanceWarningAndFailure(t *testing.T) {
	warned := &postedBackend{result: StoreResult{Warning: 0xB000}}
	status, body := postObjects(t, warned, "/studies", postedFixCompressedFile())
	if status != http.StatusOK || !strings.Contains(body, `"00081196":{"vr":"US","Value":[45056]}`) {
		t.Errorf("warned store: status = %d, body = %s; want 200 with Warning Reason (0008,1196) 0xB000", status, body)
	}

	failed := &postedBackend{err: &FailureReasonError{Reason: 0xA700}}
	status, body = postObjects(t, failed, "/studies", postedFixCompressedFile())
	if status != http.StatusConflict || !strings.Contains(body, `"00081197":{"vr":"US","Value":[42752]}`) {
		t.Errorf("failed store: status = %d, body = %s; want 409 with Failure Reason (0008,1197) 0xA700", status, body)
	}
}

func TestServerDoesNotHandOverAnInstanceOutsideTheTargetStudy(t *testing.T) {
	backend := &postedBackend{}
	status, _ := postObjects(t, backend, "/studies/1.2.3.4", postedFixCompressedFile())
	if status != http.StatusConflict {
		t.Errorf("status = %d, want 409", status)
	}
	if len(backend.posted) != 0 {
		t.Errorf("backend got %d instances for a study the request did not target", len(backend.posted))
	}
}

// A backend that stores the posted bytes indexes the object by what a reader finds in
// it. An object whose File Meta names a different instance than its data set can be
// read two ways, so the server refuses that one instance before the backend sees it and
// stores the other parts of the request.
func TestServerRefusesPostedObjectWhoseFileMetaDisagreesWithDataSet(t *testing.T) {
	tests := []struct {
		name string
		uid  string
		swap byte
	}{
		{name: "SOP Instance UID", uid: postedFixSOPInstance, swap: '9'},
		{name: "SOP Class UID", uid: postedFixSOPClass, swap: '3'},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			object := postedFixCompressedFile()
			// The UID appears first in the File Meta and then in the data set. Change
			// the last digit of the first occurrence only.
			i := bytes.Index(object, []byte(tt.uid))
			if i < 0 || bytes.Count(object, []byte(tt.uid)) != 2 {
				t.Fatalf("fixture does not hold the UID exactly twice")
			}
			object[i+len(tt.uid)-1] = tt.swap

			backend := &postedBackend{}
			status, body := postObjects(t, backend, "/studies", object, postedFixCompressedFile())
			if status != http.StatusAccepted {
				t.Errorf("status = %d, want 202: %s", status, body)
			}
			if !strings.Contains(body, failureReasonJSON(failureReasonCannotUnderstand)) {
				t.Errorf("body has no Failure Reason 0x%04X: %s", failureReasonCannotUnderstand, body)
			}
			if len(backend.posted) != 1 || !bytes.Equal(backend.posted[0].Encoded, postedFixCompressedFile()) {
				t.Errorf("backend got %d instances, want only the consistent one", len(backend.posted))
			}
		})
	}
}

func failureReasonJSON(code uint16) string {
	return fmt.Sprintf(`"00081197":{"vr":"US","Value":[%d]}`, code)
}

// postedFixTwoIdentities is an object whose data set repeats (0008,0018) and (0020,000D).
// The tolerant reader keeps the last values, which match the File Meta and study; a
// reader that keeps the first values sees another instance in another study.
func postedFixTwoIdentities() []byte {
	return postedFixPart10(postedFixJPEG, slices.Concat(
		postedFixUI(0x0008, 0x0016, postedFixSOPClass),
		postedFixUI(0x0008, 0x0018, "1.2.826.0.1.3680043.8.498.999999993"),
		postedFixUI(0x0020, 0x000D, "1.2.826.0.1.3680043.8.498.999999991"),
		postedFixUI(0x0008, 0x0018, postedFixSOPInstance),
		postedFixUI(0x0020, 0x000D, postedFixStudy),
	))
}

func TestServerRefusesPostedObjectWithRepeatedOrOutOfOrderTags(t *testing.T) {
	tests := []struct {
		name   string
		object []byte
	}{
		{name: "two identities", object: postedFixTwoIdentities()},
		{name: "adjacent repeat", object: postedFixPart10(postedFixJPEG, slices.Concat(
			postedFixUI(0x0008, 0x0016, postedFixSOPClass),
			postedFixUI(0x0008, 0x0018, postedFixSOPInstance),
			postedFixUI(0x0008, 0x0018, postedFixSOPInstance),
			postedFixUI(0x0020, 0x000D, postedFixStudy),
		))},
		{name: "out of order only", object: postedFixPart10(postedFixJPEG, slices.Concat(
			postedFixUI(0x0008, 0x0016, postedFixSOPClass),
			postedFixUI(0x0020, 0x000D, postedFixStudy),
			postedFixUI(0x0008, 0x0018, postedFixSOPInstance),
		))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			backend := &postedBackend{}
			status, body := postObjects(t, backend, "/studies/"+postedFixStudy, tt.object, postedFixCompressedFile())
			if status != http.StatusAccepted {
				t.Errorf("status = %d, want 202: %s", status, body)
			}
			if !strings.Contains(body, failureReasonJSON(failureReasonCannotUnderstand)) {
				t.Errorf("body has no Failure Reason 0x%04X: %s", failureReasonCannotUnderstand, body)
			}
			if len(backend.posted) != 1 || !bytes.Equal(backend.posted[0].Encoded, postedFixCompressedFile()) {
				t.Errorf("backend got %d instances, want only the well-formed one", len(backend.posted))
			}
		})
	}
}

// A parser that keeps the first value of a repeated File Meta element, or one that reads
// group 0002 until the group changes instead of trusting (0002,0000), would see another
// transfer syntax or identity in the bytes the backend stores.
func TestServerRefusesPostedObjectWithAmbiguousFileMeta(t *testing.T) {
	const explicitLE = "1.2.840.10008.1.2.1"
	class := postedFixUI(0x0002, 0x0002, postedFixSOPClass)
	instance := postedFixUI(0x0002, 0x0003, postedFixSOPInstance)
	ts := postedFixUI(0x0002, 0x0010, explicitLE)
	mainDataSet := slices.Concat(
		postedFixUI(0x0008, 0x0016, postedFixSOPClass),
		postedFixUI(0x0008, 0x0018, postedFixSOPInstance),
		postedFixUI(0x0020, 0x000D, postedFixStudy),
	)
	tests := []struct {
		name   string
		object []byte
	}{
		{name: "repeated transfer syntax", object: postedFixPart10Group(
			slices.Concat(class, instance, postedFixUI(0x0002, 0x0010, postedFixJPEG), ts), mainDataSet)},
		{name: "out-of-order File Meta element", object: postedFixPart10Group(
			slices.Concat(instance, class, ts), mainDataSet)},
		{name: "group 0002 element after the declared group", object: postedFixPart10Group(
			slices.Concat(class, instance, ts),
			slices.Concat(postedFixUI(0x0002, 0x0010, postedFixJPEG), mainDataSet))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			backend := &postedBackend{}
			status, body := postObjects(t, backend, "/studies/"+postedFixStudy, tt.object, postedFixCompressedFile())
			if status != http.StatusAccepted {
				t.Errorf("status = %d, want 202: %s", status, body)
			}
			if !strings.Contains(body, failureReasonJSON(failureReasonCannotUnderstand)) {
				t.Errorf("body has no Failure Reason 0x%04X: %s", failureReasonCannotUnderstand, body)
			}
			if len(backend.posted) != 1 || !bytes.Equal(backend.posted[0].Encoded, postedFixCompressedFile()) {
				t.Errorf("backend got %d instances, want only the well-formed one", len(backend.posted))
			}
		})
	}
}

// A backend that takes data sets only never sees the posted bytes, so it keeps
// receiving the parsed data set as before.
func TestServerStoresRepeatedTagObjectInDataSetBackend(t *testing.T) {
	backend := newMemStore()
	status, body := postObjects(t, backend, "/studies/"+postedFixStudy, postedFixTwoIdentities())
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", status, body)
	}
	if _, ok := backend.instances[postedFixSOPInstance]; !ok {
		t.Errorf("data-set backend did not receive the instance")
	}
}

// File Meta and data set pad the same UIDs differently. Neither names another object,
// so the server accepts the object and hands the backend the bytes as posted. The
// server does not re-encode, so a space-padded File Meta UID is accepted too.
func TestServerAcceptsPostedObjectWithDifferentUIDPadding(t *testing.T) {
	tests := []struct {
		name                string
		metaPad, dataSetPad byte
	}{
		{name: "NUL in File Meta, space in data set", metaPad: 0x00, dataSetPad: ' '},
		{name: "space in File Meta, NUL in data set", metaPad: ' ', dataSetPad: 0x00},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			object := stowFixPaddedFile(tt.metaPad, tt.dataSetPad)
			backend := &postedBackend{}
			status, body := postObjects(t, backend, "/studies/"+stowFixStudy, object)
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", status, body)
			}
			if len(backend.posted) != 1 || !bytes.Equal(backend.posted[0].Encoded, object) {
				t.Errorf("backend did not receive the posted bytes unchanged")
			}
		})
	}
}

// The deflate decoder stops at the end of the compressed stream, so bytes after it are
// never read by the decoder. Encoded must still be every byte of the part.
func TestServerHandsBackendEveryByteOfADeflatedPart(t *testing.T) {
	var main bytes.Buffer
	for i := range 400 {
		main.Write(postedFixElement(0x0009, uint16(0x1000+i), "LO", 16, []byte("SYNTHETIC VALUE ")))
	}
	var deflated bytes.Buffer
	fw, err := flate.NewWriter(&deflated, flate.BestCompression)
	if err != nil {
		t.Fatalf("flate: %v", err)
	}
	header := slices.Concat(
		postedFixUI(0x0008, 0x0016, postedFixSOPClass),
		postedFixUI(0x0008, 0x0018, postedFixSOPInstance),
	)
	_, _ = fw.Write(header)
	_, _ = fw.Write(main.Bytes())
	if err := fw.Close(); err != nil {
		t.Fatalf("flate close: %v", err)
	}
	trailing := bytes.Repeat([]byte{0xA5}, 20000)
	object := slices.Concat(postedFixPart10(string(dicom.DeflatedExplicitVRLittleEndian), deflated.Bytes()), trailing)

	backend := &postedBackend{}
	status, body := postObjects(t, backend, "/studies", object)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", status, body)
	}
	if len(backend.posted) != 1 {
		t.Fatalf("backend got %d instances, want 1", len(backend.posted))
	}
	got := backend.posted[0].Encoded
	if !bytes.Equal(got, object) {
		t.Errorf("Encoded is %d bytes, want the %d posted bytes", len(got), len(object))
	}
	if cap(got) != len(got) {
		t.Errorf("Encoded capacity %d, want its length %d", cap(got), len(got))
	}
}

// Outside a deflate stream the reader parses bytes after the object as elements, so
// trailing bytes in a non-deflated part still fail the request.
func TestServerRefusesNonDeflatedPartWithTrailingBytes(t *testing.T) {
	object := slices.Concat(postedFixCompressedFile(), bytes.Repeat([]byte{0xA5}, 64))
	backend := &postedBackend{}
	status, body := postObjects(t, backend, "/studies", object)
	if status < 400 || status >= 500 {
		t.Errorf("status = %d, want a 4xx: %s", status, body)
	}
	if len(backend.posted) != 0 {
		t.Errorf("backend got %d instances from a part with trailing bytes", len(backend.posted))
	}
}
