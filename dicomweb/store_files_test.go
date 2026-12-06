package dicomweb

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"mime"
	"mime/multipart"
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
	stowFixSOPClass    = "1.2.840.10008.5.1.4.1.1.2"
	stowFixSOPInstance = "1.2.826.0.1.3680043.8.498.100000003"
	stowFixStudy       = "1.2.826.0.1.3680043.8.498.100000001"
	stowFixSeries      = "1.2.826.0.1.3680043.8.498.100000002"
	stowFixJPEG        = "1.2.840.10008.1.2.4.50"
)

func stowFixU16(v uint16) []byte { return binary.LittleEndian.AppendUint16(nil, v) }
func stowFixU32(v uint32) []byte { return binary.LittleEndian.AppendUint32(nil, v) }

func stowFixEven(v string, pad byte) []byte {
	if len(v)%2 == 1 {
		return append([]byte(v), pad)
	}
	return []byte(v)
}

// stowFixElement encodes one Explicit VR Little Endian element. length is written as
// given so a caller can pass the undefined-length sentinel.
func stowFixElement(group, element uint16, vr string, length uint32, value []byte) []byte {
	tag := slices.Concat(stowFixU16(group), stowFixU16(element))
	switch vr {
	case "OB", "OW", "SQ", "UN":
		return slices.Concat(tag, []byte(vr), []byte{0, 0}, stowFixU32(length), value)
	default:
		return slices.Concat(tag, []byte(vr), stowFixU16(uint16(length)), value)
	}
}

func stowFixUI(group, element uint16, uid string) []byte {
	return stowFixPaddedUI(group, element, uid, 0x00)
}

// stowFixPaddedUI pads an odd-length UID with pad. PS3.5 §6.2 pads UI with NUL, but
// writers that pad with a space are common.
func stowFixPaddedUI(group, element uint16, uid string, pad byte) []byte {
	v := stowFixEven(uid, pad)
	return stowFixElement(group, element, "UI", uint32(len(v)), v)
}

func stowFixItem(content []byte) []byte {
	return slices.Concat(stowFixU16(0xFFFE), stowFixU16(0xE000), stowFixU32(uint32(len(content))), content)
}

// stowFixPixelData is an encapsulated (7FE0,0010) element: a one-entry Basic Offset
// Table, two fragments of arbitrary bytes, and the Sequence Delimitation Item.
func stowFixPixelData() []byte {
	stream := slices.Concat(
		stowFixItem(stowFixU32(0)),
		stowFixItem([]byte{0xFF, 0xD8, 0xFF, 0xE0, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66}),
		stowFixItem([]byte{0x77, 0x88, 0x99, 0xAA, 0xBB, 0xCC, 0xFF, 0xD9}),
		stowFixU16(0xFFFE), stowFixU16(0xE0DD), stowFixU32(0),
	)
	return stowFixElement(0x7FE0, 0x0010, "OB", 0xFFFFFFFF, stream)
}

// stowFixCompressedFile is a synthetic Part 10 object in JPEG Baseline with
// encapsulated pixel data.
func stowFixCompressedFile() []byte { return stowFixPaddedFile(0x00, 0x00) }

