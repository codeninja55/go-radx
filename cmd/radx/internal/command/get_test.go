package command

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"iter"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/codeninja55/go-radx/cmd/radx/internal/exitcode"
	"github.com/codeninja55/go-radx/dicom"
	"github.com/codeninja55/go-radx/dimse"
	"github.com/codeninja55/go-radx/dimse/pdu"
)

// gettingHandler yields a fixed list of matched instances (each as a Pending with the instance
// dataset) then a terminal Success, so a C-GET test asserts the runtime C-STOREs each matched
// instance back to the requestor's sink.
type gettingHandler struct {
	instances []*dicom.DataSet
}

func (h *gettingHandler) Get(_ context.Context, _ *dicom.DataSet, _ dimse.QueryLevel, _ dimse.OpInfo) iter.Seq2[dimse.Status, *dicom.DataSet] {
	return func(yield func(dimse.Status, *dicom.DataSet) bool) {
		for _, ds := range h.instances {
			if !yield(dimse.StatusGetPending, ds) {
				return
			}
		}
		yield(dimse.StatusGetSuccess, nil)
	}
}

// storageRolesFromContexts grants the Storage SCP role for every Storage class in the validated
// preset, derived from StorageContexts so the test never duplicates the class list.
func storageRolesFromContexts() []dicom.SOPClassUID {
	contexts := dimse.StorageContexts()
	classes := make([]dicom.SOPClassUID, 0, len(contexts))
	for _, pc := range contexts {
		classes = append(classes, pc.AbstractSyntax)
	}
	return classes
}

func startGetServer(t *testing.T, supported []dimse.PresentationContext, handler any) *associationRelay {
	t.Helper()
	ae, err := dimse.NewAE(dimse.AETitle("RADX-SCP"))
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	srv := dimse.NewServer(ae, supported, handler,
		dimse.WithGetStorageRoles(storageRolesFromContexts()...))

	served := make(chan error, 1)
	go func() { served <- srv.ListenAndServe(context.Background(), "127.0.0.1:0") }()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && srv.Addr() == nil {
		time.Sleep(time.Millisecond)
	}
	if srv.Addr() == nil {
		t.Fatal("get SCP did not bind within the deadline")
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		<-served
	})
	relay := &associationRelay{}
	relay.listen(t, srv.Addr().String())
	return relay
}

// getInstance builds a synthetic MR instance the C-GET SCP yields and the SCU writes to disk.
func getInstance(sopInstanceUID string) *dicom.DataSet {
	ds := dicom.NewDataSet()
	ds.SetString(dicom.TagSOPClassUID, "1.2.840.10008.5.1.4.1.1.4") // MR Image Storage
	ds.SetString(dicom.TagSOPInstanceUID, sopInstanceUID)
	ds.SetString(dicom.TagStudyInstanceUID, "1.2.3.4.300.1")
	ds.SetString(dicom.TagSeriesInstanceUID, "1.2.3.4.300.2")
	return ds
}

// TestGetRetrievesToDir is the C-GET golden: two instances are retrieved over the same association
// and written into --output-dir, the result reports a success terminal status and stored count,
// and the command exits 0.
func TestGetRetrievesToDir(t *testing.T) {
	instances := []*dicom.DataSet{getInstance("1.2.3.4.300.10"), getInstance("1.2.3.4.300.11")}
	peer := startGetServer(t, dimse.QueryRetrieveWithStorageContexts(), &gettingHandler{instances: instances})
	outDir := filepath.Join(t.TempDir(), "received")

	stdout, stderr, code := runRadx(t, "get", "--format", "json",
		"--host", "127.0.0.1", "--port", strconv.Itoa(peer.port), "--called-ae", "RADX-SCP",
		"--level", "SERIES", "--output-dir", outDir,
		"--match", "StudyInstanceUID=1.2.3.4.300.1", "--match", "SeriesInstanceUID=1.2.3.4.300.2")
	if code != exitcode.Success {
		t.Fatalf("get exit = %d, want %d\nstdout=%q\nstderr=%q", code, exitcode.Success, stdout, stderr)
	}

	var got retrieveResult
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("stdout is not valid JSON: %v\nstdout=%q", err, stdout)
	}
	if got.Status != "success" {
		t.Errorf("status = %q, want success", got.Status)
	}
	if got.Stored != 2 {
		t.Errorf("stored = %d, want 2", got.Stored)
	}
	assertGetProposal(t, peer, dimse.QueryRetrieveWithStorageContexts())

	// The two instances must be on disk in the Study/Series/SOP layout.
	for _, uid := range []string{"1.2.3.4.300.10", "1.2.3.4.300.11"} {
		p := filepath.Join(outDir, "1.2.3.4.300.1", "1.2.3.4.300.2", uid+".dcm")
		if _, err := os.Stat(p); err != nil {
			t.Errorf("expected retrieved file %s on disk: %v", p, err)
		}
	}
}

