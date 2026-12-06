package dimse

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/codeninja55/go-radx/dimse/pdu"
)

// panicReports returns a WithErrorHandler option that sends every report to the returned channel.
func panicReports() (chan reportedError, ServerOption) {
	reports := make(chan reportedError, 4)
	return reports, WithErrorHandler(func(err error, info ServerErrorInfo) {
		reports <- reportedError{err: err, info: info}
	})
}

// TestServerHandlerPanicReportsToHook proves the error handler receives a *HandlerPanicError
// carrying the panic value and the stack of the panicking goroutine, together with the identity of
// the operation that panicked, for each scenario.
func TestServerHandlerPanicReportsToHook(t *testing.T) {
	wantClass := map[string]string{
		"store": "1.2.840.10008.5.1.4.1.1.4",
		"echo":  string(verificationSOPClass),
		"find":  "1.2.840.10008.5.1.4.1.2.2.1",
	}
	for _, mode := range []string{"store", "echo", "find"} {
		t.Run(mode, func(t *testing.T) {
			reports, opt := panicReports()
			runPanicScenario(t, mode, opt)
			select {
			case r := <-reports:
				hp, ok := errors.AsType[*HandlerPanicError](r.err)
				if !ok {
					t.Fatalf("error handler received %T, want *HandlerPanicError", r.err)
				}
				if hp.Value != syntheticPanic {
					t.Errorf("panic value = %v, want %q", hp.Value, syntheticPanic)
				}
				if !strings.Contains(string(hp.Stack), "server_panic_test.go") {
					t.Errorf("stack does not include the panicking handler frame:\n%s", hp.Stack)
				}
				if r.info.CallingAETitle != "RADX-SCU" || r.info.CalledAETitle != "RADX-SCP" ||
					string(r.info.SOPClassUID) != wantClass[mode] || r.info.MessageID == 0 {
					t.Errorf("reported info = %+v, want the AE titles, SOP Class %s and a Message ID", r.info, wantClass[mode])
				}
			default:
				t.Fatal("error handler was not called for the handler panic")
			}
			if n := len(reports); n != 0 {
				t.Errorf("error handler called %d extra times, want exactly once", n)
			}
		})
	}
}

// TestServerHandlerPanicHookPanicIsContained proves an error handler that itself panics does not end
// the process: the association is still answered and the server keeps serving.
func TestServerHandlerPanicHookPanicIsContained(t *testing.T) {
	_ = captureDefaultLog(t)
	runPanicScenario(t, "store", WithErrorHandler(func(error, ServerErrorInfo) { panic("hook panic") }))
}

// TestServerAuthorizerPanicAbortsNegotiation proves a panic in an association authorizer, which runs
// after the A-ASSOCIATE-RQ is read and before any reply (Sta3), is reported and answered with a
// service-user A-ABORT (PS3.8 Table 9-10 Evt15 in Sta3 -> AA-1; Table 9-26 source 0), and that the
// server still serves the next association.
func TestServerAuthorizerPanicAbortsNegotiation(t *testing.T) {
	reports, opt := panicReports()
	authorize := func(callingAE string, _ net.Addr) error {
		if callingAE == "PANIC-SCU" {
			panic(syntheticPanic)
		}
		return nil
	}
	addr := startPanicServer(t, &panickingHandler{}, WithAssociationAuthorizer(authorize), opt)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	panicking, err := NewAE(AETitle("PANIC-SCU"))
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	_, err = panicking.Associate(ctx, addr, AETitle("RADX-SCP"), VerificationContexts())
	ae, ok := errors.AsType[*AssociationError](err)
	if !ok {
		t.Fatalf("Associate with a panicking authorizer: error = %T (%v), want *AssociationError", err, err)
	}
	if ae.Kind != AssociationAborted || ae.Source != pdu.AbortSourceServiceUser {
		t.Fatalf("Associate with a panicking authorizer: kind %s source %d, want aborted with source 0", ae.Kind, ae.Source)
	}
	select {
	case r := <-reports:
		if hp, ok := errors.AsType[*HandlerPanicError](r.err); !ok || hp.Value != syntheticPanic {
			t.Fatalf("error handler received %v, want *HandlerPanicError with the synthetic value", r.err)
		}
	default:
		t.Fatal("error handler was not called for the authorizer panic")
	}

	scu, err := NewAE(AETitle("RADX-SCU"))
	if err != nil {
		t.Fatalf("NewAE: %v", err)
	}
	next, err := scu.Associate(ctx, addr, AETitle("RADX-SCP"), VerificationContexts())
	if err != nil {
		t.Fatalf("Associate after the authorizer panic: %v", err)
	}
	mustEcho(t, ctx, next, "the association after the authorizer panic")
	_ = next.Release(ctx)
}
