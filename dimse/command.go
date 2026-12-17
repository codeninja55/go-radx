package dimse

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"sort"

	"github.com/codeninja55/go-radx/dicom"
)

// CommandField is the DIMSE command type (0000,0100), a US value (PS3.7 §9.3, §10.3). The
// response bit (0x8000) distinguishes a response (-RSP) from a request (-RQ).
type CommandField uint16

const (
	// CommandCStoreRQ is the C-STORE request command field (PS3.7 §9.1.1, verified against
	// pynetdicom dimse_messages.py C_STORE_RQ).
	CommandCStoreRQ CommandField = 0x0001
	// CommandCStoreRSP is the C-STORE response command field (PS3.7 §9.1.1).
	CommandCStoreRSP CommandField = 0x8001
	// CommandCEchoRQ is the C-ECHO request command field (PS3.7 §9.3.5).
	CommandCEchoRQ CommandField = 0x0030
	// CommandCEchoRSP is the C-ECHO response command field (PS3.7 §9.3.6).
	CommandCEchoRSP CommandField = 0x8030
	// CommandCMoveRQ is the C-MOVE request command field (PS3.7 §9.1.4, verified against pynetdicom
	// dimse_messages.py C_MOVE_RQ 0x0021). It carries the Move Destination (0000,0600) AE Title and
	// the query identifier; the SCP opens a separate association to the destination AE and C-STOREs
	// each matched instance there as a sub-operation.
	CommandCMoveRQ CommandField = 0x0021
	// CommandCMoveRSP is the C-MOVE response command field (PS3.7 §9.1.4, pynetdicom C_MOVE_RSP
	// 0x8021). A C-MOVE produces multiple responses: zero or more Pending RSPs each carrying the four
	// sub-operation counts, then one terminal RSP carrying the final counts and status. No C-MOVE-RSP
	// carries a dataset.
	CommandCMoveRSP CommandField = 0x8021
	// CommandCGetRQ is the C-GET request command field (PS3.7 §9.1.3, verified against pynetdicom
	// dimse_messages.py C_GET_RQ 0x0010). It carries the query identifier; the SCP C-STOREs each
	// matched instance back to the requestor as a sub-operation on the SAME association (no Move
	// Destination is carried), which is why same-association role selection is required.
	CommandCGetRQ CommandField = 0x0010
	// CommandCGetRSP is the C-GET response command field (PS3.7 §9.1.3, pynetdicom C_GET_RSP
	// 0x8010). A C-GET produces multiple responses: zero or more Pending RSPs each carrying the four
	// sub-operation counts, then one terminal RSP carrying the final counts and status. No C-GET-RSP
	// carries a dataset.
	CommandCGetRSP CommandField = 0x8010
	// CommandCFindRQ is the C-FIND request command field (PS3.7 §9.1.2, verified against pynetdicom
	// dimse_messages.py C_FIND_RQ 0x0020).
	CommandCFindRQ CommandField = 0x0020
	// CommandCFindRSP is the C-FIND response command field (PS3.7 §9.1.2, pynetdicom C_FIND_RSP
	// 0x8020). A C-FIND query produces multiple responses: zero or more Pending RSPs each carrying a
	// matching identifier, then one terminal RSP carrying only a status.
	CommandCFindRSP CommandField = 0x8020
	// CommandCCancelRQ is the C-CANCEL-FIND/GET/MOVE request command field (PS3.7 §9.3.2.3,
	// pynetdicom C_CANCEL_RQ 0x0FFF). It has no response bit but carries Message ID Being Responded
	// To (0000,0120) — the Message ID of the operation being cancelled — not Message ID (0000,0110).
	CommandCCancelRQ CommandField = 0x0FFF
	// CommandNCreateRQ is the N-CREATE request command field (PS3.7 §10.1.5, verified against
	// pynetdicom dimse_messages.py N_CREATE_RQ 0x0140). The normalised N-CREATE creates a new managed
	// SOP Instance — for MPPS, the Performed Procedure Step object in the IN PROGRESS state. The RQ
	// carries the Affected SOP Class UID (0000,0002) and, when the SCU assigns the instance UID, the
	// Affected SOP Instance UID (0000,1000); the attributes follow as the command's data set.
	CommandNCreateRQ CommandField = 0x0140
	// CommandNCreateRSP is the N-CREATE response command field (PS3.7 §10.1.5, pynetdicom N_CREATE_RSP
	// 0x8140). It echoes the Affected SOP Class/Instance UID of the created object (the SCP may assign
	// the instance UID when the SCU did not) and carries the status.
	CommandNCreateRSP CommandField = 0x8140
	// CommandNSetRQ is the N-SET request command field (PS3.7 §10.1.3, verified against pynetdicom
	// dimse_messages.py N_SET_RQ 0x0120). The normalised N-SET updates attributes of an existing
	// managed SOP Instance — for MPPS, advancing the Performed Procedure Step to COMPLETED or
	// DISCONTINUED. Unlike N-CREATE the N-SET references the target by Requested SOP Class UID
	// (0000,0003) and Requested SOP Instance UID (0000,1001), distinct from the C-service Affected
	// SOP Class/Instance UID fields, and the updated attributes follow as the command's data set.
	CommandNSetRQ CommandField = 0x0120
	// CommandNSetRSP is the N-SET response command field (PS3.7 §10.1.3, pynetdicom N_SET_RSP
	// 0x8120). It echoes the Affected SOP Class/Instance UID of the updated object and carries the
	// status.
	CommandNSetRSP CommandField = 0x8120
	// CommandNActionRQ is the N-ACTION request command field (PS3.7 §10.1.4, verified against
	// pynetdicom dimse_messages.py N_ACTION_RQ 0x0130). The normalised N-ACTION invokes an action on
	// an existing managed SOP Instance — for Storage Commitment, requesting commitment of a set of
	// SOP Instances on the well-known Storage Commitment Push Model instance. It references the target
	// by Requested SOP Class UID (0000,0003) and Requested SOP Instance UID (0000,1001), carries the
	// Action Type ID (0000,1008), and the action-information attributes follow as the command's data
	// set.
	CommandNActionRQ CommandField = 0x0130
	// CommandNActionRSP is the N-ACTION response command field (PS3.7 §10.1.4, pynetdicom N_ACTION_RSP
	// 0x8130). It echoes the Affected SOP Class/Instance UID and the Action Type ID and carries the
	// status; the commitment result itself follows asynchronously via N-EVENT-REPORT, not in this
	// response.
	CommandNActionRSP CommandField = 0x8130
	// CommandNEventReportRQ is the N-EVENT-REPORT request command field (PS3.7 §10.1.1, verified
	// against pynetdicom dimse_messages.py N_EVENT_REPORT_RQ 0x0100). The normalised N-EVENT-REPORT
	// reports an event about a managed SOP Instance — for Storage Commitment, the result of a prior
	// N-ACTION commitment request. It carries the Affected SOP Class UID (0000,0002), Affected SOP
	// Instance UID (0000,1000), and the Event Type ID (0000,1002); the event-information attributes
	// follow as the command's data set. The roles invert: the Storage Commitment SCP sends it to the
	// SCU, typically on a later association.
	CommandNEventReportRQ CommandField = 0x0100
	// CommandNEventReportRSP is the N-EVENT-REPORT response command field (PS3.7 §10.1.1, pynetdicom
	// N_EVENT_REPORT_RSP 0x8100). The N-EVENT-REPORT receiver returns it to acknowledge the report,
	// echoing the Affected SOP Class/Instance UID and the Event Type ID and carrying the status.
	CommandNEventReportRSP CommandField = 0x8100
	// CommandNGetRQ is the N-GET request command field (PS3.7 §10.1.2, verified against pynetdicom
	// dimse_messages.py N_GET_RQ 0x0110). The normalised N-GET reads attributes of an existing managed
	// SOP Instance — for Display System Management, the device's configuration; for MPPS Retrieve, a
	// performed procedure step. It references the target by Requested SOP Class UID (0000,0003) and
	// Requested SOP Instance UID (0000,1001), and MAY carry an Attribute Identifier List (0000,1005),
	// VR AT, naming which attributes to return; an absent or empty list requests every attribute. An
	// N-GET-RQ never carries a data set (CommandDataSetType 0x0101) — the requested attributes are
	// named in the command set, not a payload.
	CommandNGetRQ CommandField = 0x0110
	// CommandNGetRSP is the N-GET response command field (PS3.7 §10.1.2, pynetdicom N_GET_RSP 0x8110).
	// It echoes the Affected SOP Class UID (0000,0002) and Affected SOP Instance UID (0000,1000) of the
	// object read, carries the status, and — on success — carries the returned attribute list as the
	// command's data set (CommandDataSetType present).
	CommandNGetRSP CommandField = 0x8110
	// CommandNDeleteRQ is the N-DELETE request command field (PS3.7 §10.1.6, verified against
	// pynetdicom dimse_messages.py N_DELETE_RQ 0x0150). The normalised N-DELETE removes an existing
	// managed SOP Instance. It references the target by Requested SOP Class UID (0000,0003) and
	// Requested SOP Instance UID (0000,1001) and carries no data set (CommandDataSetType 0x0101).
	CommandNDeleteRQ CommandField = 0x0150
	// CommandNDeleteRSP is the N-DELETE response command field (PS3.7 §10.1.6, pynetdicom N_DELETE_RSP
	// 0x8150). It echoes the Affected SOP Class UID (0000,0002) and Affected SOP Instance UID
	// (0000,1000) of the deleted object, carries the status, and carries no data set.
	CommandNDeleteRSP CommandField = 0x8150
)