func assertGetProposal(t *testing.T, peer *associationRelay, want []dimse.PresentationContext, syntaxes ...dicom.TransferSyntax) {
	t.Helper()
	classes := storageRolesFromContexts()
	for _, syntax := range syntaxes {
		for _, class := range classes {
			want = append(want, dimse.NewPresentationContext(uint8(2*len(want)+1), class, syntax))
		}
	}
	roles := peer.assertProposals(t, want)
	var wantRoles []pdu.RoleSelection
	for _, class := range classes {
		wantRoles = append(wantRoles, pdu.RoleSelection{SOPClassUID: string(class), SCURole: true, SCPRole: true})
	}
	if !slices.Equal(roles, wantRoles) {
		t.Errorf("expected one Storage SCU/SCP role selection per class, got %+v", roles)
	}
}

func TestGetTransferSyntaxProposals(t *testing.T) {
	for _, tt := range []struct {
		name   string
		values []string
		want   []dicom.TransferSyntax
	}{
		{"single UID", []string{string(dicom.JPEGLSLossless)}, []dicom.TransferSyntax{dicom.JPEGLSLossless}},
		{"duplicate", []string{"JPEG2000Lossless", "JPEG2000Lossless"}, []dicom.TransferSyntax{dicom.JPEG2000Lossless}},
		{"implicit lossless JPEG default", []string{"JPEGLossless", string(dicom.JPEGLossless)},
			[]dicom.TransferSyntax{dicom.JPEGLossless, dicom.JPEGLosslessSV1}},
		{"explicit lossless JPEG default", []string{"JPEGLossless", "JPEGLosslessSV1"},
			[]dicom.TransferSyntax{dicom.JPEGLossless, dicom.JPEGLosslessSV1}},
		{"at capacity with alias", []string{"JPEGLSLossless", "JPEG2000Lossless", string(dicom.JPEGLSLossless)},
			[]dicom.TransferSyntax{dicom.JPEGLSLossless, dicom.JPEG2000Lossless}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			peer := startGetServer(t, dimse.QueryRetrieveWithStorageContexts(), &gettingHandler{})
			args := []string{"get", "--host", "127.0.0.1", "--port", strconv.Itoa(peer.port),
				"--called-ae", "RADX-SCP", "--output-dir", t.TempDir()}
			for _, v := range tt.values {
				args = append(args, "--transfer-syntax", v)
			}
			if _, stderr, code := runRadx(t, args...); code != exitcode.Success {
				t.Fatalf("get exit = %d, stderr = %q", code, stderr)
			}
			assertGetProposal(t, peer, dimse.QueryRetrieveWithStorageContexts(), tt.want...)
		})
	}
}

func TestGetLosslessJPEGDefaultAtCapacity(t *testing.T) {
	peer := startGetServer(t, dimse.QueryRetrieveWithStorageContexts(), &gettingHandler{})
	_, stderr, code := runRadx(t, "get", "--host", "127.0.0.1", "--port", strconv.Itoa(peer.port),
		"--called-ae", "RADX-SCP", "--output-dir", t.TempDir(),
		"--transfer-syntax", "JPEGLossless", "--transfer-syntax", "JPEGLSLossless")
	if code != exitcode.Success {
		t.Fatalf("get exit = %d, stderr = %q", code, stderr)
	}
	want := dimse.QueryRetrieveWithStorageContexts()
	classes := storageRolesFromContexts()
	for i, pc := range want {
		if slices.Contains(classes, pc.AbstractSyntax) {
			want[i].TransferSyntaxes = append(pc.TransferSyntaxes, dicom.JPEGLosslessSV1)
		}
	}
	assertGetProposal(t, peer, want, dicom.JPEGLossless, dicom.JPEGLSLossless)
}

