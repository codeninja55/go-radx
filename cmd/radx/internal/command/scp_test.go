package command

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/codeninja55/go-radx/cmd/radx/internal/cli"
	"github.com/codeninja55/go-radx/cmd/radx/internal/exitcode"
	"github.com/codeninja55/go-radx/dicom"
	"github.com/codeninja55/go-radx/dimse"
)

func TestSCPPresentationContexts(t *testing.T) {
	compressed := []dicom.TransferSyntax{
		dicom.RLELossless, dicom.JPEGBaseline8Bit, dicom.JPEGExtended12Bit,
		dicom.JPEGLossless, dicom.JPEGLosslessSV1, dicom.JPEGLSLossless, dicom.JPEGLSNearLossless,
		dicom.JPEG2000Lossless, dicom.JPEG2000, dicom.HTJ2KLossless, dicom.HTJ2KLosslessRPCL, dicom.HTJ2K,
	}
	slices.Sort(compressed)
	for _, tt := range []struct {
		name   string
		values []string
		want   []dicom.TransferSyntax
	}{
		{"default", nil, compressed},
		{"disabled", []string{"none"}, nil},
		{"ordered subset", []string{"JPEG2000Lossless", string(dicom.JPEGLSLossless), string(dicom.JPEG2000Lossless), "RLELossless"},
			[]dicom.TransferSyntax{dicom.JPEG2000Lossless, dicom.JPEGLSLossless, dicom.RLELossless}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := scpPresentationContexts(tt.values)
			if err != nil {
				t.Fatal(err)
			}
			want := dimse.StorageContexts()
			for i := range want {
				want[i].TransferSyntaxes = append(want[i].TransferSyntaxes, tt.want...)
			}
			want = append(want, dimse.VerificationContexts()...)
			if len(got) != len(want) {
				t.Fatalf("got %d contexts, want %d", len(got), len(want))
			}
			for i := range want {
				if !reflect.DeepEqual(got[i], want[i]) {
					t.Fatalf("context %d = %v, want %v", i, got[i], want[i])
				}
			}
		})
	}
}

func TestSCPInvalidTransferSyntaxBeforeBind(t *testing.T) {
	for _, values := range [][]string{
		{""}, {"JPEG2000Lossless,JPEGLSLossless"}, {"bogus"}, {"1..2"}, {"1.2.3.4"},
		{"ExplicitVRLittleEndian"}, {string(dicom.DeflatedExplicitVRLittleEndian)},
		{"none", "JPEG2000Lossless"}, {"RLELossless", "none"},
	} {
		t.Run(strings.Join(values, "+"), func(t *testing.T) {
			outDir := filepath.Join(t.TempDir(), "received")
			// An invalid port prevents a regression from starting a long-lived listener.
			args := []string{"scp", "--port", "65536", "--output-dir", outDir}
			for _, value := range values {
				args = append(args, "--transfer-syntax="+value)
			}
			_, stderr, code := runRadx(t, args...)
			if code != exitcode.UsageError || !strings.Contains(stderr, "--transfer-syntax") {
				t.Errorf("scp exit = %d, stderr = %q, want transfer syntax usage error", code, stderr)
			}
			if _, err := os.Stat(outDir); !errors.Is(err, os.ErrNotExist) {
				t.Error("invalid request created the output directory")
			}
		})
	}
}

func startSCP(t *testing.T, syntaxes ...string) scpStartedResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	reader, writer := io.Pipe()
	cmd := ScpCmd{
		Bind: "127.0.0.1", AET: "RADX-SCP", OutputDir: t.TempDir(), AcceptEcho: true,
		MaxPDU: 16382, MaxConns: 10, TransferSyntaxes: syntaxes,
	}
	done := make(chan error, 1)
	go func() {
		err := cmd.Run(&RunContext{Ctx: ctx, Out: &cli.Output{Machine: writer, Format: cli.FormatJSON}})
		_ = writer.CloseWithError(err)
		done <- err
	}()
	t.Cleanup(func() {
		cancel()
		_ = reader.Close()
		if err := <-done; err != nil {
			t.Errorf("scp: %v", err)
		}
	})
	var started scpStartedResult
	if err := json.NewDecoder(reader).Decode(&started); err != nil {
		t.Fatal(err)
	}
	return started
}

func TestSCPPreservesCompressedFiles(t *testing.T) {
	scp := startSCP(t)
	jp2kPath, jp2k := readStoreCLIFixture(t, "MR_small_jp2klossless.dcm", dicom.JPEG2000Lossless)
	jlsPath, jls := readStoreCLIFixture(t, "MR_small_jpeg_ls_lossless.dcm", dicom.JPEGLSLossless)
	stdout, stderr, code := runRadx(t, "store", "--host", scp.Bind, "--port", strconv.Itoa(scp.Port),
		"--called-ae", scp.AET, "--format", "json", "--workers", "1", jp2kPath, jlsPath)
	assertStoreCLIResult(t, stdout, stderr, code, exitcode.Success, "success", "success")
	checkReceivedFiles(t, scp.Output, []*dicom.File{jp2k, jls})
}