// stowFixPaddedFile is stowFixCompressedFile with the odd-length SOP Class and SOP
// Instance UIDs padded with metaPad in the File Meta and with dataSetPad in the data set.
func stowFixPaddedFile(metaPad, dataSetPad byte) []byte {
	version := stowFixEven("SYNTH_TEST_1", ' ')
	group := slices.Concat(
		stowFixElement(0x0002, 0x0001, "OB", 2, []byte{0x00, 0x01}),
		stowFixPaddedUI(0x0002, 0x0002, stowFixSOPClass, metaPad),
		stowFixPaddedUI(0x0002, 0x0003, stowFixSOPInstance, metaPad),
		stowFixUI(0x0002, 0x0010, stowFixJPEG),
		stowFixUI(0x0002, 0x0012, "1.2.826.0.1.3680043.8.498.1"),
		stowFixElement(0x0002, 0x0013, "SH", uint32(len(version)), version),
	)
	dataSet := slices.Concat(
		stowFixPaddedUI(0x0008, 0x0016, stowFixSOPClass, dataSetPad),
		stowFixPaddedUI(0x0008, 0x0018, stowFixSOPInstance, dataSetPad),
		stowFixUI(0x0020, 0x000D, stowFixStudy),
		stowFixUI(0x0020, 0x000E, stowFixSeries),
		stowFixElement(0x0028, 0x0010, "US", 2, stowFixU16(2)),
		stowFixElement(0x0028, 0x0011, "US", 2, stowFixU16(2)),
		stowFixPixelData(),
	)
	return slices.Concat(
		make([]byte, 128), []byte("DICM"),
		stowFixElement(0x0002, 0x0000, "UL", 4, stowFixU32(uint32(len(group)))),
		group, dataSet,
	)
}

// stowRecorder is an origin that records the request path and each multipart part,
// then answers with an empty store response.
type stowRecorder struct {
	mu    sync.Mutex
	path  string
	parts [][]byte
}

