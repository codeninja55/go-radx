package dimse

import (
	"errors"
	"strings"
	"testing"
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
