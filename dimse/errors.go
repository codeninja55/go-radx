package dimse

import (
	"fmt"

	"github.com/codeninja55/go-radx/dicom"
)

// AssociationErrorKind classifies a failed or refused association.
type AssociationErrorKind uint8

const (
	// AssociationRejected is an A-ASSOCIATE-RJ: the peer refused the association.
	AssociationRejected AssociationErrorKind = iota
	// AssociationAborted is an A-ABORT during establishment (service-user source).
	AssociationAborted
	// AssociationProviderAborted is an A-P-ABORT during establishment (provider source).
	AssociationProviderAborted
	// AssociationTimeout is a negotiation that exceeded its deadline.
	AssociationTimeout
	// AssociationNotEstablished is an operation attempted on an association that was never
	// established or has already been released/aborted (Codex DIMSE-017).
	AssociationNotEstablished
	// AssociationNoAcceptedContext means no accepted presentation context can carry the operation.
	AssociationNoAcceptedContext
)

var associationErrorKindNames = map[AssociationErrorKind]string{
	AssociationRejected:          "rejected",
	AssociationAborted:           "aborted",
	AssociationProviderAborted:   "provider-aborted",
	AssociationTimeout:           "timeout",
	AssociationNotEstablished:    "not established",
	AssociationNoAcceptedContext: "no accepted presentation context",
}

// String renders the association-error kind by name (PRD §8.2).
func (k AssociationErrorKind) String() string {
	if name, ok := associationErrorKindNames[k]; ok {
		return name
	}
	return "unknown"
}

// AssociationError reports a failed or refused association: an A-ASSOCIATE-RJ (with source
// and reason), an A-ABORT during establishment, a negotiation timeout, or an operation on an
// unestablished/released association (Codex DIMSE-017). It also reports when an established
// association has no accepted presentation context for an operation. It carries no patient value.
type AssociationError struct {
	Kind AssociationErrorKind
	// Result is the A-ASSOCIATE-RJ result (PS3.8 Table 9-21): 1 rejected-permanent, 2
	// rejected-transient. It is 0 for kinds other than AssociationRejected. A transient rejection
	// (for example local-limit-exceeded) may succeed if retried later.
	Result uint8
	Source uint8 // PS3.8 rejection/abort source (0 when not applicable)
	Reason uint8 // PS3.8 reason (0 when not applicable)
	// Detail names the violated constraint for kinds without a wire source/reason.
	Detail string
	// SOPClassUID identifies the required abstract syntax for AssociationNoAcceptedContext.
	SOPClassUID dicom.SOPClassUID
	// TransferSyntax is the declared transfer syntax for AssociationNoAcceptedContext when the
	// operation required a context with exactly that syntax. It is empty when any uncompressed
	// syntax was acceptable.
	TransferSyntax dicom.TransferSyntax
	// Err is the reason the pixel data could not be decompressed for an accepted uncompressed
	// context, for example a *dicom.CodecUnavailableError. It is nil otherwise.
	Err error
}

// Unwrap returns the underlying cause, or nil.
func (e *AssociationError) Unwrap() error { return e.Err }

func (e *AssociationError) Error() string {
	if e.Kind == AssociationNoAcceptedContext {
		text := "dimse: association " + e.Kind.String()
		separator := ": "
		if e.SOPClassUID != "" {
			text += separator + "SOP Class " + string(e.SOPClassUID)
			separator = ", "
		}
		if e.TransferSyntax != "" {
			text += separator + "transfer syntax " + string(e.TransferSyntax)
		}
		return text
	}
	if e.Detail != "" {
		return fmt.Sprintf("dimse: association %s: %s", e.Kind, e.Detail)
	}
	return fmt.Sprintf("dimse: association %s (source %d, reason %d)", e.Kind, e.Source, e.Reason)
}

// HandlerPanicError reports a panic the Server recovered from an application handler (or a hook such
// as an association authorizer or a tls.Config callback) while serving one connection. The Server
// passes it to the WithErrorHandler hook, or, with no hook set, writes its Error text and Stack to
// the standard library logger. It carries the recovered panic value and the stack of the goroutine
// that panicked, and never a data set. Error names only the Go type of the value, so the error is
// safe to log.
type HandlerPanicError struct {
	// Value is whatever the handler passed to panic. It may hold patient data, so it must not be
	// logged unless the application has decided that is acceptable.
	Value any
	// Stack is the panicking goroutine's stack trace. It shows function arguments only as raw
	// machine words, never the contents of strings or other values.
	Stack []byte
}

func (e *HandlerPanicError) Error() string {
	return fmt.Sprintf("dimse: recovered handler panic (value of type %T)", e.Value)
}

// AbortError reports an A-ABORT (user) or A-P-ABORT (provider) on an established association.
type AbortError struct {
	Provider bool // true => A-P-ABORT (provider-initiated)
	Source   uint8
	Reason   uint8
}

func (e *AbortError) Error() string {
	kind := "A-ABORT"
	if e.Provider {
		kind = "A-P-ABORT"
	}
	return fmt.Sprintf("dimse: %s (source %d, reason %d)", kind, e.Source, e.Reason)
}

// ProtocolError reports a malformed PDU, a length-limit violation, or an unexpected PDU for
// the current DUL state. It names the state and the violated constraint without PHI;
// truncated or short reads wrap io.ErrUnexpectedEOF.
type ProtocolError struct {
	State State
	// Detail names the violated constraint without any patient value.
	Detail string
	// Err is the underlying cause when there is one (for example a *dicom.LimitExceededError from
	// decoding a received data set), so errors.As can reach it. It is nil otherwise.
	Err error
}

func (e *ProtocolError) Error() string {
	return fmt.Sprintf("dimse: protocol error in %s: %s", e.State, e.Detail)
}

// Unwrap returns the underlying cause, or nil.
func (e *ProtocolError) Unwrap() error { return e.Err }

// DataSetDecodeError reports an inbound DIMSE message whose command set was readable but whose
// data set could not be decoded with the negotiated transfer syntax. Err is the dicom decode error;
// it names structure (tag, VR, lengths) and never a data set value, so it carries no PHI.
type DataSetDecodeError struct {
	Err error
}

func (e *DataSetDecodeError) Error() string {
	return "dimse: decoding data set with the negotiated transfer syntax: " + e.Err.Error()
}

// Unwrap returns the dicom decode error, so errors.Is and errors.As reach it.
func (e *DataSetDecodeError) Unwrap() error { return e.Err }

// ValidationError reports an invalid value-type construction at the API boundary: an
// AE Title outside the 1..16 length or default character repertoire, a max-PDU length
// too small to carry a PDV, or a malformed presentation context. It is a fault the
// caller fixes (PRD §8.2, §9.2), distinct from the protocol/association faults that
// arise once a conversation is under way. It names the violated constraint without PHI.
type ValidationError struct {
	// Detail names the violated constraint without any patient value.
	Detail string
}

func (e *ValidationError) Error() string { return "dimse: " + e.Detail }