func associateSCP(t *testing.T, ctx context.Context, scp scpStartedResult, proposed []dimse.PresentationContext) *dimse.Association {
	t.Helper()
	scu, err := dimse.NewAE("RADX-SCU")
	if err != nil {
		t.Fatal(err)
	}
	assoc, err := scu.Associate(ctx, hostPort(scp.Bind, scp.Port), dimse.AETitle(scp.AET), proposed)
	if err != nil {
		t.Fatal(err)
	}
	return assoc
}

func TestSCPPreservesCompressedIcon(t *testing.T) {
	scp := startSCP(t)
	const ts = dicom.JPEG2000Lossless
	_, file := readStoreCLIFixture(t, "MR_small_jp2klossless.dcm", ts)
	icon := dicom.NewDataSet()
	pixel, _ := file.DataSet.Get(dicom.TagPixelData)
	icon.Set(pixel)
	file.DataSet.Set(dicom.Element{
		Tag: dicom.TagIconImageSequence, VR: dicom.VRSQ, Value: dicom.NewSequenceValue(dicom.NewSequence(icon)),
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	assoc := associateSCP(t, ctx, scp, []dimse.PresentationContext{storeFixtureContext(file)})
	defer func() { _ = assoc.Release(ctx) }()
	status, err := assoc.Store(ctx, file.DataSet, dimse.WithStoreTransferSyntax(ts))
	if err != nil || !status.IsSuccess() {
		t.Fatalf("store with compressed icon returned %s, err = %v", status, err)
	}
	dest, err := receivedInstancePath(scp.Output, file.DataSet)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := dicom.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	icons, ok := stored.DataSet.GetSequence(dicom.TagIconImageSequence)
	if !ok || icons.Len() != 1 {
		t.Fatal("expected one stored icon")
	}
	for item := range icons.Items() {
		if !bytes.Equal(encodeStoreCLIPixels(t, item.DataSet, ts), encodeStoreCLIPixels(t, icon, ts)) {
			t.Error("compressed icon fragments changed")
		}
	}
}

func TestSCPRejectsCompressedResend(t *testing.T) {
	scp := startSCP(t)
	source, file := readStoreCLIFixture(t, "MR_small_jp2klossless.dcm", dicom.JPEG2000Lossless)
	dest, err := receivedInstancePath(scp.Output, file.DataSet)
	if err != nil {
		t.Fatal(err)
	}
	// Seed a native instance with the same UIDs as the compressed file on disk.
	file.DataSet.Delete(dicom.TagPixelData)
	if err := file.DataSet.WriteFile(dest, dicom.ExplicitVRLittleEndian); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}

	stdout, stderr, code := runRadx(t, "store", "--host", scp.Bind, "--port", strconv.Itoa(scp.Port),
		"--called-ae", scp.AET, "--format", "json", source)
	results := assertStoreCLIResult(t, stdout, stderr, code, exitcode.NetworkError, "failure")
	if want := dimse.StatusStoreOutOfResources; results[0].DIMSEStatus != want.String() {
		t.Errorf("resend status = %q, want %s", results[0].DIMSEStatus, want)
	}
	after, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("compressed resend replaced the stored instance")
	}
}

func TestSCPHandlerConcurrentDuplicate(t *testing.T) {
	h := &scpHandler{root: t.TempDir(), log: zap.NewNop()}
	const uid = "1.2.3.4.400.10"
	statuses := make(chan dimse.Status, 2)
	for range 2 {
		go func() {
			statuses <- h.Store(t.Context(), getInstance(uid), dimse.OpInfo{TransferSyntax: dicom.ExplicitVRLittleEndian})
		}()
	}
	codes := []uint16{(<-statuses).Code, (<-statuses).Code}
	slices.Sort(codes)
	if !slices.Equal(codes, []uint16{0, dimse.StatusStoreOutOfResources.Code}) || h.received.Load() != 1 {
		t.Errorf("store codes = %x, received = %d, want one success and one duplicate", codes, h.received.Load())
	}
	dir := filepath.Join(h.root, "1.2.3.4.300.1", "1.2.3.4.300.2")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != uid+".dcm" {
		t.Fatalf("expected only the stored instance, got %v, err = %v", entries, err)
	}
}

func TestSCPHandlerFailedWriteAllowsRetry(t *testing.T) {
	h := &scpHandler{root: t.TempDir(), log: zap.NewNop()}
	ds := getInstance("1.2.3.4.400.10")
	if status := h.Store(t.Context(), ds, dimse.OpInfo{TransferSyntax: "1.2.3"}); !status.IsFailure() {
		t.Fatalf("invalid transfer syntax returned %s", status)
	}
	dir := filepath.Join(h.root, "1.2.3.4.300.1", "1.2.3.4.300.2")
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("expected empty series directory, got %v, err = %v", entries, err)
	}
	if status := h.Store(t.Context(), ds, dimse.OpInfo{}); !status.IsSuccess() || h.received.Load() != 1 {
		t.Errorf("retry status = %s, received = %d, want one success", status, h.received.Load())
	}
}