// Priority is the DIMSE operation priority (0000,0700), a US value (PS3.7 §10.3.1). The wire
// values are not ordered numerically: medium is 0x0000, high 0x0001, low 0x0002 (verified against
// pynetdicom DIMSE priority constants).
type Priority uint16

const (
	// PriorityMedium is the default operation priority (0x0000).
	PriorityMedium Priority = 0x0000
	// PriorityHigh requests expedited handling (0x0001).
	PriorityHigh Priority = 0x0001
	// PriorityLow requests deferred handling (0x0002).
	PriorityLow Priority = 0x0002
)

// commandResponseBit marks a command field as a response (PS3.7 §9.1: the high bit set).
const commandResponseBit uint16 = 0x8000

// Command Data Set Type values (0000,0800), a US (PS3.7 §10.3.6). A value other than
// CommandDataSetNotPresent means a data set follows the command set in the message.
const (
	// CommandDataSetPresent indicates a data set follows the command (any value != 0x0101).
	CommandDataSetPresent uint16 = 0x0000
	// CommandDataSetNotPresent (0x0101) indicates no data set follows; a C-ECHO carries none.
	CommandDataSetNotPresent uint16 = 0x0101
)

// Command-set element tags (PS3.7 §10.3, group 0000). The command set is always encoded in
// Implicit VR Little Endian, so the VR is implied by the command dictionary, not the wire. The
// command dictionary is separate from the PS3.6 data dictionary the dicom package ships (which
// has no group-0000 entries), so it is held here as commandVR.
var (
	tagCommandGroupLength        = dicom.NewTag(0x0000, 0x0000) // UL
	tagAffectedSOPClassUID       = dicom.NewTag(0x0000, 0x0002) // UI
	tagRequestedSOPClassUID      = dicom.NewTag(0x0000, 0x0003) // UI
	tagCommandField              = dicom.NewTag(0x0000, 0x0100) // US
	tagMessageID                 = dicom.NewTag(0x0000, 0x0110) // US
	tagMessageIDBeingRespondedTo = dicom.NewTag(0x0000, 0x0120) // US
	tagEventTypeID               = dicom.NewTag(0x0000, 0x1002) // US
	tagAttributeIdentifierList   = dicom.NewTag(0x0000, 0x1005) // AT
	tagActionTypeID              = dicom.NewTag(0x0000, 0x1008) // US
	tagMoveDestination           = dicom.NewTag(0x0000, 0x0600) // AE
	tagPriority                  = dicom.NewTag(0x0000, 0x0700) // US
	tagCommandDataSetType        = dicom.NewTag(0x0000, 0x0800) // US
	tagStatus                    = dicom.NewTag(0x0000, 0x0900) // US
	tagAffectedSOPInstanceUID    = dicom.NewTag(0x0000, 0x1000) // UI
	tagRequestedSOPInstanceUID   = dicom.NewTag(0x0000, 0x1001) // UI
	tagNumRemainingSubOps        = dicom.NewTag(0x0000, 0x1020) // US
	tagNumCompletedSubOps        = dicom.NewTag(0x0000, 0x1021) // US
	tagNumFailedSubOps           = dicom.NewTag(0x0000, 0x1022) // US
	tagNumWarningSubOps          = dicom.NewTag(0x0000, 0x1023) // US
	tagMoveOriginatorAETitle     = dicom.NewTag(0x0000, 0x1030) // AE
	tagMoveOriginatorMessageID   = dicom.NewTag(0x0000, 0x1031) // US
)

