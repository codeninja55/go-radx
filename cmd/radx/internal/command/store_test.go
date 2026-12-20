package command

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codeninja55/go-radx/cmd/radx/internal/exitcode"
	"github.com/codeninja55/go-radx/dicom"
	"github.com/codeninja55/go-radx/dimse"
	"github.com/codeninja55/go-radx/dimse/pdu"
)

// captureStoreHandler is an in-process Storage SCP that records the SOP Instance UIDs it receives
// and answers each C-STORE with a status keyed by a fail predicate, so a test can force a single
// transfer to fail and assert the batch exits non-zero.
type captureStoreHandler struct {
	failInstance string
}

func (h *captureStoreHandler) Store(_ context.Context, ds *dicom.DataSet, _ dimse.OpInfo) dimse.Status {
	instance, _ := ds.GetString(dicom.TagSOPInstanceUID)
	if h.failInstance != "" && instance == h.failInstance {
		// 0xA700 Out of Resources: a Failure-category C-STORE status the SCU must not read as success.
		return dimse.NewStatus(0xA700, dimse.ServiceClassStorage)
	}
	return dimse.StatusStoreSuccess
}

// startStorageServer runs a Storage SCP on loopback and returns its host and port. The handler's
// failInstance forces that one instance to a failure status.
func startStorageServer(t *testing.T, failInstance string) (host string, port int) {
	t.Helper()
	ae, err := dimse.NewAE(dimse.AETitle("RADX-SCP"))
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	srv := dimse.NewServer(ae, dimse.StorageContexts(), &captureStoreHandler{failInstance: failInstance})

	served := make(chan error, 1)
	go func() { served <- srv.ListenAndServe(context.Background(), "127.0.0.1:0") }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && srv.Addr() == nil {
		time.Sleep(time.Millisecond)
	}
	if srv.Addr() == nil {
		t.Fatal("storage SCP did not bind within the deadline")
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		<-served
	})

	tcp := srv.Addr().(*net.TCPAddr)
	return "127.0.0.1", tcp.Port
}

// countingStoreHandler is a Storage SCP that counts every C-STORE it answers (always success), so a
// test can assert all assigned objects were sent over the held worker associations.
type countingStoreHandler struct {
	stored atomic.Int64
}

func (h *countingStoreHandler) Store(_ context.Context, _ *dicom.DataSet, _ dimse.OpInfo) dimse.Status {
	h.stored.Add(1)
	return dimse.StatusStoreSuccess
}

// startCountingStorageServer runs a Storage SCP on loopback that counts both the associations it
// negotiates (via the association authorizer, which fires once per inbound association) and the
// C-STORE operations it answers. It returns the host, port, and the two counters so a test can assert
// associations track the worker count rather than the file count.
func startCountingStorageServer(t *testing.T) (host string, port int, associations, stored *atomic.Int64) {
	t.Helper()
	ae, err := dimse.NewAE(dimse.AETitle("RADX-SCP"))
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	handler := &countingStoreHandler{}
	var assocCount atomic.Int64
	srv := dimse.NewServer(ae, dimse.StorageContexts(), handler,
		dimse.WithAssociationAuthorizer(func(string, net.Addr) error {
			assocCount.Add(1)
			return nil
		}),
	)

	served := make(chan error, 1)
	go func() { served <- srv.ListenAndServe(context.Background(), "127.0.0.1:0") }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && srv.Addr() == nil {
		time.Sleep(time.Millisecond)
	}
	if srv.Addr() == nil {
		t.Fatal("storage SCP did not bind within the deadline")
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		<-served
	})

	tcp := srv.Addr().(*net.TCPAddr)
	return "127.0.0.1", tcp.Port, &assocCount, &handler.stored
}

// writeStorableDICOM writes a synthetic CT-class Part-10 file carrying the Study/Series/SOP UIDs a
// Storage SCP needs, with a caller-chosen SOP Instance UID so a test can target it for failure.
func writeStorableDICOM(t *testing.T, dir, sopInstanceUID string) string {
	t.Helper()
	return writeStorableDICOMNamed(t, dir, sopInstanceUID, strings.ReplaceAll(sopInstanceUID, ".", "_")+".dcm")
}

// writeStorableDICOMNamed is writeStorableDICOM with a caller-chosen file name, so a test can write
// two distinct instances that share a base name in different directories (the --output-dir collision
// case).
func writeStorableDICOMNamed(t *testing.T, dir, sopInstanceUID, name string) string {
	t.Helper()
	ds := dicom.NewDataSet()
	ds.SetString(dicom.TagSOPClassUID, "1.2.840.10008.5.1.4.1.1.2") // CT Image Storage
	ds.SetString(dicom.TagSOPInstanceUID, sopInstanceUID)
	ds.SetString(dicom.TagStudyInstanceUID, "1.2.3.4.5.1")
	ds.SetString(dicom.TagSeriesInstanceUID, "1.2.3.4.5.2")
	ds.SetString(dicom.TagModality, "CT")

	path := filepath.Join(dir, name)
	if err := ds.WriteFile(path, dicom.ExplicitVRLittleEndian); err != nil {
		t.Fatalf("write storable DICOM: %v", err)
	}
	return path
}

