package dimse

import (
	"errors"
	"log"
	"runtime/debug"
	"sync/atomic"
)

// faultReporter delivers the faults a Server meets, including recovered handler panics, to the
// WithErrorHandler hook. Every call runs under a recover, so a panicking hook can neither end the
// process nor abort an association that would otherwise continue. Shutdown closes it before
// returning, so neither the hook nor the default log line is admitted after Shutdown has returned.
// The gate is a flag checked before the call, not a lock held across it, so the gate itself never
// makes Shutdown wait on a slow hook past its deadline; the cost is that a call admitted just before
// Shutdown returns may still be running afterwards. Shutdown still joins the goroutine the hook runs
// on, so a hook that calls Shutdown without a deadline never returns.
type faultReporter struct {
	hook   func(error, ServerErrorInfo)
	closed atomic.Bool
}

func newFaultReporter(hook func(error, ServerErrorInfo)) *faultReporter {
	return &faultReporter{hook: hook}
}

// report passes err and info to the hook. With no hook set, a recovered handler panic is written to
// the standard library logger as its Error text (the value's Go type, never the value) and the
// stack, so it is never silent; every other fault is dropped.
func (r *faultReporter) report(err error, info ServerErrorInfo) {
	if r.closed.Load() {
		return
	}
	if r.hook == nil {
		if hp, ok := errors.AsType[*HandlerPanicError](err); ok {
			log.Printf("%s\n%s", hp.Error(), hp.Stack)
		}
		return
	}
	defer func() {
		if v := recover(); v != nil {
			// The panic value may hold patient data, so only its Go type and the stack are logged.
			log.Printf("dimse: error handler panicked (value of type %T)\n%s", v, debug.Stack())
		}
	}()
	r.hook(err, info)
}

// close stops all further reporting.
func (r *faultReporter) close() { r.closed.Store(true) }