// commandVR is the Value Representation each group-0000 command element carries in the DICOM
// Command Dictionary (PS3.7 §E.1, verified against pydicom _dicom_dict.py). Although the command
// set is encoded Implicit VR LE — so the VR is not written on the wire — the encoder selects the
// padding and width by VR: a UI value NUL-pads to even length, an AE value space-pads, a US is two
// bytes, a UL four. Giving Move Destination (0000,0600) its dictionary VR AE rather than UI was
// the DIMSE-007 fix (the prototype NUL-padded an AE field).
var commandVR = map[dicom.Tag]dicom.VR{
	tagCommandGroupLength:        dicom.VRUL,
	tagAffectedSOPClassUID:       dicom.VRUI,
	tagRequestedSOPClassUID:      dicom.VRUI,
	tagCommandField:              dicom.VRUS,
	tagMessageID:                 dicom.VRUS,
	tagMessageIDBeingRespondedTo: dicom.VRUS,
	tagEventTypeID:               dicom.VRUS,
	tagAttributeIdentifierList:   dicom.VRAT,
	tagActionTypeID:              dicom.VRUS,
	tagMoveDestination:           dicom.VRAE,
	tagPriority:                  dicom.VRUS,
	tagCommandDataSetType:        dicom.VRUS,
	tagStatus:                    dicom.VRUS,
	tagAffectedSOPInstanceUID:    dicom.VRUI,
	tagRequestedSOPInstanceUID:   dicom.VRUI,
	tagNumRemainingSubOps:        dicom.VRUS,
	tagNumCompletedSubOps:        dicom.VRUS,
	tagNumFailedSubOps:           dicom.VRUS,
	tagNumWarningSubOps:          dicom.VRUS,
	tagMoveOriginatorAETitle:     dicom.VRAE,
	tagMoveOriginatorMessageID:   dicom.VRUS,
}

