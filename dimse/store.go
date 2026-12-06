package dimse

import (
	"context"

	"github.com/codeninja55/go-radx/dicom"
)

// storeMessageID is the Message ID used for a single C-STORE request. A Store is one
// request/response with no concurrent operations on the association, so a fixed non-zero ID
// suffices (PS3.7 §9.1.1); the allocator for concurrent operations lands with query/retrieve (M3).
const storeMessageID uint16 = 1

// tagSOPClassUID and tagSOPInstanceUID identify the composite SOP Instance the C-STORE carries,
// read from the dataset to populate the command set's Affected SOP Class/Instance UID.
var (
	tagSOPClassUID    = dicom.NewTag(0x0008, 0x0016)
	tagSOPInstanceUID = dicom.NewTag(0x0008, 0x0018)
)

// storeConfig holds the resolved StoreOptions.
type storeConfig struct {
	priority         Priority
	moveOriginatorAE AETitle
	moveOriginatorID uint16
	hasMoveOrigin    bool
	messageID        uint16
	hasMessageID     bool
}

// StoreOption configures a C-STORE.
type StoreOption func(*storeConfig)

// WithStorePriority sets the C-STORE operation priority (default medium).
func WithStorePriority(p Priority) StoreOption {
	return func(c *storeConfig) { c.priority = p }
}

// WithStoreMessageID overrides the C-STORE-RQ Message ID. An everyday Store uses the fixed
// storeMessageID (one operation per association needs no allocator); a C-GET/C-MOVE sub-operation
// C-STORE supplies a distinct, non-zero ID from the association's nextMessageID() allocator so each
// in-flight sub-operation carries its own ID (the DIMSE-016 fix). A zero value is ignored, keeping
// the fixed default.
func WithStoreMessageID(id uint16) StoreOption {
	return func(c *storeConfig) {
		if id != 0 {
			c.messageID = id
			c.hasMessageID = true
		}
	}
}

// WithMoveOriginator propagates the Move Originator AE Title and Message ID for a C-STORE issued as
// a sub-operation of a C-MOVE/C-GET (PS3.7 §9.1.1).
func WithMoveOriginator(aet AETitle, msgID uint16) StoreOption {
	return func(c *storeConfig) {
		c.moveOriginatorAE = aet
		c.moveOriginatorID = msgID
		c.hasMoveOrigin = true
	}
}

