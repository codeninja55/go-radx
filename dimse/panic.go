package dimse

import (
	"context"
	"errors"
	"log"
	"runtime/debug"
)

// handlerPanicHookKey carries the Server's WithHandlerPanicHook function in the association context,
// so the recover points (the association goroutine, the C-STORE call, the C-FIND/C-MOVE match pump)
// reach it without a parameter on every dispatch function.
type handlerPanicHookKey struct{}

func withHandlerPanicHook(ctx context.Context, hook func(error)) context.Context {
	if hook == nil {
		return ctx
	}
	return context.WithValue(ctx, handlerPanicHookKey{}, hook)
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

// reportHandlerPanic passes hp to the hook in ctx, or to the standard library logger when there is
// none, so a recovered panic is never silent. A panic raised by the hook itself is recovered and
// logged, because a recover point must not become a new crash site. Neither log line writes a panic
// value, which may hold patient data: only its Go type and the stack are logged.
func reportHandlerPanic(ctx context.Context, hp *HandlerPanicError) {
	hook, _ := ctx.Value(handlerPanicHookKey{}).(func(error))
	if hook == nil {
		log.Printf("%s\n%s", hp.Error(), hp.Stack)
		return
	}
	defer func() {
		if r := recover(); r != nil {
			log.Printf("dimse: handler panic hook panicked (value of type %T)\n%s", r, debug.Stack())
		}
	}()
	hook(hp)
}