// CommandSet is a decoded DIMSE command (PS3.7 §6.3.1): the elements of group 0000 that carry
// the command type, message identifiers, the affected SOP Class, the data-set-present flag, and
// (on a response) the status. It is always encoded as Implicit VR Little Endian. This minimal
// model carries the fields a C-ECHO exercises; later services extend it (Increment 5).
type CommandSet struct {
	CommandField              CommandField
	MessageID                 uint16
	MessageIDBeingRespondedTo uint16
	AffectedSOPClassUID       dicom.UID
	AffectedSOPInstanceUID    dicom.UID
	// RequestedSOPClassUID (0000,0003) and RequestedSOPInstanceUID (0000,1001) reference the existing
	// managed SOP Instance a normalised N-SET (and the other DIMSE-N operations that act on an
	// existing object) targets — distinct from the Affected SOP Class/Instance UID a C-service or an
	// N-CREATE carries (PS3.7 §10.3.4, §10.3.5). They are empty on a C-service command and on an
	// N-CREATE; CommandSet.elements() emits each only when non-empty.
	RequestedSOPClassUID    dicom.UID
	RequestedSOPInstanceUID dicom.UID
	// ActionTypeID is the Action Type ID (0000,1008), VR US, an N-ACTION request/response field
	// naming which action is invoked (PS3.7 §10.3.7) — for Storage Commitment, action type 1
	// "Request Storage Commitment". EventTypeID is the Event Type ID (0000,1002), VR US, an
	// N-EVENT-REPORT field naming which event is reported (PS3.7 §10.3.8) — for Storage Commitment,
	// event type 1 (all committed) or 2 (failures exist). HasActionTypeID/HasEventTypeID distinguish a
	// present zero value from an absent element, and gate emission so a C-service command carries
	// neither.
	HasActionTypeID bool
	ActionTypeID    uint16
	HasEventTypeID  bool
	EventTypeID     uint16
	// AttributeIdentifierList is the Attribute Identifier List (0000,1005), VR AT, an N-GET-RQ field
	// naming which attributes of the managed SOP Instance the SCU wants returned (PS3.7 §10.3.2). Each
	// entry is a DICOM Attribute Tag encoded as four bytes (group then element, little-endian). It is
	// optional (Type 2): an empty list requests every attribute the SCP chooses to return. The slice is
	// nil on every command other than an N-GET-RQ, and CommandSet.elements() emits the element only when
	// the slice is non-empty.
	AttributeIdentifierList []dicom.Tag
	CommandDataSetType      uint16
	// Priority is the operation priority (0000,0700); present on data-bearing requests (C-STORE,
	// C-FIND, C-GET, C-MOVE). HasPriority distinguishes a present medium priority (0x0000) from an
	// absent element, since PriorityMedium is the zero value.
	HasPriority bool
	Priority    Priority
	// MoveDestination is the C-MOVE destination AE Title (0000,0600), VR AE. It is empty on a
	// C-STORE-RQ (which does not carry it); the field exists so the command-set encoder exercises
	// a VR-AE element (the DIMSE-007 regression).
	MoveDestination AETitle
	// MoveOriginatorAETitle (0000,1030) and MoveOriginatorMessageID (0000,1031) propagate the
	// originating C-MOVE/C-GET when a C-STORE-RQ is a sub-operation (PS3.7 §9.1.1). HasMoveOriginator
	// gates their presence; an everyday C-STORE carries neither.
	MoveOriginatorAETitle   AETitle
	MoveOriginatorMessageID uint16
	HasMoveOriginator       bool
	// HasStatus distinguishes a present zero status (0x0000 Success) from an absent one; the
	// status element is present only on responses.
	HasStatus bool
	Status    uint16
	// The four sub-operation counts (0000,1020–0000,1023), VR US, carried by a C-MOVE-RSP and a
	// C-GET-RSP — Remaining/Completed/Failed/Warning sub-operations (PS3.7 §9.1.4). HasSubOpCounts
	// gates their presence: a C-MOVE/C-GET-RQ carries none, every C-MOVE/C-GET-RSP (Pending and
	// terminal) carries them, and they distinguish a present zero count from an absent element just
	// as HasPriority/HasStatus do.
	//
	// NumberOfRemainingSubOperations (0000,1020) is required in a Pending response and SHALL be
	// absent on the terminal response (PS3.4 C.4.2.1.6 / C.4.3.1.5). A responder that does not know
	// the count of outstanding sub-operations cannot state it. OmitRemainingSubOp suppresses just that element on encode while
	// the other three counts are still emitted, so a responder that streams matches without a
	// pre-count reports honest Completed/Failed/Warning tallies rather than a misleading Remaining of
	// zero. On decode, HasRemainingSubOp records whether the element was actually present, so a reader
	// can tell an unknown/omitted Remaining apart from a genuine zero.
	HasSubOpCounts         bool
	OmitRemainingSubOp     bool
	HasRemainingSubOp      bool
	RemainingSubOperations uint16
	CompletedSubOperations uint16
	FailedSubOperations    uint16
	WarningSubOperations   uint16
}