// TestStoreSuccessGolden is the success golden: two objects stored to an in-process SCP yield two
// success result lines plus a success summary, all clean JSON Lines, and exit 0.
func TestStoreSuccessGolden(t *testing.T) {
	host, port := startStorageServer(t, "")
	dir := t.TempDir()
	a := writeStorableDICOM(t, dir, "1.2.3.4.5.10")
	b := writeStorableDICOM(t, dir, "1.2.3.4.5.11")

	stdout, stderr, code := runRadx(t, "store", "--format", "json",
		"--host", host, "--port", strconv.Itoa(port),
		"--called-ae", "RADX-SCP", "--workers", "2", a, b)
	if code != exitcode.Success {
		t.Fatalf("store exit = %d, want %d\nstdout=%q\nstderr=%q", code, exitcode.Success, stdout, stderr)
	}

	lines := nonEmptyLines(stdout)
	if len(lines) != 3 {
		t.Fatalf("want 2 result lines + 1 summary, got %d:\n%s", len(lines), stdout)
	}
	var summary storeSummary
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &summary); err != nil {
		t.Fatalf("summary line is not valid JSON: %v\nline=%q", err, lines[len(lines)-1])
	}
	if summary.Status != "success" || summary.Succeeded != 2 || summary.Failed != 0 {
		t.Errorf("summary = %+v, want success 2/2", summary)
	}
}

// TestStoreReusesOneAssociationPerWorker is the association-amortisation regression: storing many
// objects with a small worker pool must negotiate roughly one association per worker, NOT one per
// object. Re-associating per file is heavy ACSE overhead and risks a PACS's association-rate limits,
// so each worker holds one association for its whole slice of work. With 12 objects over 3 workers the
// SCP must see exactly 3 associations (each worker opens one and keeps it) and all 12 C-STOREs.
func TestStoreReusesOneAssociationPerWorker(t *testing.T) {
	host, port, associations, stored := startCountingStorageServer(t)
	dir := t.TempDir()
	const fileCount = 12
	const workers = 3
	files := make([]string, 0, fileCount)
	for i := 0; i < fileCount; i++ {
		files = append(files, writeStorableDICOM(t, dir, "1.2.3.4.6."+strconv.Itoa(i)))
	}

	args := append([]string{"store", "--format", "json",
		"--host", host, "--port", strconv.Itoa(port),
		"--called-ae", "RADX-SCP", "--workers", strconv.Itoa(workers)}, files...)
	stdout, stderr, code := runRadx(t, args...)
	if code != exitcode.Success {
		t.Fatalf("store exit = %d, want %d\nstdout=%q\nstderr=%q", code, exitcode.Success, stdout, stderr)
	}

	if got := stored.Load(); got != fileCount {
		t.Errorf("C-STOREs answered = %d, want %d (every object must be sent)", got, fileCount)
	}
	// The load-bearing assertion: associations track the worker count, not the file count. A regression
	// to per-file association would make this equal fileCount (12).
	if got := associations.Load(); got != workers {
		t.Errorf("associations negotiated = %d, want %d (one per worker, not one per object)", got, workers)
	}
}