func TestGetInvalidTransferSyntaxBeforeDial(t *testing.T) {
	peer := startGetServer(t, dimse.QueryRetrieveWithStorageContexts(), &gettingHandler{})
	for _, tt := range []struct {
		name   string
		values []string
		want   string
	}{
		{"empty", []string{""}, "encapsulated"},
		{"comma separated", []string{"JPEG2000Lossless,JPEGLSLossless"}, "encapsulated"},
		{"unknown keyword", []string{"JPEG2000Lossless", "bogus"}, "bogus"},
		{"malformed UID", []string{"1..2"}, "1..2"},
		{"unknown UID", []string{"1.2.3.4"}, "1.2.3.4"},
		{"native", []string{"ExplicitVRLittleEndian"}, "encapsulated"},
		{"deflated", []string{string(dicom.DeflatedExplicitVRLittleEndian)}, "encapsulated"},
		{"over capacity", []string{"JPEG2000Lossless", "JPEGLSLossless", "RLELossless"},
			"150 presentation contexts exceed the limit of 128 (at most 2 distinct syntaxes)"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			outDir := filepath.Join(t.TempDir(), "received")
			args := []string{"get", "--host", "127.0.0.1", "--port", strconv.Itoa(peer.port), "--output-dir", outDir}
			for _, v := range tt.values {
				args = append(args, "--transfer-syntax="+v)
			}
			_, stderr, code := runRadx(t, args...)
			if code != exitcode.UsageError || !strings.Contains(stderr, "--transfer-syntax") || !strings.Contains(stderr, tt.want) {
				t.Errorf("get exit = %d, stderr = %q, want usage error containing %q", code, stderr, tt.want)
			}
			if _, err := os.Stat(outDir); !errors.Is(err, os.ErrNotExist) || peer.connections.Load() != 0 {
				t.Error("invalid request created the output directory or connected to the peer")
			}
		})
	}
}

type getFiles []*dicom.File

func (files getFiles) GetFile(context.Context, *dicom.DataSet, dimse.QueryLevel, dimse.OpInfo) iter.Seq2[dimse.Status, *dicom.File] {
	return func(yield func(dimse.Status, *dicom.File) bool) {
		for _, file := range files {
			if !yield(dimse.StatusGetPending, file) {
				return
			}
		}
	}
}

func TestGetPreservesCompressedFiles(t *testing.T) {
	_, jp2k := readStoreCLIFixture(t, "MR_small_jp2klossless.dcm", dicom.JPEG2000Lossless)
	_, jls := readStoreCLIFixture(t, "MR_small_jpeg_ls_lossless.dcm", dicom.JPEGLSLossless)
	files := getFiles{jp2k, jls}
	supported := dimse.QueryRetrieveWithStorageContexts()
	for i, pc := range supported {
		if pc.AbstractSyntax == jp2k.Meta.MediaStorageSOPClassUID {
			supported[i].TransferSyntaxes = append(pc.TransferSyntaxes, dicom.JPEG2000Lossless, dicom.JPEGLSLossless)
		}
	}
	checkGetFiles(t, supported, files, "JPEG2000Lossless", "JPEGLSLossless")
}