// IsResponse reports whether the command field has its response bit (0x8000) set.
func (cs CommandSet) IsResponse() bool { return uint16(cs.CommandField)&commandResponseBit != 0 }

// usesRespondedToMessageID reports whether the command set carries Message ID Being Responded To
// (0000,0120) rather than Message ID (0000,0110). Every response does; so does a C-CANCEL-RQ, which
// references the operation being cancelled by its Message ID Being Responded To even though it has
// no response bit (PS3.7 §9.3.2.3).
func (cs CommandSet) usesRespondedToMessageID() bool {
	return cs.IsResponse() || cs.CommandField == CommandCCancelRQ
}

// HasDataSet reports whether the command declares a data set follows (CommandDataSetType is any
// value other than 0x0101). A C-ECHO never carries one.
func (cs CommandSet) HasDataSet() bool { return cs.CommandDataSetType != CommandDataSetNotPresent }

// commandElement is one group-0000 element awaiting encoding: its tag and its value bytes. The
// VR is implicit (the command set is always Implicit VR LE), so only a 4-byte length precedes
// the value on the wire.
type commandElement struct {
	tag   dicom.Tag
	value []byte
}

// Encode serialises the command set as Implicit VR Little Endian (PS3.7 §6.3.1). Elements are
// emitted in strictly increasing tag order, and Command Group Length (0000,0000) is computed
// over the bytes of every following element and written first — so its value is computed last
// even though it is encoded at the front (Codex DIMSE-006/007 build discipline). A C-ECHO
// command set carries no data set, so no fragmentation is exercised here.
func (cs CommandSet) Encode() ([]byte, error) {
	elements := cs.elements()
	sort.Slice(elements, func(i, j int) bool { return elements[i].tag < elements[j].tag })

	var body bytes.Buffer
	for _, e := range elements {
		if err := writeImplicitVRElement(&body, e.tag, e.value); err != nil {
			return nil, err
		}
	}

	// Command Group Length is the byte length of the encoded command set EXCLUDING the
	// group-length element itself (PS3.7 §10.3.1). Compute it over body, then prepend it.
	var out bytes.Buffer
	groupLength := make([]byte, 4)
	binary.LittleEndian.PutUint32(groupLength, uint32(body.Len())) // #nosec G115 -- a command set is a handful of fixed-width/short elements (PS3.7 §9-10), far below the 32-bit field
	if err := writeImplicitVRElement(&out, tagCommandGroupLength, groupLength); err != nil {
		return nil, err
	}
	if _, err := out.Write(body.Bytes()); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// elements builds the non-group-length elements this command set carries, each with its
// dictionary VR's wire encoding. Only the elements relevant to the present command type are
// emitted: the message-id on requests, the message-id-being-responded-to and status on
// responses.
func (cs CommandSet) elements() []commandElement {
	var es []commandElement
	if cs.AffectedSOPClassUID != "" {
		es = append(es, encodeCommandString(tagAffectedSOPClassUID, string(cs.AffectedSOPClassUID)))
	}
	if cs.RequestedSOPClassUID != "" {
		es = append(es, encodeCommandString(tagRequestedSOPClassUID, string(cs.RequestedSOPClassUID)))
	}
	es = append(es, encodeCommandUS(tagCommandField, uint16(cs.CommandField)))
	if cs.usesRespondedToMessageID() {
		es = append(es, encodeCommandUS(tagMessageIDBeingRespondedTo, cs.MessageIDBeingRespondedTo))
	} else {
		es = append(es, encodeCommandUS(tagMessageID, cs.MessageID))
	}
	if cs.MoveDestination != "" {
		es = append(es, encodeCommandString(tagMoveDestination, string(cs.MoveDestination)))
	}
	if cs.HasPriority {
		es = append(es, encodeCommandUS(tagPriority, uint16(cs.Priority)))
	}
	es = append(es, encodeCommandUS(tagCommandDataSetType, cs.CommandDataSetType))
	if cs.HasStatus {
		es = append(es, encodeCommandUS(tagStatus, cs.Status))
	}
	if cs.AffectedSOPInstanceUID != "" {
		es = append(es, encodeCommandString(tagAffectedSOPInstanceUID, string(cs.AffectedSOPInstanceUID)))
	}
	if cs.RequestedSOPInstanceUID != "" {
		es = append(es, encodeCommandString(tagRequestedSOPInstanceUID, string(cs.RequestedSOPInstanceUID)))
	}
	if cs.HasEventTypeID {
		es = append(es, encodeCommandUS(tagEventTypeID, cs.EventTypeID))
	}
	if cs.HasActionTypeID {
		es = append(es, encodeCommandUS(tagActionTypeID, cs.ActionTypeID))
	}
	if len(cs.AttributeIdentifierList) > 0 {
		es = append(es, encodeCommandAT(tagAttributeIdentifierList, cs.AttributeIdentifierList))
	}
	if cs.HasSubOpCounts {
		// Omit NumberOfRemainingSubOperations when the responder does not know the outstanding count
		// (a handler without RetrieveCounter) and on the terminal response (PS3.4 C.4.2.1.6).
		if !cs.OmitRemainingSubOp {
			es = append(es, encodeCommandUS(tagNumRemainingSubOps, cs.RemainingSubOperations))
		}
		es = append(es, encodeCommandUS(tagNumCompletedSubOps, cs.CompletedSubOperations))
		es = append(es, encodeCommandUS(tagNumFailedSubOps, cs.FailedSubOperations))
		es = append(es, encodeCommandUS(tagNumWarningSubOps, cs.WarningSubOperations))
	}
	if cs.HasMoveOriginator {
		es = append(es, encodeCommandString(tagMoveOriginatorAETitle, string(cs.MoveOriginatorAETitle)))
		es = append(es, encodeCommandUS(tagMoveOriginatorMessageID, cs.MoveOriginatorMessageID))
	}
	return es
}

// encodeCommandUS encodes a US (or UL, for the group-length element) command value at tag, taking
// the width from the command dictionary VR so a UL is four bytes and a US two.
func encodeCommandUS(tag dicom.Tag, v uint16) commandElement {
	if commandVR[tag] == dicom.VRUL {
		b := make([]byte, 4)
		binary.LittleEndian.PutUint32(b, uint32(v))
		return commandElement{tag, b}
	}
	return commandElement{tag, encodeUS(v)}
}

// encodeCommandString encodes a string command value at tag, padding per its command dictionary
// VR: a UI value NUL-pads to even length, an AE value space-pads (the DIMSE-007 distinction).
func encodeCommandString(tag dicom.Tag, s string) commandElement {
	if commandVR[tag] == dicom.VRAE {
		return commandElement{tag, encodeAE(s)}
	}
	return commandElement{tag, encodeUI(s)}
}

// DecodeCommandSet parses an Implicit VR Little Endian command set. It tolerates command
// elements it does not model (skipping their values) so a peer's optional elements (e.g.
// ErrorComment) do not fail the decode. A value length exceeding the bytes remaining is a
// truncation, surfaced as an error (PRD §9.2/§9.3).
func DecodeCommandSet(data []byte) (CommandSet, error) {
	var cs CommandSet
	r := bytes.NewReader(data)
	for r.Len() > 0 {
		var hdr [8]byte
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return CommandSet{}, &ProtocolError{
				State:  Sta6,
				Detail: "command set truncated reading element header: " + err.Error(),
			}
		}
		tag := dicom.NewTag(binary.LittleEndian.Uint16(hdr[0:2]), binary.LittleEndian.Uint16(hdr[2:4]))
		vlen := binary.LittleEndian.Uint32(hdr[4:8])
		if int64(vlen) > int64(r.Len()) {
			return CommandSet{}, &ProtocolError{
				State:  Sta6,
				Detail: fmt.Sprintf("command element %s value length %d exceeds %d bytes remaining", tag, vlen, r.Len()),
			}
		}
		value := make([]byte, vlen)
		if _, err := io.ReadFull(r, value); err != nil {
			return CommandSet{}, &ProtocolError{
				State:  Sta6,
				Detail: "command set truncated reading element value: " + err.Error(),
			}
		}
		cs.applyElement(tag, value)
	}
	return cs, nil
}

