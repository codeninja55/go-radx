package dimse

import (
	"bytes"
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codeninja55/go-radx/dicom"
)

// phiSentinel stands in for patient data a careless handler might put in a panic value.
const phiSentinel = "SENTINEL-PATIENT-ZZTEST^SYNTHETIC"

// sentinelPanic is the panic value type, so the tests can check the type name is still reported.
type sentinelPanic struct{ detail string }

// syncBuffer is a log destination safe for the concurrent writes of the server goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// captureStdLog redirects the standard library logger for the test and restores it afterwards.
func captureStdLog(t *testing.T) *syncBuffer {
	t.Helper()
	out := &syncBuffer{}
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(out)
	t.Cleanup(func() {
		log.SetOutput(prevOut)
		log.SetFlags(prevFlags)
	})
	return out
}

// storeWithSentinelPanic runs one C-STORE against a server whose handler panics with phiSentinel in
// the panic value, and returns once the failure response has arrived.
func storeWithSentinelPanic(t *testing.T, opts ...ServerOption) {
	t.Helper()
	h := &funcStoreHandler{fn: func(context.Context, *dicom.DataSet, OpInfo) Status {
		panic(sentinelPanic{detail: phiSentinel})
	}}
	addr := startPanicServer(t, h, opts...)
	scu, err := NewAE(AETitle("RADX-SCU"))
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	assoc, err := scu.Associate(ctx, addr, AETitle("RADX-SCP"), StorageContexts())
	if err != nil {
		t.Fatalf("Associate: %v", err)
	}
	status, err := assoc.Store(ctx, instanceDataset("1.2.826.0.1.3680043.10.999.3"))
	if err != nil || status.Code != StatusStoreCannotUnderstand.Code {
		t.Fatalf("Store = %v, %v; want the 0xC000 failure response", status, err)
	}
	_ = assoc.Release(ctx)
}

// TestServerHandlerPanicNeverLogsValue proves a recovered panic value, which may hold patient data,
// is never written to the default log or rendered by HandlerPanicError.Error, while its Go type is
// still named and the hook can still read the value deliberately.
func TestServerHandlerPanicNeverLogsValue(t *testing.T) {
	t.Run("default log", func(t *testing.T) {
		out := captureStdLog(t)
		storeWithSentinelPanic(t)
		logged := out.String()
		if strings.Contains(logged, phiSentinel) {
			t.Fatalf("default log contains the panic value:\n%s", logged)
		}
		if !strings.Contains(logged, "dimse.sentinelPanic") {
			t.Errorf("default log does not name the panic value type:\n%s", logged)
		}
	})

	t.Run("hook and Error", func(t *testing.T) {
		reports := make(chan error, 2)
		storeWithSentinelPanic(t, WithHandlerPanicHook(func(err error) { reports <- err }))
		err := <-reports
		if strings.Contains(err.Error(), phiSentinel) {
			t.Fatalf("Error() contains the panic value: %s", err.Error())
		}
		if !strings.Contains(err.Error(), "dimse.sentinelPanic") {
			t.Errorf("Error() does not name the panic value type: %s", err.Error())
		}
		hp, ok := errors.AsType[*HandlerPanicError](err)
		if !ok {
			t.Fatalf("hook received %T, want *HandlerPanicError", err)
		}
		if v, ok := hp.Value.(sentinelPanic); !ok || v.detail != phiSentinel {
			t.Errorf("Value = %#v, want the original sentinelPanic", hp.Value)
		}
	})

	t.Run("panicking hook", func(t *testing.T) {
		out := captureStdLog(t)
		storeWithSentinelPanic(t, WithHandlerPanicHook(func(error) {
			panic(sentinelPanic{detail: phiSentinel})
		}))
		logged := out.String()
		if strings.Contains(logged, phiSentinel) {
			t.Fatalf("hook-panic log contains the hook's panic value:\n%s", logged)
		}
		if !strings.Contains(logged, "dimse.sentinelPanic") {
			t.Errorf("hook-panic log does not name the panic value type:\n%s", logged)
		}
	})
}