func TestSCPNegotiatesStoragePreference(t *testing.T) {
	scp := startSCP(t, "JPEG2000Lossless", "JPEGLSLossless")
	class := dimse.StorageContexts()[0].AbstractSyntax
	proposed := []dimse.PresentationContext{
		dimse.NewPresentationContext(1, class, dicom.JPEGLSLossless, dicom.JPEG2000Lossless),
		dimse.NewPresentationContext(3, class, dicom.JPEG2000Lossless, dicom.ExplicitVRLittleEndian),
		dimse.NewPresentationContext(5, class, dicom.RLELossless),
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	assoc := associateSCP(t, ctx, scp, proposed)
	defer func() { _ = assoc.Release(ctx) }()
	want := []dimse.PresentationContext{
		dimse.NewPresentationContext(1, class, dicom.JPEG2000Lossless),
		dimse.NewPresentationContext(3, class, dicom.ExplicitVRLittleEndian),
	}
	got := assoc.AcceptedContexts()
	if len(got) != len(proposed) || !reflect.DeepEqual(got[:2], want) ||
		got[2].ID != 5 || got[2].Result != dimse.ContextTransferSyntaxesNotSupported {
		t.Errorf("negotiated contexts = %v, want %v and RLE refused", got, want)
	}
}

// TestSCPHandlerStoresObject confirms the SCP handler writes a received object to disk in the
// Study/Series/SOP layout and reports a store-success status, and that a write actually lands (the
// honest-failure rule: success is reported only after the object is persisted).
func TestSCPHandlerStoresObject(t *testing.T) {
	root := t.TempDir()
	h := &scpHandler{root: root, acceptEcho: true, log: zap.NewNop()}

	ds := getInstance("1.2.3.4.400.10")
	status := h.Store(context.Background(), ds, dimse.OpInfo{TransferSyntax: dicom.ExplicitVRLittleEndian})
	if !status.IsSuccess() {
		t.Fatalf("Store status = %s, want success", status)
	}
	if h.received.Load() != 1 {
		t.Errorf("received count = %d, want 1", h.received.Load())
	}
	p := filepath.Join(root, "1.2.3.4.300.1", "1.2.3.4.300.2", "1.2.3.4.400.10.dcm")
	if _, err := os.Stat(p); err != nil {
		t.Errorf("expected stored object at %s: %v", p, err)
	}
}

// TestSCPHandlerRejectsTraversalUID confirms a sender-controlled UID carrying a path separator is
// rejected (a processing-failure status) and writes nothing, so a malformed identifier cannot
// escape the output directory (RADX-016).
func TestSCPHandlerRejectsTraversalUID(t *testing.T) {
	root := t.TempDir()
	h := &scpHandler{root: root, acceptEcho: true, log: zap.NewNop()}

	ds := dicom.NewDataSet()
	ds.SetString(dicom.TagSOPClassUID, "1.2.840.10008.5.1.4.1.1.4")
	ds.SetString(dicom.TagSOPInstanceUID, "1.2.3.4.400.20")
	ds.SetString(dicom.TagStudyInstanceUID, "../escape")
	ds.SetString(dicom.TagSeriesInstanceUID, "1.2.3.4.400.2")

	status := h.Store(context.Background(), ds, dimse.OpInfo{TransferSyntax: dicom.ExplicitVRLittleEndian})
	if status.IsSuccess() {
		t.Fatalf("Store of a traversal UID reported success; want a failure status")
	}
	if h.received.Load() != 0 {
		t.Errorf("received count = %d, want 0 (nothing should be written)", h.received.Load())
	}
	// No file should have escaped the root.
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "escape")); !os.IsNotExist(err) {
		t.Errorf("a traversal file may have been written outside the root")
	}
}

// TestSCPHandlerEchoRefusedWhenDisabled confirms --accept-echo off makes the handler refuse a
// C-ECHO with an explicit SOP-class-not-supported status rather than a silent accept.
func TestSCPHandlerEchoRefusedWhenDisabled(t *testing.T) {
	h := &scpHandler{acceptEcho: false, log: zap.NewNop()}
	if status := h.Echo(context.Background(), dimse.OpInfo{}); status.IsSuccess() {
		t.Errorf("Echo with --accept-echo off = %s, want a non-success refusal", status)
	}
	on := &scpHandler{acceptEcho: true, log: zap.NewNop()}
	if status := on.Echo(context.Background(), dimse.OpInfo{}); !status.IsSuccess() {
		t.Errorf("Echo with --accept-echo on = %s, want success", status)
	}
}

// TestIsLoopbackBind confirms the loopback-bind detection that drives the non-loopback opt-in
// warning: loopback addresses and localhost are loopback; a wildcard or routable address is not.
func TestIsLoopbackBind(t *testing.T) {
	for bind, want := range map[string]bool{
		"127.0.0.1": true,
		"::1":       true,
		"localhost": true,
		"":          true,
		"0.0.0.0":   false,
		"10.0.0.5":  false,
	} {
		if got := isLoopbackBind(bind); got != want {
			t.Errorf("isLoopbackBind(%q) = %v, want %v", bind, got, want)
		}
	}
}