// Store transmits one dataset via C-STORE (PS3.4 B.2). The presentation context is selected by the
// dataset's SOP Class UID (0008,0016), and the dataset is encoded in that context's negotiated
// transfer syntax; if no accepted context matches, Store returns a typed *AssociationError and
// transmits NOTHING — it never reports success on work it did not do (PRD §9.2 fail-closed, the
// rule the prototype's store violated). Selection is by SOP Class only: the dataset does not carry
// its own transfer syntax, so transfer-syntax-faithful selection (to avoid transcoding compressed
// data) is deferred to a later increment — see contextForStorage. A Failure-category status is
// data the caller inspects with status.IsFailure(), not a Go error; the returned error reports a
// transport, association, or protocol fault.
//
// The returned Status is meaningful ONLY when the returned error is nil. On a non-nil error the
// Status is unset (the Status{} zero value, whose code 0x0000 reports success) and must not be
// inspected — check the error first. It guards against an unestablished or released association
// with a typed error, never a panic (Codex DIMSE-017).
func (a *Association) Store(ctx context.Context, ds *dicom.DataSet, opts ...StoreOption) (Status, error) {
	if a == nil || a.requestor == nil {
		return Status{}, &AssociationError{Kind: AssociationNotEstablished, Detail: "Store on an unestablished association"}
	}
	a.mu.Lock()
	released := a.released
	a.mu.Unlock()
	if released {
		return Status{}, &AssociationError{Kind: AssociationNotEstablished, Detail: "Store on a released association"}
	}

	if ds == nil {
		return Status{}, &ValidationError{Detail: "Store requires a non-nil dataset"}
	}
	sopClass, ok := ds.GetString(tagSOPClassUID)
	if !ok || sopClass == "" {
		return Status{}, &ValidationError{Detail: "dataset has no SOP Class UID (0008,0016) to select a presentation context"}
	}
	// SOP Instance UID is Type 1 in C-STORE-RQ: an absent or empty value would build a malformed RQ
	// whose Affected SOP Instance UID element CommandSet.elements() omits. Fail closed before any
	// wire I/O (PRD §9.2), mirroring the SOP Class check above.
	sopInstance, ok := ds.GetString(tagSOPInstanceUID)
	if !ok || sopInstance == "" {
		return Status{}, &ValidationError{Detail: "dataset has no SOP Instance UID (0008,0018); a C-STORE-RQ requires it (Type 1)"}
	}

	cfg := storeConfig{priority: PriorityMedium}
	for _, opt := range opts {
		opt(&cfg)
	}

	// Select the accepted context for this SOP Class. No match is fail-closed: return before any
	// PDU is written (PRD §9.2).
	pcID, ts, ok := a.contextForStorage(dicom.SOPClassUID(sopClass))
	if !ok {
		return Status{}, &AssociationError{
			Kind:   AssociationNotEstablished,
			Detail: "no accepted presentation context for SOP Class " + sopClass,
		}
	}

	conn := a.requestor.Conn()
	m := a.requestor.Machine()

	opCtx, cancel := a.dimseContext(ctx)
	defer cancel()

	msgID := storeMessageID
	if cfg.hasMessageID {
		msgID = cfg.messageID
	}
	rq := CommandSet{
		CommandField:           CommandCStoreRQ,
		MessageID:              msgID,
		AffectedSOPClassUID:    dicom.UID(sopClass),
		AffectedSOPInstanceUID: dicom.UID(sopInstance),
		HasPriority:            true,
		Priority:               cfg.priority,
		CommandDataSetType:     CommandDataSetPresent,
	}
	if cfg.hasMoveOrigin {
		rq.HasMoveOriginator = true
		rq.MoveOriginatorAETitle = cfg.moveOriginatorAE
		rq.MoveOriginatorMessageID = cfg.moveOriginatorID
	}
	if err := sendMessage(opCtx, conn, m, pcID, rq, ds, ts, a.sendCap()); err != nil {
		return Status{}, err
	}

	rsp, _, _, err := receiveMessage(opCtx, conn, m, newMessageReassembler(ts).withLimits(a.limits))
	if err != nil {
		return Status{}, err
	}
	if rsp.CommandField != CommandCStoreRSP {
		return Status{}, &ProtocolError{
			State:  m.CurrentState(),
			Detail: "expected a C-STORE-RSP command field in the response",
		}
	}
	// The Status element is mandatory in a C-STORE-RSP (PS3.7 §9.1.1.2); a response without it is
	// malformed, not an implicit success (PRD §9.2).
	if !rsp.HasStatus {
		return Status{}, &ProtocolError{
			State:  m.CurrentState(),
			Detail: "C-STORE-RSP missing the mandatory Status element",
		}
	}
	return NewStatus(rsp.Status, ServiceClassStorage), nil
}

// contextForStorage returns the accepted presentation context ID and its negotiated transfer
// syntax for the given SOP Class, or false when none was accepted (so Store fails closed rather
// than guessing a context). When several contexts were accepted for the same SOP Class the first
// is chosen, matching the proposal order.
//
// Selection is by SOP Class ONLY. The dicom.DataSet does not carry its source transfer syntax (it
// lives on the File Meta group, separate from the dataset), so this cannot yet prefer a context
// whose accepted transfer syntax matches the dataset's own. The dataset is therefore encoded in the
// chosen context's negotiated transfer syntax. Transfer-syntax-faithful selection — required to
// send compressed pixel data as-is rather than transcoding (which would corrupt it) — is deferred
// to a later increment.
func (a *Association) contextForStorage(sopClass dicom.SOPClassUID) (uint8, dicom.TransferSyntax, bool) {
	for _, pc := range a.accepted {
		if pc.Result != ContextAccepted {
			continue
		}
		if pc.AbstractSyntax != sopClass {
			continue
		}
		if len(pc.TransferSyntaxes) == 0 {
			continue
		}
		return pc.ID, pc.TransferSyntaxes[0], true
	}
	return 0, "", false
}