func TestGetLosslessJPEGAndNative(t *testing.T) {
	_, sv1 := readStoreCLIFixture(t, "JPGLosslessP14SV1_1s_1f_8b.dcm", dicom.JPEGLosslessSV1)
	native, err := dicom.ReadFile(writeUncompressedPixelDICOM(t, t.TempDir(), "1.2.3.4.5.3"))
	if err != nil {
		t.Fatal(err)
	}
	// Both instances must compete for the same Storage SOP Class.
	native.Meta.MediaStorageSOPClassUID = sv1.Meta.MediaStorageSOPClassUID
	native.DataSet.SetString(dicom.TagSOPClassUID, string(sv1.Meta.MediaStorageSOPClassUID))
	native.DataSet.SetString(dicom.TagModality, "US")

	for _, tt := range []struct {
		name      string
		preferred []dicom.TransferSyntax
	}{
		{"SV1 first", []dicom.TransferSyntax{dicom.JPEGLosslessSV1, dicom.ExplicitVRLittleEndian}},
		{"native first", []dicom.TransferSyntax{dicom.ExplicitVRLittleEndian, dicom.JPEGLosslessSV1}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			supported := dimse.QueryRetrieveWithStorageContexts()
			for i, pc := range supported {
				if pc.AbstractSyntax == sv1.Meta.MediaStorageSOPClassUID {
					supported[i].TransferSyntaxes = append(tt.preferred, dicom.ImplicitVRLittleEndian)
				}
			}
			checkGetFiles(t, supported, getFiles{native, sv1}, "JPEGLossless")
		})
	}
}

func checkGetFiles(t *testing.T, supported []dimse.PresentationContext, files getFiles, syntaxes ...string) {
	t.Helper()
	peer := startGetServer(t, supported, files)
	outDir := t.TempDir()
	args := []string{"get", "--host", "127.0.0.1", "--port", strconv.Itoa(peer.port),
		"--called-ae", "RADX-SCP", "--format", "json", "--output-dir", outDir}
	for _, syntax := range syntaxes {
		args = append(args, "--transfer-syntax", syntax)
	}
	stdout, stderr, code := runRadx(t, args...)
	if code != exitcode.Success {
		t.Fatalf("get exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	var result retrieveResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.Status != "success" || int(result.Completed) != len(files) || result.Stored != len(files) || result.Failed != 0 || result.Warning != 0 {
		t.Fatalf("expected %d successful retrievals, got %+v", len(files), result)
	}
	checkReceivedFiles(t, outDir, files)
}

func checkReceivedFiles(t *testing.T, outDir string, files []*dicom.File) {
	t.Helper()
	for _, file := range files {
		study, _ := file.DataSet.GetString(dicom.TagStudyInstanceUID)
		series, _ := file.DataSet.GetString(dicom.TagSeriesInstanceUID)
		instance, _ := file.DataSet.GetString(dicom.TagSOPInstanceUID)
		path := filepath.Join(outDir, study, series, instance+".dcm")
		got, err := dicom.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if uid, _ := got.DataSet.GetString(dicom.TagSOPInstanceUID); uid != instance {
			t.Fatal("retrieved the wrong instance")
		}
		if got.Meta.TransferSyntaxUID != file.Meta.TransferSyntaxUID {
			t.Fatalf("saved syntax = %s, want %s", got.Meta.TransferSyntaxUID, file.Meta.TransferSyntaxUID)
		}
		if !file.Meta.TransferSyntaxUID.IsEncapsulated() {
			if !bytes.Equal(decodedPixels(t, path), transcodeFixturePixels()) {
				t.Error("native pixel bytes changed")
			}
		} else if !bytes.Equal(getFragmentItems(t, got), getFragmentItems(t, file)) {
			t.Errorf("%s fragment boundaries or pixel bytes changed", file.Meta.TransferSyntaxUID)
		}
	}
}

// Keep the fragment item headers so a different split of the same bytes fails.
// A peer may regenerate the Basic Offset Table.
func getFragmentItems(t *testing.T, file *dicom.File) []byte {
	t.Helper()
	data := encodeStoreCLIPixels(t, file.DataSet, file.Meta.TransferSyntaxUID)
	const elementHeader, itemHeader = 12, 8
	if len(data) < elementHeader+2*itemHeader {
		t.Fatal("truncated encapsulated Pixel Data")
	}
	items := data[elementHeader : len(data)-itemHeader]
	start := itemHeader + uint64(binary.LittleEndian.Uint32(items[4:8]))
	if start+itemHeader >= uint64(len(items)) {
		t.Fatal("missing pixel fragments")
	}
	return items[start:]
}
