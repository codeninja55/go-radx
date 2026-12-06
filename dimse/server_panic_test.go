package dimse

import (
	"context"
	"errors"
	"iter"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codeninja55/go-radx/dicom"
)

// panicChildEnv selects the scenario a re-executed test binary runs in
// TestServerHandlerPanicDoesNotKillProcess. Before panic recovery existed, a handler panic ended the
// whole test binary, so the scenarios run in a child process where a crash is an observable failure
// of the parent test rather than a crash of the run.
const panicChildEnv = "RADX_DIMSE_PANIC_CHILD"

const syntheticPanic = "synthetic handler panic"

// panickingHandler panics in whichever operation panicOn names and answers every other operation
// normally, so a test can prove the server keeps serving after the panic.
type panickingHandler struct {
	panicOn string // "store", "echo", "find" (in the iterator, after one match), or "" (never)
	echoN   atomic.Int32
}

func (h *panickingHandler) Echo(_ context.Context, _ OpInfo) Status {
	if h.panicOn == "echo" {
		// The scenario's second echo is the first on the panicking association; later echoes from
		// other associations must succeed.
		if h.echoN.Add(1) == 2 {
			panic(syntheticPanic)
		}
	}
	return StatusEchoSuccess
}

func (h *panickingHandler) Store(_ context.Context, _ *dicom.DataSet, _ OpInfo) Status {
	if h.panicOn == "store" {
		panic(syntheticPanic)
	}
	return StatusStoreSuccess
}

func (h *panickingHandler) Find(_ context.Context, _ *dicom.DataSet, _ QueryLevel, _ OpInfo) iter.Seq2[Status, *dicom.DataSet] {
	return func(yield func(Status, *dicom.DataSet) bool) {
		match := dicom.NewDataSet()
		match.SetString(dicom.TagStudyInstanceUID, "1.2.826.0.1.3680043.10.999.2")
		if !yield(StatusFindPending, match) {
			return
		}
		if h.panicOn == "find" {
			panic(syntheticPanic)
		}
	}
}

// verificationStorageAndQueryContexts merges the Verification, Storage and Query/Retrieve contexts
// with unique odd context IDs (PS3.8 9.3.2.2).
func verificationStorageAndQueryContexts() []PresentationContext {
	merged := append(echoAndStorageContexts(), QueryRetrieveContexts()...)
	id := uint8(1)
	for i := range merged {
		merged[i].ID = id
		id += 2
	}
	return merged
}

func startPanicServer(t *testing.T, h any, opts ...ServerOption) string {
	t.Helper()
	ae, err := NewAE(AETitle("RADX-SCP"))
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	srv := NewServer(ae, verificationStorageAndQueryContexts(), h, opts...)
	served := make(chan error, 1)
	go func() { served <- srv.ListenAndServe(context.Background(), "127.0.0.1:0") }()
	waitForAddr(t, srv)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		<-served
	})
	return srv.Addr().String()
}

// runPanicScenario holds association A open, makes the handler panic on association B, then proves
// that B got a failure response or an A-ABORT (not a bare transport close), that A still works, and
// that a new association C is served.
func runPanicScenario(t *testing.T, mode string, opts ...ServerOption) {
	t.Helper()
	h := &panickingHandler{panicOn: mode}
	addr := startPanicServer(t, h, opts...)

	scu, err := NewAE(AETitle("RADX-SCU"), WithDIMSETimeout(3*time.Second))
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	contexts := verificationStorageAndQueryContexts()

	assocA, err := scu.Associate(ctx, addr, AETitle("RADX-SCP"), contexts)
	if err != nil {
		t.Fatalf("Associate A: %v", err)
	}
	mustEcho(t, ctx, assocA, "A before the panic")

	assocB, err := scu.Associate(ctx, addr, AETitle("RADX-SCP"), contexts)
	if err != nil {
		t.Fatalf("Associate B: %v", err)
	}
	switch mode {
	case "store":
		status, err := assocB.Store(ctx, instanceDataset("1.2.826.0.1.3680043.10.999.1"))
		if err != nil {
			t.Fatalf("Store on B after a handler panic: err = %v, want a failure C-STORE-RSP", err)
		}
		if status.Code != StatusStoreHandlerPanic.Code {
			t.Fatalf("Store on B after a handler panic: status = %s, want 0xC211 (Cxxx range of PS3.4 Table B.2-1)", status)
		}
		// A C-STORE panic is answered in-band, so B itself is still usable.
		mustEcho(t, ctx, assocB, "B after the answered store panic")
		if err := assocB.Release(ctx); err != nil {
			t.Fatalf("Release B: %v", err)
		}
	case "echo":
		_, err := assocB.Echo(ctx)
		assertAborted(t, err)
	case "find":
		query := dicom.NewDataSet()
		query.SetString(dicom.TagStudyInstanceUID, "")
		for range assocB.Find(ctx, query, QueryLevelStudy) {
		}
		assertAborted(t, assocB.LastError())
	default:
		t.Fatalf("unknown panic mode %q", mode)
	}

	mustEcho(t, ctx, assocA, "A after the panic on B")
	if err := assocA.Release(ctx); err != nil {
		t.Fatalf("Release A: %v", err)
	}

	assocC, err := scu.Associate(ctx, addr, AETitle("RADX-SCP"), contexts)
	if err != nil {
		t.Fatalf("Associate C after the panic: %v", err)
	}
	mustEcho(t, ctx, assocC, "C after the panic")
	_ = assocC.Release(ctx)
}

func mustEcho(t *testing.T, ctx context.Context, assoc *Association, what string) {
	t.Helper()
	status, err := assoc.Echo(ctx)
	if err != nil || !status.IsSuccess() {
		t.Fatalf("Echo on %s = %v, %v; want success", what, status, err)
	}
}

func assertAborted(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("operation after a handler panic returned no error, want an A-ABORT")
	}
	if ab, ok := errors.AsType[*AbortError](err); ok {
		if ab.Provider {
			t.Errorf("abort after a handler panic was provider-initiated, want service-user (PS3.8 Table 9-26 source 0)")
		}
		return
	}
	// The SCU reports an A-ABORT that arrives in place of an expected response as a ProtocolError
	// naming the A-ABORT; a bare transport close would name EOF instead.
	if pe, ok := errors.AsType[*ProtocolError](err); ok && strings.Contains(pe.Detail, "got A-ABORT") {
		return
	}
	t.Fatalf("error after a handler panic = %T (%v), want an A-ABORT from the server", err, err)
}

// TestServerHandlerPanicDoesNotKillProcess runs each panic scenario in a re-executed child test
// binary with no error handler configured, so a handler panic that is not recovered shows up as a
// failed child (with its panic output) instead of crashing this test binary.
func TestServerHandlerPanicDoesNotKillProcess(t *testing.T) {
	if mode := os.Getenv(panicChildEnv); mode != "" {
		runPanicScenario(t, mode)
		return
	}
	for _, mode := range []string{"store", "echo", "find"} {
		t.Run(mode, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestServerHandlerPanicDoesNotKillProcess$", "-test.count=1", "-test.v")
			cmd.Env = append(os.Environ(), panicChildEnv+"="+mode)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("child process for mode %q failed: %v\n%s", mode, err, out)
			}
			// With no error handler configured the panic must still be reported (default: standard logger),
			// naming the value's type but never the value itself.
			if !strings.Contains(string(out), "dimse: recovered handler panic (value of type string)") {
				t.Errorf("child output does not report the handler panic:\n%s", out)
			}
			if strings.Contains(string(out), syntheticPanic) {
				t.Errorf("child output contains the panic value:\n%s", out)
			}
		})
	}
}