// TestStoreParseErrorKeepsWorkerAssociation confirms a per-file parse error is recorded without
// tearing down the worker's held association: a single malformed object must not cost a re-association
// nor abort the worker's remaining good files. With one worker and a truncated file among good ones,
// the SCP must see exactly one association (the parse error skipped a file, never the connection), the
// good files still succeed, and the run exits non-zero for the recorded parse failure.
func TestStoreParseErrorKeepsWorkerAssociation(t *testing.T) {
	host, port, associations, stored := startCountingStorageServer(t)
	dir := t.TempDir()
	good1 := writeStorableDICOM(t, dir, "1.2.3.4.7.1")
	good2 := writeStorableDICOM(t, dir, "1.2.3.4.7.2")

	full, err := os.ReadFile(good1)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	truncPath := filepath.Join(dir, "truncated.dcm")
	if err := os.WriteFile(truncPath, full[:len(full)-8], 0o600); err != nil {
		t.Fatalf("write truncated fixture: %v", err)
	}

	// One worker so all three files share a single association; the truncated file is in the middle so a
	// torn-down association would also lose the trailing good file. --continue-on-error keeps the batch
	// going past the recorded parse failure.
	stdout, _, code := runRadx(t, "store", "--format", "json",
		"--host", host, "--port", strconv.Itoa(port), "--called-ae", "RADX-SCP",
		"--workers", "1", "--continue-on-error", good1, truncPath, good2)
	if code == exitcode.Success {
		t.Fatalf("store with a truncated file exited 0; want non-zero\nstdout=%q", stdout)
	}

	if got := associations.Load(); got != 1 {
		t.Errorf("associations negotiated = %d, want 1 (a parse error must not tear down the worker's association)", got)
	}
	if got := stored.Load(); got != 2 {
		t.Errorf("C-STOREs answered = %d, want 2 (both good files sent over the surviving association)", got)
	}

	// Both good files succeed; the truncated file is recorded as a failure. The trailing summary line
	// has no "file" field, so it is skipped when tallying the per-file results.
	var succeeded, failed int
	for _, line := range nonEmptyLines(stdout) {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &fields); err != nil {
			t.Fatalf("output line is not valid JSON: %v\nline=%q", err, line)
		}
		if _, isResult := fields["file"]; !isResult {
			continue // the trailing summary line
		}
		var r storeResult
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("result line is not a storeResult: %v\nline=%q", err, line)
		}
		switch r.Status {
		case "success":
			succeeded++
		case "failure":
			failed++
		}
	}
	if succeeded != 2 || failed != 1 {
		t.Errorf("results = %d succeeded, %d failed; want 2 succeeded 1 failed", succeeded, failed)
	}
}

// TestStorePartialFailureExitsNonZero is the load-bearing honest-failure regression: a single
// failed C-STORE makes the command exit non-zero even though the other object succeeded, so CI
// catches partial failure (docs/reference/cli.md store; closes RADX-003).
func TestStorePartialFailureExitsNonZero(t *testing.T) {
	const failUID = "1.2.3.4.5.21"
	host, port := startStorageServer(t, failUID)
	dir := t.TempDir()
	ok := writeStorableDICOM(t, dir, "1.2.3.4.5.20")
	bad := writeStorableDICOM(t, dir, failUID)

	stdout, _, code := runRadx(t, "store", "--format", "json",
		"--host", host, "--port", strconv.Itoa(port),
		"--called-ae", "RADX-SCP", "--continue-on-error", ok, bad)
	if code == exitcode.Success {
		t.Fatalf("store with a failed transfer exited 0; want non-zero\nstdout=%q", stdout)
	}

	var summary storeSummary
	lines := nonEmptyLines(stdout)
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &summary); err != nil {
		t.Fatalf("summary line is not valid JSON: %v", err)
	}
	if summary.Failed != 1 || summary.Succeeded != 1 {
		t.Errorf("summary = %+v, want 1 succeeded 1 failed", summary)
	}
	if summary.Status != "failure" {
		t.Errorf("summary status = %q, want failure", summary.Status)
	}
}

// TestStoreNoFilesIsUsageError confirms invoking store with no resolvable files is a usage error
// (exit 2), not a silent success.
func TestStoreNoFilesIsUsageError(t *testing.T) {
	dir := t.TempDir() // empty directory
	_, _, code := runRadx(t, "store", "--host", "127.0.0.1", "--port", "11112", "-R", dir)
	if code != exitcode.UsageError {
		t.Fatalf("store with no files exit = %d, want %d (usage error)", code, exitcode.UsageError)
	}
}

// TestStoreTranscodeToEncapsulatedTargetFailsClosed confirms an encapsulated
// --transcode-to target fails closed (exit 2): with an explicit target, store encodes each
// dataset in the negotiated uncompressed transfer syntax, so a compressed target
// cannot be honoured on the wire and is never silently downgraded (RADX-011).
func TestStoreTranscodeToEncapsulatedTargetFailsClosed(t *testing.T) {
	dir := t.TempDir()
	f := writeStorableDICOM(t, dir, "1.2.3.4.5.30")
	_, stderr, code := runRadx(t, "store", "--host", "127.0.0.1", "--port", "11112",
		"--transcode-to", "1.2.840.10008.1.2.5", f)
	if code != exitcode.UsageError {
		t.Fatalf("store --transcode-to exit = %d, want %d (usage error, not a silent passthrough)", code, exitcode.UsageError)
	}
	const want = "store sends datasets in the negotiated uncompressed transfer syntax, so only uncompressed targets are supported"
	if !strings.Contains(stderr, want) {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
}

func TestStoreHelp(t *testing.T) {
	_, stderr, code := runRadx(t, "store", "--help")
	if code != exitcode.Success {
		t.Fatalf("store --help exit = %d, stderr=%q", code, stderr)
	}
	help := strings.Join(strings.Fields(stderr), " ")
	for _, want := range []string{
		"store decompresses lossless pixel data and sends it in an accepted uncompressed presentation context.",
		"It never decompresses lossy pixel data without --transcode-to.",
		"The --transcode-to option decompresses every file before sending.",
		"decompress lossless data only for a peer that refuses its transfer syntax",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("store --help lacks %q", want)
		}
	}
}

