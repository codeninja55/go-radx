package dicomweb

import (
	"bytes"
	"context"
	"encoding/binary"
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
	group := slices.Concat(
		postedFixElement(0x0002, 0x0001, "OB", 2, []byte{0x00, 0x01}),
		postedFixUI(0x0002, 0x0002, postedFixSOPClass),
		postedFixUI(0x0002, 0x0003, postedFixSOPInstance),
		postedFixUI(0x0002, 0x0010, postedFixJPEG),
		postedFixUI(0x0002, 0x0012, "1.2.826.0.1.3680043.8.498.1"),
	)
	pixels := slices.Concat(
		postedFixItem(nil),
		postedFixItem([]byte{0xFF, 0xD8, 0x11, 0x22, 0x33, 0x44, 0xFF, 0xD9}),
		bo.AppendUint32(bo.AppendUint16(bo.AppendUint16(nil, 0xFFFE), 0xE0DD), 0),
	)
	dataSet := slices.Concat(
		postedFixUI(0x0008, 0x0016, postedFixSOPClass),
		postedFixUI(0x0008, 0x0018, postedFixSOPInstance),
		postedFixUI(0x0020, 0x000D, postedFixStudy),
		postedFixUI(0x0020, 0x000E, "1.2.826.0.1.3680043.8.498.200000002"),
		postedFixElement(0x7FE0, 0x0010, "OB", 0xFFFFFFFF, pixels),
	)
	return slices.Concat(
		make([]byte, 128), []byte("DICM"),
		postedFixElement(0x0002, 0x0000, "UL", 4, bo.AppendUint32(nil, uint32(len(group)))),
		group, dataSet,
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
// read two ways, so the server refuses it before the backend sees it.
func TestServerRefusesPostedObjectWhoseFileMetaDisagreesWithDataSet(t *testing.T) {
	object := postedFixCompressedFile()
	// The SOP Instance UID appears first in the File Meta (0002,0003) and then in the
	// data set (0008,0018). Change one digit of the first occurrence only.
	i := bytes.Index(object, []byte(postedFixSOPInstance))
	if i < 0 || bytes.Count(object, []byte(postedFixSOPInstance)) != 2 {
		t.Fatalf("fixture does not hold the SOP Instance UID exactly twice")
	}
	object[i+len(postedFixSOPInstance)-1] = '9'

	backend := &postedBackend{}
	status, body := postObjects(t, backend, "/studies", object)
	if status != http.StatusBadRequest {
		t.Errorf("status = %d, want 400: %s", status, body)
	}
	if len(backend.posted) != 0 {
		t.Errorf("backend got %d instances from an object with a contradictory File Meta", len(backend.posted))
	}
}
