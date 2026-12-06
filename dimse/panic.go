package dimse

import (
	"errors"
	"runtime/debug"
)

// faultSink carries what a serve path needs to report a recovered handler panic: the Server's
// report function (the WithErrorHandler hook behind its recover and Shutdown gate) and goTracked,
// which starts a goroutine that Server.Shutdown joins. The zero value reports to the default log and
// starts an untracked goroutine, for the serve helpers that run outside a Server.
type faultSink struct {
	report    func(error, ServerErrorInfo)
	goTracked func(func())
}

func (s faultSink) reportFault(err error, info ServerErrorInfo) {
	if s.report == nil {
		newFaultReporter(nil).report(err, info)
		return
	}
	s.report(err, info)
}

func (s faultSink) spawn(f func()) {
	if s.goTracked == nil {
		go f()
		return
	}
	s.goTracked(f)
}

// errorInfoFor projects an operation's OpInfo onto the identity the error handler receives: the AE
// titles, the SOP Class UID and the Message ID, never an instance identifier.
func errorInfoFor(info OpInfo) ServerErrorInfo {
	return ServerErrorInfo{
		CallingAETitle: info.CallingAETitle,
		CalledAETitle:  info.CalledAETitle,
		SOPClassUID:    info.SOPClassUID,
		MessageID:      info.MessageID,
	}
}

// newHandlerPanicError wraps a recovered value. A value that is already a *HandlerPanicError was
// relayed from another goroutine (the match pump) and keeps the stack captured there.
func newHandlerPanicError(recovered any) *HandlerPanicError {
	if err, ok := recovered.(error); ok {
		if hp, ok := errors.AsType[*HandlerPanicError](err); ok {
			return hp
		}
	}
	return &HandlerPanicError{Value: recovered, Stack: debug.Stack()}
}