// TestStoreMissingFileExits5 confirms a missing input is a file-I/O failure (exit 5), not a usage
// error: store must preserve the underlying os/fs error so exitcode.Classify routes a missing file
// to FileIOError rather than collapsing it into UsageError. The exit-code taxonomy is the contract.
func TestStoreMissingFileExits5(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist.dcm")
	_, _, code := runRadx(t, "store", "--format", "json",
		"--host", "127.0.0.1", "--port", "11112", "--called-ae", "RADX-SCP", missing)
	if code != exitcode.FileIOError {
		t.Fatalf("store of a missing file exit = %d, want %d (file-I/O failure, not usage)", code, exitcode.FileIOError)
	}
}

// TestStoreTruncatedFileExits3 confirms a malformed/truncated object is a parse failure (exit 3):
// store reads the file before opening any association, and a read/parse error must surface its real
// class rather than a flattened usage error.
func TestStoreTruncatedFileExits3(t *testing.T) {
	dir := t.TempDir()
	good := writeStorableDICOM(t, dir, "1.2.3.4.5.40")
	full, err := os.ReadFile(good)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	// Cut well inside the main dataset (past the preamble/magic and file-meta group) so the reader
	// fails mid-element, not at a clean record boundary.
	truncPath := filepath.Join(dir, "truncated.dcm")
	if err := os.WriteFile(truncPath, full[:len(full)-8], 0o600); err != nil {
		t.Fatalf("write truncated fixture: %v", err)
	}

	_, _, code := runRadx(t, "store", "--format", "json",
		"--host", "127.0.0.1", "--port", "11112", "--called-ae", "RADX-SCP", truncPath)
	if code != exitcode.ParseError {
		t.Fatalf("store of a truncated file exit = %d, want %d (parse failure, not usage)", code, exitcode.ParseError)
	}
}

// TestStoreUnreachablePeerExits4 confirms a refused/unreachable peer is a network failure (exit 4):
// the file reads fine, the association cannot be opened, and the dimse error must classify to
// NetworkError rather than a usage error. The port is bound and immediately closed so the connection
// is refused deterministically.
func TestStoreUnreachablePeerExits4(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close() // close so the port refuses connections deterministically

	dir := t.TempDir()
	f := writeStorableDICOM(t, dir, "1.2.3.4.5.41")
	_, _, code := runRadx(t, "store", "--format", "json", "--timeout", "5s",
		"--host", "127.0.0.1", "--port", strconv.Itoa(port), "--called-ae", "RADX-SCP", f)
	if code != exitcode.NetworkError {
		t.Fatalf("store against a refused peer exit = %d, want %d (network failure, not usage)", code, exitcode.NetworkError)
	}
}

// TestStoreNonSuccessStatusExits4 confirms a non-success C-STORE terminal status is a network
// failure (exit 4): the conversation reached the peer and the peer answered with a Failure-category
// status, which store promotes to a *exitcode.StatusError so an operator branches on a peer "no" the
// same way regardless of where it surfaced.
func TestStoreNonSuccessStatusExits4(t *testing.T) {
	const failUID = "1.2.3.4.5.42"
	host, port := startStorageServer(t, failUID)
	dir := t.TempDir()
	bad := writeStorableDICOM(t, dir, failUID)

	_, _, code := runRadx(t, "store", "--format", "json",
		"--host", host, "--port", strconv.Itoa(port), "--called-ae", "RADX-SCP", bad)
	if code != exitcode.NetworkError {
		t.Fatalf("store with a non-success C-STORE status exit = %d, want %d (network failure)", code, exitcode.NetworkError)
	}
}