// applyElement folds one decoded element into the command set. Unmodelled tags are ignored.
func (cs *CommandSet) applyElement(tag dicom.Tag, value []byte) {
	switch tag {
	case tagAffectedSOPClassUID:
		cs.AffectedSOPClassUID = dicom.UID(decodeUI(value))
	case tagRequestedSOPClassUID:
		cs.RequestedSOPClassUID = dicom.UID(decodeUI(value))
	case tagCommandField:
		cs.CommandField = CommandField(decodeUS(value))
	case tagMessageID:
		cs.MessageID = decodeUS(value)
	case tagMessageIDBeingRespondedTo:
		cs.MessageIDBeingRespondedTo = decodeUS(value)
	case tagMoveDestination:
		cs.MoveDestination = AETitle(decodeAE(value))
	case tagPriority:
		cs.HasPriority = true
		cs.Priority = Priority(decodeUS(value))
	case tagCommandDataSetType:
		cs.CommandDataSetType = decodeUS(value)
	case tagStatus:
		cs.HasStatus = true
		cs.Status = decodeUS(value)
	case tagAffectedSOPInstanceUID:
		cs.AffectedSOPInstanceUID = dicom.UID(decodeUI(value))
	case tagRequestedSOPInstanceUID:
		cs.RequestedSOPInstanceUID = dicom.UID(decodeUI(value))
	case tagEventTypeID:
		cs.HasEventTypeID = true
		cs.EventTypeID = decodeUS(value)
	case tagActionTypeID:
		cs.HasActionTypeID = true
		cs.ActionTypeID = decodeUS(value)
	case tagAttributeIdentifierList:
		cs.AttributeIdentifierList = decodeAT(value)
	case tagNumRemainingSubOps:
		cs.HasSubOpCounts = true
		cs.HasRemainingSubOp = true
		cs.RemainingSubOperations = decodeUS(value)
	case tagNumCompletedSubOps:
		cs.HasSubOpCounts = true
		cs.CompletedSubOperations = decodeUS(value)
	case tagNumFailedSubOps:
		cs.HasSubOpCounts = true
		cs.FailedSubOperations = decodeUS(value)
	case tagNumWarningSubOps:
		cs.HasSubOpCounts = true
		cs.WarningSubOperations = decodeUS(value)
	case tagMoveOriginatorAETitle:
		cs.HasMoveOriginator = true
		cs.MoveOriginatorAETitle = AETitle(decodeAE(value))
	case tagMoveOriginatorMessageID:
		cs.MoveOriginatorMessageID = decodeUS(value)
	}
}