func newStowRecorder(t *testing.T) (*stowRecorder, *Client) {
	t.Helper()
	rec := &stowRecorder{}
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		rec.path = r.URL.Path
		_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err == nil {
			mr := multipart.NewReader(r.Body, params["boundary"])
			for {
				p, err := mr.NextPart()
				if err != nil {
					break
				}
				b, _ := io.ReadAll(p)
				rec.parts = append(rec.parts, b)
			}
		}
		w.Header().Set("Content-Type", "application/dicom+json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(hs.Close)
	c, err := NewClient(hs.URL, WithHTTPClient(hs.Client()))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return rec, c
}

func (r *stowRecorder) seen() (string, [][]byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.path, r.parts
}

func partTransferSyntax(t *testing.T, part []byte) dicom.TransferSyntax {
	t.Helper()
	f, err := dicom.Read(bytes.NewReader(part))
	if err != nil {
		t.Fatalf("posted part is not a readable Part 10 object: %v", err)
	}
	return f.Meta.TransferSyntaxUID
}

func TestStoreFilesKeepsCompressedTransferSyntax(t *testing.T) {
	rec, c := newStowRecorder(t)
	original := stowFixCompressedFile()
	f, err := dicom.Read(bytes.NewReader(original))
	if err != nil {
		t.Fatalf("dicom.Read: %v", err)
	}

	if _, err := c.StoreFiles(t.Context(), f); err != nil {
		t.Fatalf("StoreFiles: %v", err)
	}
	path, parts := rec.seen()
	if path != "/studies" {
		t.Errorf("request path = %q, want /studies", path)
	}
	if len(parts) != 1 {
		t.Fatalf("origin received %d parts, want 1", len(parts))
	}
	if !bytes.Equal(parts[0], original) {
		t.Errorf("posted part differs from the file that was read (transfer syntax %s)", partTransferSyntax(t, parts[0]))
	}
}

func TestStoreFilesToStudyTargetsTheStudy(t *testing.T) {
	rec, c := newStowRecorder(t)
	f, err := dicom.Read(bytes.NewReader(stowFixCompressedFile()))
	if err != nil {
		t.Fatalf("dicom.Read: %v", err)
	}
	if _, err := c.StoreFilesToStudy(t.Context(), stowFixStudy, f); err != nil {
		t.Fatalf("StoreFilesToStudy: %v", err)
	}
	if path, _ := rec.seen(); path != "/studies/"+stowFixStudy {
		t.Errorf("request path = %q, want /studies/%s", path, stowFixStudy)
	}
}

// A caller picks the transfer syntax of an instance through File.Meta. The SOP
// identity of the File Meta is taken from the data set when the caller leaves it empty.
func TestStoreFilesEncodesEachFileInItsOwnTransferSyntax(t *testing.T) {
	rec, c := newStowRecorder(t)
	implicit := &dicom.File{
		Meta:    &dicom.FileMeta{TransferSyntaxUID: dicom.ImplicitVRLittleEndian},
		DataSet: sampleInstance("1.2.3", "1.2.3.4", "1.2.3.4.5"),
	}
	explicit := &dicom.File{DataSet: sampleInstance("1.2.3", "1.2.3.4", "1.2.3.4.6")}

	if _, err := c.StoreFiles(t.Context(), implicit, explicit); err != nil {
		t.Fatalf("StoreFiles: %v", err)
	}
	_, parts := rec.seen()
	if len(parts) != 2 {
		t.Fatalf("origin received %d parts, want 2", len(parts))
	}
	if ts := partTransferSyntax(t, parts[0]); ts != dicom.ImplicitVRLittleEndian {
		t.Errorf("first part transfer syntax = %s, want Implicit VR Little Endian", ts)
	}
	if ts := partTransferSyntax(t, parts[1]); ts != dicom.ExplicitVRLittleEndian {
		t.Errorf("second part transfer syntax = %s, want the Explicit VR Little Endian default", ts)
	}
	posted, _ := dicom.Read(bytes.NewReader(parts[0]))
	if posted.Meta.MediaStorageSOPInstanceUID != "1.2.3.4.5" {
		t.Errorf("File Meta SOP Instance UID = %q, want the data set's", posted.Meta.MediaStorageSOPInstanceUID)
	}
	if implicit.Meta.MediaStorageSOPInstanceUID != "" {
		t.Errorf("StoreFiles changed the caller's File Meta")
	}
}

// A File Meta that names a different instance than the data set is refused: the
// origin would index the object under an identity its content does not have.
func TestStoreFilesRejectsFileMetaThatDisagreesWithDataSet(t *testing.T) {
	rec, c := newStowRecorder(t)
	f, err := dicom.Read(bytes.NewReader(stowFixCompressedFile()))
	if err != nil {
		t.Fatalf("dicom.Read: %v", err)
	}
	f.DataSet.SetString(dicom.TagSOPInstanceUID, "2.25.3333333333333333333333333333333333333")

	_, err = c.StoreFiles(t.Context(), f)
	if !errors.Is(err, ErrInvalidResource) {
		t.Fatalf("StoreFiles error = %v, want ErrInvalidResource", err)
	}
	if _, parts := rec.seen(); len(parts) != 0 {
		t.Errorf("origin received %d parts after a refused file", len(parts))
	}
}

// A UID padded with a NUL on one side and a space on the other names the same instance.
// The file is stored, and its padding is sent as it was read.
func TestStoreFilesAcceptsUIDsPaddedDifferently(t *testing.T) {
	rec, c := newStowRecorder(t)
	original := stowFixPaddedFile(0x00, ' ')
	f, err := dicom.Read(bytes.NewReader(original))
	if err != nil {
		t.Fatalf("dicom.Read: %v", err)
	}

	if _, err := c.StoreFiles(t.Context(), f); err != nil {
		t.Fatalf("StoreFiles: %v", err)
	}
	_, parts := rec.seen()
	if len(parts) != 1 {
		t.Fatalf("origin received %d parts, want 1", len(parts))
	}
	if !bytes.Equal(parts[0], original) {
		t.Errorf("posted part differs from the file that was read")
	}
}

// The comparison is checked in both padding directions here because dicom.Write cannot
// yet re-emit a File Meta UID that the reader kept with a trailing space.
func TestRequireFileMetaMatchesDataSetIgnoresPadding(t *testing.T) {
	for name, pads := range map[string][2]byte{
		"space in File Meta, NUL in data set": {' ', 0x00},
		"NUL in File Meta, space in data set": {0x00, ' '},
	} {
		f, err := dicom.Read(bytes.NewReader(stowFixPaddedFile(pads[0], pads[1])))
		if err != nil {
			t.Fatalf("%s: dicom.Read: %v", name, err)
		}
		if err := requireFileMetaMatchesDataSet(f); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRequireFileMetaMatchesDataSetContract(t *testing.T) {
	ds := sampleInstance("1.2.3", "1.2.3.4", "1.2.3.4.5")
	for name, f := range map[string]*dicom.File{
		"nil file":           nil,
		"nil Meta":           {DataSet: ds},
		"nil DataSet":        {Meta: &dicom.FileMeta{MediaStorageSOPInstanceUID: "9.9"}},
		"empty File Meta":    {Meta: &dicom.FileMeta{}, DataSet: ds},
		"padding-only UIDs":  {Meta: &dicom.FileMeta{MediaStorageSOPClassUID: " ", MediaStorageSOPInstanceUID: "\x00"}, DataSet: ds},
		"only class matches": {Meta: &dicom.FileMeta{MediaStorageSOPClassUID: "1.2.840.10008.5.1.4.1.1.4"}, DataSet: ds},
	} {
		if err := requireFileMetaMatchesDataSet(f); err != nil {
			t.Errorf("%s: %v, want nil", name, err)
		}
	}
	err := requireFileMetaMatchesDataSet(&dicom.File{Meta: &dicom.FileMeta{MediaStorageSOPInstanceUID: "1.2.3.4.6"}, DataSet: ds})
	if !errors.Is(err, ErrInvalidResource) || !strings.Contains(err.Error(), "(0002,0003)") {
		t.Errorf("SOP Instance mismatch: error = %v, want ErrInvalidResource naming (0002,0003)", err)
	}
	if strings.Contains(err.Error(), "1.2.3.4") {
		t.Errorf("error %q carries a UID value", err)
	}
}

func TestStoreFilesRejectsSOPClassThatDisagreesWithDataSet(t *testing.T) {
	rec, c := newStowRecorder(t)
	f, err := dicom.Read(bytes.NewReader(stowFixCompressedFile()))
	if err != nil {
		t.Fatalf("dicom.Read: %v", err)
	}
	const otherClass = "1.2.840.10008.5.1.4.1.1.4"
	f.DataSet.SetString(dicom.TagSOPClassUID, otherClass)

	_, err = c.StoreFiles(t.Context(), f)
	if !errors.Is(err, ErrInvalidResource) {
		t.Fatalf("StoreFiles error = %v, want ErrInvalidResource", err)
	}
	if !strings.Contains(err.Error(), "(0002,0002)") {
		t.Errorf("error %q does not name the File Meta SOP Class UID tag", err)
	}
	if strings.Contains(err.Error(), otherClass) || strings.Contains(err.Error(), stowFixSOPClass) {
		t.Errorf("error %q carries a UID value", err)
	}
	if _, parts := rec.seen(); len(parts) != 0 {
		t.Errorf("origin received %d parts after a refused file", len(parts))
	}
}

// A file that declares an encapsulated transfer syntax but carries native pixel data
// would reach the origin as a compressed object holding uncompressed pixels.
func TestStoreFilesRejectsNativePixelDataUnderEncapsulatedSyntax(t *testing.T) {
	rec, c := newStowRecorder(t)
	ds := sampleInstance("1.2.3", "1.2.3.4", "1.2.3.4.5")
	ds.Set(dicom.Element{Tag: dicom.TagPixelData, VR: dicom.VROW, Value: dicom.NewBytes(dicom.VROW, make([]byte, 8))})
	f := &dicom.File{Meta: &dicom.FileMeta{TransferSyntaxUID: dicom.JPEGBaseline8Bit}, DataSet: ds}

	_, err := c.StoreFiles(t.Context(), f)
	if !errors.Is(err, ErrInvalidResource) {
		t.Fatalf("StoreFiles error = %v, want ErrInvalidResource", err)
	}
	if _, parts := rec.seen(); len(parts) != 0 {
		t.Errorf("origin received %d parts after a refused file", len(parts))
	}
}

// An instance with no pixel data, such as a structured report, may be stored under any
// transfer syntax.
func TestStoreFilesAcceptsNoPixelDataUnderEncapsulatedSyntax(t *testing.T) {
	rec, c := newStowRecorder(t)
	f := &dicom.File{
		Meta:    &dicom.FileMeta{TransferSyntaxUID: dicom.JPEGBaseline8Bit},
		DataSet: sampleInstance("1.2.3", "1.2.3.4", "1.2.3.4.5"),
	}

	if _, err := c.StoreFiles(t.Context(), f); err != nil {
		t.Fatalf("StoreFiles: %v", err)
	}
	_, parts := rec.seen()
	if len(parts) != 1 {
		t.Fatalf("origin received %d parts, want 1", len(parts))
	}
	if ts := partTransferSyntax(t, parts[0]); ts != dicom.JPEGBaseline8Bit {
		t.Errorf("posted transfer syntax = %s, want JPEG Baseline", ts)
	}
}

func TestStoreVariantsNameThemselvesWhenGivenNothing(t *testing.T) {
	_, c := newStowRecorder(t)
	if _, err := c.Store(t.Context()); err == nil || err.Error() != "dicomweb: Store requires at least one instance" {
		t.Errorf("Store() error = %v, want the unchanged Store message", err)
	}
	if _, err := c.StoreFiles(t.Context()); err == nil || !strings.Contains(err.Error(), "StoreFiles requires at least one file") {
		t.Errorf("StoreFiles() error = %v, want it to name StoreFiles", err)
	}
	if _, err := c.StoreEncoded(t.Context()); err == nil || !strings.Contains(err.Error(), "StoreEncoded requires at least one object") {
		t.Errorf("StoreEncoded() error = %v, want it to name StoreEncoded", err)
	}
}

func TestStoreFilesRejectsNilFile(t *testing.T) {
	_, c := newStowRecorder(t)
	if _, err := c.StoreFiles(t.Context(), nil); !errors.Is(err, ErrInvalidResource) {
		t.Fatalf("StoreFiles(nil) error = %v, want ErrInvalidResource", err)
	}
	if _, err := c.StoreFiles(t.Context()); err == nil {
		t.Fatal("StoreFiles with no file returned nil error")
	}
}

func TestStoreEncodedPostsBytesVerbatim(t *testing.T) {
	rec, c := newStowRecorder(t)
	original := stowFixCompressedFile()

	if _, err := c.StoreEncodedToStudy(t.Context(), stowFixStudy, original); err != nil {
		t.Fatalf("StoreEncodedToStudy: %v", err)
	}
	path, parts := rec.seen()
	if path != "/studies/"+stowFixStudy {
		t.Errorf("request path = %q, want /studies/%s", path, stowFixStudy)
	}
	if len(parts) != 1 || !bytes.Equal(parts[0], original) {
		t.Errorf("origin did not receive the object byte for byte")
	}
}

func TestStoreEncodedRejectsBytesThatAreNotPart10(t *testing.T) {
	rec, c := newStowRecorder(t)
	for name, object := range map[string][]byte{
		"empty":            nil,
		"short":            []byte("DICM"),
		"no DICM prefix":   make([]byte, 256),
		"bare data set":    stowFixCompressedFile()[132:],
		"prefix misplaced": append([]byte("DICM"), make([]byte, 200)...),
	} {
		if _, err := c.StoreEncoded(t.Context(), object); !errors.Is(err, ErrInvalidResource) {
			t.Errorf("%s: StoreEncoded error = %v, want ErrInvalidResource", name, err)
		}
	}
	if _, err := c.StoreEncoded(t.Context()); err == nil {
		t.Error("StoreEncoded with no object returned nil error")
	}
	if _, parts := rec.seen(); len(parts) != 0 {
		t.Errorf("origin received %d parts after refused objects", len(parts))
	}
}