// nonEmptyLines splits s into its non-empty trimmed lines, the JSON Lines a streaming command
// emits.
func nonEmptyLines(s string) []string {
	var out []string
	for line := range strings.SplitSeq(s, "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

func TestStoreCompressedCLI(t *testing.T) {
	t.Run("JPEG2000", func(t *testing.T) {
		path, file := readStoreCLIFixture(t, "liver_j2k.dcm", dicom.JPEG2000Lossless)
		peer := startStoreCLIPeer(t, []dimse.PresentationContext{storeFixtureContext(file)})
		stdout, stderr, code := peer.run(t, path)
		assertStoreCLIResult(t, stdout, stderr, code, exitcode.Success, "success")
		stores := peer.received()
		if len(stores) != 1 || stores[0].syntax != dicom.JPEG2000Lossless {
			t.Fatal("peer did not receive one C-STORE in JPEG 2000 Lossless")
		}
		got := encodeStoreCLIPixels(t, stores[0].dataSet, dicom.JPEG2000Lossless)
		want := encodeStoreCLIPixels(t, file.DataSet, dicom.JPEG2000Lossless)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(raw, want) || !bytes.Equal(got, want) {
			t.Error("received encapsulated pixel element differs from the fixture")
		}
	})

	for _, tc := range []struct {
		name       string
		compressed bool
	}{
		{name: "Mixed", compressed: true},
		{name: "Uncompressed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			first := writeStorableDICOM(t, dir, "1.2.3.4.5.50")
			second := writeStorableDICOM(t, dir, "1.2.3.4.5.51")
			wantContexts := dimse.StorageContexts()
			wantSyntax := dicom.ImplicitVRLittleEndian
			supported := []dimse.PresentationContext{
				dimse.NewPresentationContext(1, "1.2.840.10008.5.1.4.1.1.2", dicom.ImplicitVRLittleEndian),
			}
			if tc.compressed {
				_, file := readStoreCLIFixture(t, "MR_small_jpeg_ls_lossless.dcm", dicom.JPEGLSLossless)
				// The scan must read the data set element (0008,0016) that Store selects on.
				file.Meta.MediaStorageSOPClassUID = "1.2.840.10008.5.1.4.1.1.2"
				if err := dicom.WriteFile(second, file); err != nil {
					t.Fatal(err)
				}
				wantContexts = append(wantContexts, storeFixtureContext(file))
				supported = append(supported, storeFixtureContext(file))
				wantSyntax = dicom.JPEGLSLossless
			}
			peer := startStoreCLIPeer(t, supported)
			stdout, stderr, code := peer.run(t, first, second)
			t.Run("Proposal", func(t *testing.T) {
				peer.assertProposals(t, wantContexts)
			})
			t.Run("Delivery", func(t *testing.T) {
				assertStoreCLIResult(t, stdout, stderr, code, exitcode.Success, "success", "success")
				stores := peer.received()
				if len(stores) != 2 || stores[0].syntax != dicom.ImplicitVRLittleEndian ||
					stores[1].syntax != wantSyntax {
					t.Error("peer did not receive both C-STOREs in the expected negotiated transfer syntaxes")
				}
			})
		})
	}

	t.Run("AutomaticDecompress", func(t *testing.T) {
		path := writeCompressedStorableDICOM(t, t.TempDir(), "1.2.3.4.5.56")
		peer := startStoreCLIPeer(t, dimse.StorageContexts())
		stdout, stderr, code := peer.run(t, path)
		results := assertStoreCLIResult(t, stdout, stderr, code, exitcode.Success, "success")
		stores := peer.received()
		if len(stores) != 1 || stores[0].syntax.IsEncapsulated() {
			t.Fatal("peer did not receive one C-STORE in an uncompressed presentation context")
		}
		if pixel, ok := stores[0].dataSet.Get(dicom.TagPixelData); !ok || dicom.IsEncapsulatedValue(pixel.Value) {
			t.Error("peer did not receive native pixel data")
		}
		if results[0].TransferSyntax != string(stores[0].syntax) {
			t.Errorf("result transfer syntax = %q, want the syntax the peer received, %q",
				results[0].TransferSyntax, stores[0].syntax)
		}
	})

	t.Run("AutomaticDecompressHumanOutput", func(t *testing.T) {
		path := writeCompressedStorableDICOM(t, t.TempDir(), "1.2.3.4.5.57")
		peer := startStoreCLIPeer(t, dimse.StorageContexts())
		stdout, _, code := runRadx(t, "store", "--format", "human", "--host", "127.0.0.1",
			"--port", strconv.Itoa(peer.port), "--called-ae", "RADX-SCP", "--workers", "1", "--timeout", "5s", path)
		stores := peer.received()
		if code != exitcode.Success || len(stores) != 1 {
			t.Fatalf("exit code = %d with %d C-STOREs, want success with one", code, len(stores))
		}
		if !strings.Contains(stdout, stores[0].syntax.Name()) {
			t.Errorf("human output = %q, want the name of the transfer syntax the peer received, %q",
				stdout, stores[0].syntax.Name())
		}
	})

	t.Run("CodecUnavailable", func(t *testing.T) {
		path, file := readStoreCLIFixture(t, "liver_j2k.dcm", dicom.JPEG2000Lossless)
		pixels, err := dicom.NewPixelData(file.DataSet, dicom.JPEG2000Lossless)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := dicom.Transcode(pixels, dicom.ExplicitVRLittleEndian); !errors.Is(err, dicom.ErrCodecUnavailable) {
			t.Skip("JPEG 2000 codec is available")
		}
		peer := startStoreCLIPeer(t, dimse.StorageContexts())
		stdout, stderr, code := peer.run(t, path)
		results := assertStoreCLIResult(t, stdout, stderr, code, exitcode.NetworkError, "failure")
		if !strings.Contains(results[0].Error, "codec unavailable") ||
			strings.Contains(results[0].Error, "--transcode-to") {
			t.Errorf("refusal message = %q, want the missing codec and no --transcode-to hint", results[0].Error)
		}
		if len(peer.received()) != 0 {
			t.Error("peer received a C-STORE")
		}
	})

	t.Run("Refused", func(t *testing.T) {
		path, _ := readStoreCLIFixture(t, "JPGExtended.dcm", dicom.JPEGExtended12Bit)
		const nextUID = "1.2.3.4.5.52"
		next := writeStorableDICOM(t, t.TempDir(), nextUID)
		peer := startStoreCLIPeer(t, dimse.StorageContexts())
		stdout, stderr, code := peer.run(t, "--continue-on-error", path, next)
		results := assertStoreCLIResult(t, stdout, stderr, code, exitcode.NetworkError, "failure", "success")
		wantError := ", transfer syntax " + string(dicom.JPEGExtended12Bit) +
			" (" + dicom.JPEGExtended12Bit.Name() + "); pass --transcode-to to decompress before sending"
		if !strings.HasSuffix(results[0].Error, wantError) {
			t.Errorf("refusal message = %q, want suffix %q", results[0].Error, wantError)
		}
		stores := peer.received()
		if len(stores) != 1 {
			t.Fatalf("received %d C-STOREs, want only the uncompressed file", len(stores))
		}
		if uid, _ := stores[0].dataSet.GetString(dicom.TagSOPInstanceUID); uid != nextUID {
			t.Error("the follow-up file did not reach the peer")
		}
		if got := peer.connections.Load(); got != 1 {
			t.Errorf("opened %d connections, want one for the refused file and the follow-up", got)
		}
	})

	t.Run("RefusedStopsBatch", func(t *testing.T) {
		path, _ := readStoreCLIFixture(t, "JPGExtended.dcm", dicom.JPEGExtended12Bit)
		next := writeStorableDICOM(t, t.TempDir(), "1.2.3.4.5.52")
		peer := startStoreCLIPeer(t, dimse.StorageContexts())
		stdout, stderr, code := peer.run(t, path, next)
		results := assertStoreCLIResult(t, stdout, stderr, code, exitcode.NetworkError, "failure", "skipped")
		if results[1].File != next || len(peer.received()) != 0 {
			t.Error("the follow-up file was not skipped or the peer received a C-STORE")
		}
	})

	t.Run("Decompress", func(t *testing.T) {
		path, file := readStoreCLIFixture(t, "liver_j2k.dcm", dicom.JPEG2000Lossless)
		pixels, err := dicom.NewPixelData(file.DataSet, dicom.JPEG2000Lossless)
		if err != nil {
			t.Fatal(err)
		}
		for _, err := range pixels.Frames() {
			if _, ok := errors.AsType[*dicom.CodecUnavailableError](err); ok {
				t.Skip("JPEG 2000 codec is unavailable")
			}
			if err != nil {
				t.Fatal(err)
			}
			break
		}
		supported := storeFixtureContext(file)
		supported.TransferSyntaxes = append(supported.TransferSyntaxes, dicom.ExplicitVRLittleEndian)
		peer := startStoreCLIPeer(t, []dimse.PresentationContext{supported})
		assertStoreCLIDecompression(t, peer, path)
	})

	t.Run("DecompressRLE", func(t *testing.T) {
		path := writeCompressedStorableDICOM(t, t.TempDir(), "1.2.3.4.5.55")
		peer := startStoreCLIPeer(t, dimse.StorageContexts())
		assertStoreCLIDecompression(t, peer, path)
	})

	t.Run("ContextLimit", func(t *testing.T) {
		dir := t.TempDir()
		paths := []string{writeStorableDICOM(t, dir, "1.2.3.4.5.53")}
		_, file := readStoreCLIFixture(t, "liver_j2k.dcm", dicom.JPEG2000Lossless)
		for i := range 93 {
			suffix := strconv.Itoa(i)
			file.DataSet.SetString(dicom.TagSOPClassUID, "1.2.3.4.56."+suffix)
			path := filepath.Join(dir, "compressed-"+suffix+".dcm")
			if err := dicom.WriteFile(path, file); err != nil {
				t.Fatal(err)
			}
			paths = append(paths, path)
		}
		peer := startStoreCLIPeer(t, dimse.StorageContexts())
		stdout, stderr, code := peer.run(t, paths...)
		const want = "radx: radx: the batch needs more than 128 presentation contexts: " +
			"send fewer distinct compressed SOP Class and transfer syntax pairs in one batch, or pass --transcode-to"
		if code != exitcode.UsageError || strings.TrimSpace(stderr) != want {
			t.Errorf("exit = %d, want %d; stderr = %q, want %q", code, exitcode.UsageError, stderr, want)
		}
		if stdout != "" || peer.connections.Load() != 0 || len(peer.received()) != 0 {
			t.Error("batch opened an association, sent a file, or emitted a transfer result")
		}
	})

	t.Run("Unreadable", func(t *testing.T) {
		dir := t.TempDir()
		native := writeStorableDICOM(t, dir, "1.2.3.4.5.54")
		raw, err := os.ReadFile(native)
		if err != nil {
			t.Fatal(err)
		}
		bad := filepath.Join(dir, "truncated.dcm")
		if err := os.WriteFile(bad, raw[:len(raw)-8], 0o600); err != nil {
			t.Fatal(err)
		}
		path, file := readStoreCLIFixture(t, "liver_j2k.dcm", dicom.JPEG2000Lossless)
		contexts := append(dimse.StorageContexts(), storeFixtureContext(file))
		peer := startStoreCLIPeer(t, []dimse.PresentationContext{storeFixtureContext(file)})
		stdout, stderr, code := peer.run(t, "--continue-on-error", bad, path)
		results := assertStoreCLIResult(t, stdout, stderr, code, exitcode.ParseError, "failure", "success")
		if results[0].File != bad || results[0].Error == "" {
			t.Error("the unreadable file did not receive its own error")
		}
		peer.assertProposals(t, contexts)
		if stores := peer.received(); len(stores) != 1 || stores[0].syntax != dicom.JPEG2000Lossless {
			t.Error("the compressed file did not reach the peer in its declared transfer syntax")
		}
	})
}

func readStoreCLIFixture(t *testing.T, name string, syntax dicom.TransferSyntax) (string, *dicom.File) {
	t.Helper()
	path := filepath.Join("..", "..", "..", "..", "testdata", "dicom", name)
	file, err := dicom.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if file.Meta.TransferSyntaxUID != syntax {
		t.Fatal("fixture has the wrong transfer syntax")
	}
	return path, file
}

func storeFixtureContext(file *dicom.File) dimse.PresentationContext {
	// The Storage preset uses odd identifiers through 71, so 73 is the first free identifier.
	const firstDedicatedContextID = 73
	sopClass, _ := file.DataSet.GetString(dicom.TagSOPClassUID)
	return dimse.NewPresentationContext(firstDedicatedContextID, dicom.SOPClassUID(sopClass), file.Meta.TransferSyntaxUID)
}

func assertStoreCLIDecompression(t *testing.T, peer *storeCLIPeer, path string) {
	t.Helper()
	stdout, stderr, code := peer.run(t, "--transcode-to", string(dicom.ExplicitVRLittleEndian), path)
	assertStoreCLIResult(t, stdout, stderr, code, exitcode.Success, "success")
	peer.assertProposals(t, dimse.StorageContexts())
	stores := peer.received()
	if len(stores) != 1 || !stores[0].syntax.IsRecognised() || stores[0].syntax.IsEncapsulated() {
		t.Fatal("peer did not receive one C-STORE in an uncompressed presentation context")
	}
	pixel, ok := stores[0].dataSet.Get(dicom.TagPixelData)
	if !ok || dicom.IsEncapsulatedValue(pixel.Value) {
		t.Error("peer did not receive native pixel data")
	}
}

func encodeStoreCLIPixels(t *testing.T, dataSet *dicom.DataSet, syntax dicom.TransferSyntax) []byte {
	t.Helper()
	pixel, ok := dataSet.Get(dicom.TagPixelData)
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

func assertStoreCLIResult(t *testing.T, stdout, stderr string, code, wantCode int, statuses ...string) []storeResult {
	t.Helper()
	if code != wantCode {
		t.Errorf("store exit = %d, want %d; stderr=%q", code, wantCode, stderr)
	}
	lines := nonEmptyLines(stdout)
	if len(lines) != len(statuses)+1 {
		t.Fatalf("got %d output lines, want %d plus a summary", len(lines), len(statuses))
	}
	results := make([]storeResult, len(statuses))
	succeeded := 0
	for i, want := range statuses {
		if err := json.Unmarshal([]byte(lines[i]), &results[i]); err != nil {
			t.Fatal(err)
		}
		if results[i].Status != want {
			t.Errorf("result %d status = %q, want %q", i, results[i].Status, want)
		}
		if want == "success" {
			succeeded++
		}
	}
	var summary storeSummary
	if err := json.Unmarshal([]byte(lines[len(statuses)]), &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Total != len(statuses) || summary.Succeeded != succeeded || summary.Failed != len(statuses)-succeeded {
		t.Errorf("unexpected summary: %+v", summary)
	}
	return results
}

type storeCLITransfer struct {
	dataSet *dicom.DataSet
	syntax  dicom.TransferSyntax
}

type storeCLIPeer struct {
	associationRelay
	mu     sync.Mutex
	stores []storeCLITransfer
}

type associationRelay struct {
	port        int
	connections atomic.Int64

	mu        sync.Mutex
	proposals []*pdu.AssociateRQ
}

func (p *storeCLIPeer) Store(_ context.Context, dataSet *dicom.DataSet, info dimse.OpInfo) dimse.Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stores = append(p.stores, storeCLITransfer{dataSet, info.TransferSyntax})
	return dimse.StatusStoreSuccess
}

func (p *storeCLIPeer) received() []storeCLITransfer {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.stores)
}

func (p *storeCLIPeer) run(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	flags := []string{"store", "--format", "json", "--host", "127.0.0.1", "--port", strconv.Itoa(p.port),
		"--called-ae", "RADX-SCP", "--workers", "1", "--timeout", "5s"}
	return runRadx(t, append(flags, args...)...)
}

func (p *associationRelay) assertProposals(t *testing.T, contexts []dimse.PresentationContext) []pdu.RoleSelection {
	t.Helper()
	want := make([]pdu.PresentationContextRQ, 0, len(contexts))
	for _, pc := range contexts {
		wire := pdu.PresentationContextRQ{ID: pc.ID, AbstractSyntax: string(pc.AbstractSyntax)}
		for _, syntax := range pc.TransferSyntaxes {
			wire.TransferSyntaxes = append(wire.TransferSyntaxes, string(syntax))
		}
		want = append(want, wire)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.proposals) != 1 {
		t.Fatalf("got %d association proposals, want one", len(p.proposals))
	}
	got := p.proposals[0].PresentationContexts
	if len(got) != len(want) {
		t.Fatalf("proposed %d presentation contexts, want %d", len(got), len(want))
	}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Errorf("presentation context %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	return p.proposals[0].UserInfo.RoleSelections
}

func startStoreCLIPeer(t *testing.T, supported []dimse.PresentationContext) *storeCLIPeer {
	t.Helper()
	ae, err := dimse.NewAE("RADX-SCP")
	if err != nil {
		t.Fatal(err)
	}
	peer := &storeCLIPeer{}
	server := dimse.NewServer(ae, supported, peer)
	served := make(chan error, 1)
	go func() { served <- server.ListenAndServe(t.Context(), "127.0.0.1:0") }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			t.Error(err)
		}
		if err := <-served; err != nil {
			t.Error(err)
		}
	})

	ready := time.NewTicker(time.Millisecond)
	defer ready.Stop()
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for server.Addr() == nil {
		select {
		case <-ready.C:
		case <-timeout.C:
			t.Fatal("storage SCP did not bind")
		}
	}

	peer.listen(t, server.Addr().String())
	return peer
}