// writeImplicitVRElement writes one element in Implicit VR Little Endian: group(2) element(2)
// length(4) value (PS3.5 §7.1.3).
func writeImplicitVRElement(w io.Writer, tag dicom.Tag, value []byte) error {
	var hdr [8]byte
	binary.LittleEndian.PutUint16(hdr[0:2], tag.Group())
	binary.LittleEndian.PutUint16(hdr[2:4], tag.Element())
	binary.LittleEndian.PutUint32(hdr[4:8], uint32(len(value))) // #nosec G115 -- command-set element values are fixed-width or short strings (PS3.7 §9-10)
	if _, err := w.Write(hdr[:]); err != nil {
		return fmt.Errorf("dimse: write command element %s header: %w", tag, err)
	}
	if _, err := w.Write(value); err != nil {
		return fmt.Errorf("dimse: write command element %s value: %w", tag, err)
	}
	return nil
}

// encodeUS encodes a US (unsigned short) value as little-endian.
func encodeUS(v uint16) []byte {
	b := make([]byte, 2)
	binary.LittleEndian.PutUint16(b, v)
	return b
}

// decodeUS decodes a US value, tolerating a short or absent value as zero.
func decodeUS(b []byte) uint16 {
	if len(b) < 2 {
		return 0
	}
	return binary.LittleEndian.Uint16(b)
}

