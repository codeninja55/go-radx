package dimse

import (
	"log"
	"runtime/debug"
	"sync/atomic"
)

// faultReporter delivers the faults a Server meets to the WithErrorHandler hook. Every call runs
// under a recover, so a panicking hook can neither end the process nor abort an association that
// would otherwise continue. Shutdown closes it before returning, so no call is admitted after
// Shutdown has returned. The gate is a flag checked before the call, not a lock held across it, so
// Shutdown never waits on a slow hook past its deadline (or deadlocks on a hook that calls
// Shutdown); the cost is that a call admitted just before Shutdown returns may still be running
// afterwards.
type faultReporter struct {
	hook   func(error, ServerErrorInfo)
	closed atomic.Bool
}

func newFaultReporter(hook func(error, ServerErrorInfo)) *faultReporter {
	return &faultReporter{hook: hook}
}

// report passes err and info to the hook. With no hook set it does nothing.
func (r *faultReporter) report(err error, info ServerErrorInfo) {
	if r.closed.Load() || r.hook == nil {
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