func (peer *associationRelay) listen(t *testing.T, address string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	peer.port = listener.Addr().(*net.TCPAddr).Port
	proxied := make(chan struct{})
	go func() {
		defer close(proxied)
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			peer.connections.Add(1)
			peer.forwardAssociation(t, client, address)
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-proxied
	})
}

// The server exposes accepted contexts to its handler. The relay also records rejected proposals.
func (p *associationRelay) forwardAssociation(t *testing.T, client net.Conn, address string) {
	t.Helper()
	defer func() { _ = client.Close() }()
	if err := client.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Error(err)
		return
	}
	var request bytes.Buffer
	rq, err := pdu.DecodeAssociateRQ(io.TeeReader(client, &request))
	if err != nil {
		t.Error(err)
		return
	}
	p.mu.Lock()
	p.proposals = append(p.proposals, rq)
	p.mu.Unlock()

	upstream, err := net.DialTimeout("tcp", address, 5*time.Second)
	if err != nil {
		t.Error(err)
		return
	}
	defer func() { _ = upstream.Close() }()
	if _, err := request.WriteTo(upstream); err != nil {
		t.Error(err)
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(client, upstream)
		_ = client.Close()
	}()
	_, _ = io.Copy(upstream, client)
	_ = upstream.Close()
	<-done
}