// encodeCommandAT encodes an AT (Attribute Tag) command value at tag: each tag is four bytes — the
// group as a little-endian US then the element as a little-endian US (PS3.5 §6.2, the AT VR). The
// Attribute Identifier List (0000,1005) an N-GET-RQ carries is a list of such tags naming which
// attributes to return.
func encodeCommandAT(tag dicom.Tag, tags []dicom.Tag) commandElement {
	b := make([]byte, 0, len(tags)*4)
	for _, t := range tags {
		var entry [4]byte
		binary.LittleEndian.PutUint16(entry[0:2], t.Group())
		binary.LittleEndian.PutUint16(entry[2:4], t.Element())
		b = append(b, entry[:]...)
	}
	return commandElement{tag, b}
}

// decodeAT decodes an AT value into the list of Attribute Tags it carries. Each tag is four bytes
// (group then element, little-endian); a trailing partial entry (a non-multiple-of-four length from
// a non-conformant peer) is ignored rather than misread.
func decodeAT(b []byte) []dicom.Tag {
	n := len(b) / 4
	if n == 0 {
		return nil
	}
	tags := make([]dicom.Tag, 0, n)
	for i := 0; i < n*4; i += 4 {
		group := binary.LittleEndian.Uint16(b[i : i+2])
		element := binary.LittleEndian.Uint16(b[i+2 : i+4])
		tags = append(tags, dicom.NewTag(group, element))
	}
	return tags
}

// encodeUI encodes a UI (UID) value, padding to an even length with a trailing NUL as PS3.5
// §6.2 requires for UI values.
func encodeUI(s string) []byte {
	b := []byte(s)
	if len(b)%2 != 0 {
		b = append(b, 0x00)
	}
	return b
}

// decodeUI decodes a UI value, trimming the PS3.5 NUL/space padding.
func decodeUI(b []byte) string {
	return string(bytes.TrimRight(b, "\x00 "))
}

// encodeAE encodes an AE (Application Entity title), padding to an even length with a trailing
// space as PS3.5 §6.2 requires for AE values — never a NUL, which is the UI/UID pad (the DIMSE-007
// distinction: Move Destination is VR AE, so it is space-padded).
func encodeAE(s string) []byte {
	b := []byte(s)
	if len(b)%2 != 0 {
		b = append(b, ' ')
	}
	return b
}

// decodeAE decodes an AE value, trimming the PS3.5 leading/trailing space padding.
func decodeAE(b []byte) string {
	return string(bytes.TrimSpace(b))
}
