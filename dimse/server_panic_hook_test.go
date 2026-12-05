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

// TestServerHandlerPanicReportsToHook proves the configured hook receives a *HandlerPanicError
// carrying the panic value and the stack of the panicking goroutine, for each scenario.
func TestServerHandlerPanicReportsToHook(t *testing.T) {
	for _, mode := range []string{"store", "echo", "find"} {
		t.Run(mode, func(t *testing.T) {
			reports := make(chan error, 4)
			runPanicScenario(t, mode, WithHandlerPanicHook(func(err error) { reports <- err }))
			select {
			case err := <-reports:
				hp, ok := errors.AsType[*HandlerPanicError](err)
				if !ok {
					t.Fatalf("hook received %T, want *HandlerPanicError", err)
				}
				if hp.Value != syntheticPanic {
					t.Errorf("panic value = %v, want %q", hp.Value, syntheticPanic)
				}
				if !strings.Contains(string(hp.Stack), "server_panic_test.go") {
					t.Errorf("stack does not include the panicking handler frame:\n%s", hp.Stack)
				}
			default:
				t.Fatal("hook was not called for the handler panic")
			}
			if n := len(reports); n != 0 {
				t.Errorf("hook called %d extra times, want exactly once", n)
			}
		})
	}
}

// TestServerHandlerPanicHookPanicIsContained proves a hook that itself panics does not end the
// process: the association is still answered and the server keeps serving.
func TestServerHandlerPanicHookPanicIsContained(t *testing.T) {
	runPanicScenario(t, "store", WithHandlerPanicHook(func(error) { panic("hook panic") }))
}

// TestServerAuthorizerPanicAbortsNegotiation proves a panic in an association authorizer, which runs
// after the A-ASSOCIATE-RQ is read and before any reply (Sta3), is reported and answered with a
// service-user A-ABORT (PS3.8 Table 9-10 Evt15 in Sta3 -> AA-1; Table 9-26 source 0), and that the
// server still serves the next association.
func TestServerAuthorizerPanicAbortsNegotiation(t *testing.T) {
	reports := make(chan error, 4)
	authorize := func(callingAE string, _ net.Addr) error {
		if callingAE == "PANIC-SCU" {
			panic(syntheticPanic)
		}
		return nil
	}
	addr := startPanicServer(t, &panickingHandler{},
		WithAssociationAuthorizer(authorize),
		WithHandlerPanicHook(func(err error) { reports <- err }))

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
	case err := <-reports:
		if hp, ok := errors.AsType[*HandlerPanicError](err); !ok || hp.Value != syntheticPanic {
			t.Fatalf("hook received %v, want *HandlerPanicError with the synthetic value", err)
		}
	default:
		t.Fatal("hook was not called for the authorizer panic")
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
