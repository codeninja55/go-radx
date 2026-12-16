package dimse

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/codeninja55/go-radx/dicom"
	"github.com/codeninja55/go-radx/dimse/acse"
	"github.com/codeninja55/go-radx/dimse/dul"
	"github.com/codeninja55/go-radx/dimse/pdu"
)

// dispatchAssociation negotiates one inbound association and then dispatches its DIMSE operations
// until the peer releases, aborts, or the transport closes. It is the per-association handler the
// Server runs in a tracked goroutine for each accepted connection.
//
// Negotiation runs through acse.Accept, the single owner of acceptor-side association establishment
// (the architect's DUL-ownership decision): it reads the A-ASSOCIATE-RQ, enforces the configured
// AE-title policy (rejecting at negotiation with an A-ASSOCIATE-RJ on a mismatch), matches the
// proposed presentation contexts against supported, and replies A-ASSOCIATE-AC. A rejected or
// faulted negotiation returns the acse error; the caller closes the connection.
//
// Once established, every inbound read goes through dul.DriveInbound against the acceptor's own
// StateMachine so the provider A-ABORT on an unexpected/invalid PDU and the clean-close distinction
// are never reimplemented. A received DIMSE message (P-DATA-TF stream) is routed by command field
// to the Echo or Store dispatch primitive; an A-RELEASE-RQ completes the graceful release; an
// A-ABORT or an orderly transport close ends the association cleanly.
//
// The negotiation read (acse.Accept) is bounded by acseTimeout (the AE's association-negotiation
// bound) when it is positive: a peer that opens TCP, acquires a capacity slot, but NEVER sends the
// A-ASSOCIATE-RQ must not hold the slot (and a goroutine) until Shutdown — a slot-exhaustion DoS in
// the negotiation phase (P1 adversarial review). On the timeout acse.Accept returns a deadline
// error, this returns it, the connection is closed, and the Server releases the slot.
//
// Each post-negotiation inbound read is bounded by networkTimeout (the AE's idle-association bound)
// when it is positive: a peer that completes negotiation then sends nothing must not hold a capacity
// slot and a goroutine forever (a slot-exhaustion DoS — Codex/concurrency review). On the timeout
// the read returns context.DeadlineExceeded, the association ends, and the Server releases the slot.
//
// A C-STORE whose data set cannot be decoded is answered with a 0xC210 C-STORE-RSP ("Error: Cannot
// understand" range, PS3.4 Table B.2-1), or 0xA700 when decoding stopped at a configured size limit,
// and the association continues. Any other fault after
// establishment that the DUL has not already aborted is ended with an A-ABORT (PS3.8 §9.3.8) before
// the transport closes, so the peer learns the association failed rather than seeing a bare close.
// Every such fault is passed to sink. Negotiation failures, timeouts and cancellation are not
// reported.
//
// A panic in a handler or negotiation hook on this goroutine (or relayed to it by the match pump) is
// recovered here, once per association: it is reported as a *HandlerPanicError with the identity of
// the operation being served (zero before negotiation completes), the peer receives an A-ABORT, and
// only this association ends. The deferred recover is set up once per association, not per message.
func dispatchAssociation(ctx context.Context, conn *dul.Conn, params acse.AcceptParams, acseTimeout, networkTimeout time.Duration, limits receiveLimits, h any, move moveSupport, sink faultSink) (err error) {
	var acc *acse.Acceptor
	var serving ServerErrorInfo
	defer func() {
		if r := recover(); r != nil {
			hp := newHandlerPanicError(r)
			sink.reportFault(hp, serving)
			abortAfterPanic(ctx, conn, acc, acseTimeout)
			err = hp
		}
	}()
	report := sink.reportFault

	negotiateCtx := ctx
	if acseTimeout > 0 {
		var cancel context.CancelFunc
		negotiateCtx, cancel = context.WithTimeout(ctx, acseTimeout)
		defer cancel()
	}
	acc, err = acse.Accept(negotiateCtx, conn, params)
	if err != nil {
		return err
	}
	calling := AETitle(acc.CallingAETitle())
	called := AETitle(acc.CalledAETitle())
	resolveTS := acceptedTransferSyntaxResolver(acc)
	infoFor := func(cmd CommandSet) ServerErrorInfo {
		// N-GET, N-SET, N-ACTION and N-DELETE name their SOP Class in Requested, not Affected.
		sopClass := cmd.AffectedSOPClassUID
		if sopClass == "" {
			sopClass = cmd.RequestedSOPClassUID
		}
		return ServerErrorInfo{
			CallingAETitle: calling,
			CalledAETitle:  called,
			SOPClassUID:    dicom.SOPClassUID(sopClass),
			MessageID:      cmd.MessageID,
		}
	}
	serving = ServerErrorInfo{CallingAETitle: calling, CalledAETitle: called}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		cmd, ds, pcID, kind, err := readInbound(ctx, acc, networkTimeout, resolveTS, limits)
		if err != nil {
			if de, ok := errors.AsType[*DataSetDecodeError](err); ok && cmd.CommandField == CommandCStoreRQ {
				if rerr := refuseUndecodableStore(ctx, acc, h, cmd, pcID, de); rerr != nil {
					return abortOnFault(ctx, acc, networkTimeout, rerr, infoFor(cmd), report)
				}
				report(de, infoFor(cmd))
				continue
			}
			return abortOnFault(ctx, acc, networkTimeout, err, infoFor(cmd), report)
		}
		switch kind {
		case inboundReleased:
			// CompleteRelease sends the A-RELEASE-RP then awaits the peer's orderly transport close (a
			// final inbound read). A peer that sends A-RELEASE-RQ then HOLDS the TCP open would block
			// that read forever, holding the capacity slot and goroutine until Shutdown — a
			// slot-exhaustion DoS in the release phase (P1 adversarial review). Bound the await-close
			// read by networkTimeout: it is an idle wait for the peer to close, the same idle-bound the
			// post-negotiation reads use.
			releaseCtx := ctx
			if networkTimeout > 0 {
				var cancel context.CancelFunc
				releaseCtx, cancel = context.WithTimeout(ctx, networkTimeout)
				defer cancel()
			}
			return acc.CompleteRelease(releaseCtx)
		case inboundAborted, inboundClosed:
			// The peer aborted or closed the transport in an orderly way; the association is over.
			return conn.Close()
		case inboundMessage:
			serving = infoFor(cmd)
			if derr := dispatchMessage(ctx, acc, h, move, limits, sink, cmd, ds, pcID, calling, called); derr != nil {
				return abortOnFault(ctx, acc, networkTimeout, derr, infoFor(cmd), report)
			}
		}
	}
}

// abortAfterPanic sends a service-user A-ABORT (PS3.8 Table 9-26: source 0, reason 0) after a
// recovered panic. Once negotiation has completed it goes through the acceptor so the state machine
// records the abort. A panic during negotiation (an authorizer or authenticator hook) happens after
// the A-ASSOCIATE-RQ was read and before any reply, where an A-ABORT is also valid (PS3.8 AA-1), so
// the PDU is written directly. The write is bounded by acseTimeout, or by defaultFaultIOTimeout when
// that is 0, so a peer that has stopped reading cannot hold the goroutine; the caller closes the
// connection.
func abortAfterPanic(ctx context.Context, conn *dul.Conn, acc *acse.Acceptor, acseTimeout time.Duration) {
	ctx, cancel := faultIOContext(ctx, acseTimeout)
	defer cancel()
	if acc != nil {
		_ = acc.Abort(ctx)
		return
	}
	_ = conn.WritePDU(ctx, &pdu.Abort{Source: pdu.AbortSourceServiceUser, Reason: pdu.AbortReasonNotSpecified})
}

// abortOnFault ends an established association that faulted, reports the fault, and returns err.
// It sends a service-user A-ABORT only while the machine is still in Sta6: a fault DriveInbound
// detected has already sent the provider A-ABORT and left Sta6, so no second abort follows. A
// context error (Shutdown, or the idle network timeout) is returned unchanged and unreported, so
// those paths keep closing the transport as before. The abort write is bounded (see
// faultIOContext) so a peer that stops reading cannot hold the goroutine.
func abortOnFault(ctx context.Context, acc *acse.Acceptor, networkTimeout time.Duration, err error, info ServerErrorInfo, report func(error, ServerErrorInfo)) error {
	if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if acc.Machine().CurrentState() == Sta6 {
		abortCtx, cancel := faultIOContext(ctx, networkTimeout)
		_ = acc.Abort(abortCtx)
		cancel()
	}
	report(err, info)
	return err
}

// defaultFaultIOTimeout bounds I/O the Server performs only because something went wrong (an
// A-ABORT after a fault or a panic, or reading an over-limit peer's A-ASSOCIATE-RQ to reject it)
// when the AE has no timeout configured for it. An A-ABORT is a few bytes and blocks only when the
// peer has stopped reading; an A-ASSOCIATE-RQ follows the connection at once. Nothing is gained by
// waiting longer in either case.
const defaultFaultIOTimeout = 2 * time.Second

// faultIOContext derives the context for fault-path I/O: bounded by configured when it is positive,
// otherwise by defaultFaultIOTimeout, so the I/O never blocks indefinitely.
func faultIOContext(ctx context.Context, configured time.Duration) (context.Context, context.CancelFunc) {
	if configured <= 0 {
		configured = defaultFaultIOTimeout
	}
	return context.WithTimeout(ctx, configured)
}

// refuseUndecodableStore answers a C-STORE-RQ whose data set was not decoded with the failure status
// storeRefusalStatus picks: 0xA700 when decoding stopped at a configured size limit, otherwise
// 0xC210, in the "Error: Cannot understand" Cxxx range of PS3.4 Table B.2-1 (the code pynetdicom uses
// for a data set it could not decode). The whole message has been read, so the association stays in
// step and can carry further operations. The checks run in the order the decodable path runs them: a
// handler that does not store gets 0x0122 "Refused: SOP Class Not Supported" as a decodable C-STORE
// would, because the data set is irrelevant to that refusal; and a C-STORE on a context negotiated
// for another SOP Class is still a fault.
func refuseUndecodableStore(ctx context.Context, acc *acse.Acceptor, h any, cmd CommandSet, pcID uint8, de *DataSetDecodeError) error {
	if _, ok := h.(StoreHandler); !ok {
		return refuseUnsupportedStore(ctx, acc, cmd, pcID)
	}
	if err := validateStoreContext(cmd, pcID, acceptedAbstractSyntaxResolver(acc), acc.Machine().CurrentState()); err != nil {
		return err
	}
	rsp := CommandSet{
		CommandField:              CommandCStoreRSP,
		MessageIDBeingRespondedTo: cmd.MessageID,
		AffectedSOPClassUID:       cmd.AffectedSOPClassUID,
		AffectedSOPInstanceUID:    cmd.AffectedSOPInstanceUID,
		CommandDataSetType:        CommandDataSetNotPresent,
		HasStatus:                 true,
		Status:                    storeRefusalStatus(de).Code,
	}
	return sendCommand(ctx, acc.Conn(), acc.Machine(), pcID, rsp)
}

// undefinedLengthMarker is the 0xFFFFFFFF length value that marks an undefined length (PS3.5 7.1).
const undefinedLengthMarker = 0xFFFFFFFF

// storeRefusalStatus picks the C-STORE failure status for a data set that was not decoded. Decoding
// that stopped at a configured size limit (an element over WithMaxElementLen, or a Deflated data set
// inflating past WithMaxInflatedBytes) is a resource refusal: 0xA700 "Refused: Out of Resources"
// (PS3.4 Table B.2-1). Everything else is 0xC210, a data set that could not be decoded. The dicom
// decoder reports an undefined length where none is allowed as an element-length limit error; that
// is malformed input, not a size refusal, so it stays 0xC210.
func storeRefusalStatus(de *DataSetDecodeError) Status {
	lim, ok := errors.AsType[*dicom.LimitExceededError](de)
	if !ok {
		return StatusStoreDecodeFailure
	}
	switch {
	case lim.Kind == "element-length" && lim.Actual != undefinedLengthMarker:
		return StatusStoreOutOfResources
	case lim.Kind == "inflated-bytes":
		return StatusStoreOutOfResources
	default:
		return StatusStoreDecodeFailure
	}
}

// inboundKind classifies what readInbound observed on the association.
type inboundKind uint8

const (
	inboundMessage  inboundKind = iota // a complete DIMSE message (command + optional dataset)
	inboundReleased                    // an A-RELEASE-RQ: the peer requested a graceful release
	inboundAborted                     // an A-ABORT: the peer aborted the association
	inboundClosed                      // an orderly transport close before any further operation
)

// readInbound reads the next inbound event on an established acceptor association. It reads PDUs
// through dul.DriveInbound (the shared inbound hardening) and either reassembles a complete DIMSE
// message from one or more P-DATA-TF PDUs, or reports an A-RELEASE-RQ / A-ABORT / orderly close.
// A protocol violation surfaces as a typed error (DriveInbound has already sent the provider
// A-ABORT); a clean io.EOF reports inboundClosed. A message whose command set decoded but whose
// data set did not returns that command and its context ID with a *DataSetDecodeError, so the
// caller can answer it.
//
// When networkTimeout is positive it bounds EACH inbound PDU read individually — it is the AE's
// IDLE-association bound, not a cap on the whole message. The timeout is derived fresh per read
// (and cancelled immediately after that read returns), so an idle gap — no PDU for networkTimeout,
// whether before the first PDU or stalled mid-reassembly — times out and the association ends,
// while continuous progress resets the deadline. A legitimate large/slow C-STORE spanning many
// P-DATA-TF PDUs over a total longer than networkTimeout therefore succeeds as long as each PDU
// arrives within networkTimeout of the previous, rather than being aborted mid-transfer.
func readInbound(
	ctx context.Context,
	acc *acse.Acceptor,
	networkTimeout time.Duration,
	resolveTS func(pcID uint8) (dicom.TransferSyntax, error),
	limits receiveLimits,
) (CommandSet, *dicom.DataSet, uint8, inboundKind, error) {
	conn := acc.Conn()
	m := acc.Machine()
	r := newMessageReassemblerFunc(resolveTS).withLimits(limits)
	for {
		// Bound this single read by the idle timeout. The context is derived fresh per read and
		// cancelled explicitly the moment DriveInbound returns (NOT deferred, which would accumulate
		// one live timer per PDU across the reassembly loop), so the deadline tracks the gap since the
		// last PDU, not the elapsed time of the whole message.
		readCtx := ctx
		var cancel context.CancelFunc
		if networkTimeout > 0 {
			readCtx, cancel = context.WithTimeout(ctx, networkTimeout)
		}
		p, _, err := dul.DriveInbound(readCtx, conn, m)
		if cancel != nil {
			cancel()
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return CommandSet{}, nil, 0, inboundClosed, nil
			}
			return CommandSet{}, nil, 0, inboundClosed, translateInboundError(m, err)
		}
		switch pv := p.(type) {
		case *pdu.DataTF:
			for _, item := range pv.Items {
				done, aerr := r.add(item)
				if aerr != nil {
					if r.datasetErr != nil {
						return *r.command, nil, r.pcID, inboundMessage, &DataSetDecodeError{Err: r.datasetErr}
					}
					return CommandSet{}, nil, 0, inboundClosed, aerr
				}
				if done {
					return *r.command, r.dataset, r.pcID, inboundMessage, nil
				}
			}
		case *pdu.ReleaseRQ:
			return CommandSet{}, nil, 0, inboundReleased, nil
		case *pdu.Abort:
			return CommandSet{}, nil, 0, inboundAborted, nil
		default:
			// A recognised-but-unexpected PDU in Sta6 drives AA-8 inside DriveInbound, which
			// returns a *StateError translated above; reaching here means a PDU type with a
			// defined non-fault transition we do not consume during data transfer.
			return CommandSet{}, nil, 0, inboundClosed, &ProtocolError{
				State:  m.CurrentState(),
				Detail: "unexpected " + p.Type().String() + " on an established association",
			}
		}
	}
}

// dispatchMessage routes a complete inbound DIMSE message to the handler by its command field. It
// type-asserts the per-operation capability on h (EchoHandler for a C-ECHO, StoreHandler for a
// C-STORE): a handler that does not implement the routed operation's capability is refused
// gracefully with a StatusSOPClassNotSupported RSP rather than panicking or accepting (interface
// segregation, PRD §8.2). A command field this SCP services no capability for is answered as a
// protocol fault rather than silently dropped. The Echo and Store paths reuse the shared dispatch
// primitives (serveEchoCommand / serveStoreMessage) so the response logic lives in one place.
func dispatchMessage(
	ctx context.Context,
	acc *acse.Acceptor,
	h any,
	move moveSupport,
	limits receiveLimits,
	sink faultSink,
	cmd CommandSet,
	ds *dicom.DataSet,
	pcID uint8,
	calling, called AETitle,
) error {
	base := OpInfo{CallingAETitle: calling, CalledAETitle: called}
	switch cmd.CommandField {
	case CommandCEchoRQ:
		// Like the C-STORE path, the C-ECHO must arrive on a context whose negotiated abstract
		// syntax is the Verification SOP Class; a peer that negotiated only Storage contexts must
		// not run Verification on one (asymmetry with validateStoreContext — P2 review).
		if err := validateEchoContext(cmd, pcID, acceptedAbstractSyntaxResolver(acc), acc.Machine().CurrentState()); err != nil {
			return err
		}
		base.PresentationID = pcID
		base.MessageID = cmd.MessageID
		base.SOPClassUID = dicom.SOPClassUID(cmd.AffectedSOPClassUID)
		eh, ok := h.(EchoHandler)
		if !ok {
			return refuseUnsupportedEcho(ctx, acc, cmd, pcID)
		}
		_, err := serveEchoCommand(ctx, acc, eh, cmd, pcID, base)
		return err
	case CommandCStoreRQ:
		sh, ok := h.(StoreHandler)
		if !ok {
			return refuseUnsupportedStore(ctx, acc, cmd, pcID)
		}
		_, err := serveStoreMessage(ctx, acc, sh, cmd, ds, pcID, base, sink.reportFault)
		return err
	case CommandCFindRQ:
		fh, ok := h.(FindHandler)
		if !ok {
			return refuseUnsupportedFind(ctx, acc, cmd, pcID)
		}
		return serveFindMessage(ctx, acc, fh, limits, sink, cmd, ds, pcID, base)
	case CommandCMoveRQ:
		if fh, ok := h.(MoveFileHandler); ok {
			return serveMoveMessage(ctx, acc, fh, move, limits, sink, cmd, ds, pcID, base)
		}
		mh, ok := h.(MoveHandler)
		if !ok {
			return refuseUnsupportedMove(ctx, acc, cmd, pcID)
		}
		return serveMoveMessage(ctx, acc, dataSetMoveAdapter{mh}, move, limits, sink, cmd, ds, pcID, base)
	case CommandCGetRQ:
		if fh, ok := h.(GetFileHandler); ok {
			return serveGetMessage(ctx, acc, fh, limits, cmd, ds, pcID, base)
		}
		gh, ok := h.(GetHandler)
		if !ok {
			return refuseUnsupportedGet(ctx, acc, cmd, pcID)
		}
		return serveGetMessage(ctx, acc, dataSetGetAdapter{gh}, limits, cmd, ds, pcID, base)
	case CommandCCancelRQ:
		// A C-CANCEL-RQ that reaches the top-level dispatch refers to no in-flight operation: the
		// query it would cancel either already terminated, or its terminal RSP raced ahead of the
		// SCP consuming the cancel during the drain. PS3.7 §9.3.2.3 directs the SCP to IGNORE a
		// C-CANCEL for an operation it is not currently processing, so it is dropped silently here
		// rather than faulting the association — otherwise an SCU that breaks a C-FIND just as the
		// query completes would have its association closed, breaking release/reuse.
		return nil
	case CommandNGetRQ:
		// Like every C-service path, a DIMSE-N request must arrive on a context whose negotiated
		// abstract syntax is the SOP Class the request names; without this guard a peer could run an
		// N-service (here N-GET) against a SOP Class never accepted on the association, bypassing
		// presentation-context negotiation (PS3.7 §9.1) — validated before the handler runs.
		if err := validateNContext(cmd, pcID, acceptedAbstractSyntaxResolver(acc), acc.Machine().CurrentState()); err != nil {
			return err
		}
		nh, ok := h.(NGetHandler)
		if !ok {
			return refuseUnsupportedN(ctx, acc, CommandNGetRSP, cmd, pcID)
		}
		return serveNGetMessage(ctx, acc, nh, cmd, ds, pcID, base)
	case CommandNDeleteRQ:
		if err := validateNContext(cmd, pcID, acceptedAbstractSyntaxResolver(acc), acc.Machine().CurrentState()); err != nil {
			return err
		}
		nh, ok := h.(NDeleteHandler)
		if !ok {
			return refuseUnsupportedN(ctx, acc, CommandNDeleteRSP, cmd, pcID)
		}
		return serveNDeleteMessage(ctx, acc, nh, cmd, ds, pcID, base)
	case CommandNCreateRQ:
		if err := validateNContext(cmd, pcID, acceptedAbstractSyntaxResolver(acc), acc.Machine().CurrentState()); err != nil {
			return err
		}
		nh, ok := h.(NCreateHandler)
		if !ok {
			return refuseUnsupportedN(ctx, acc, CommandNCreateRSP, cmd, pcID)
		}
		return serveNCreateMessage(ctx, acc, nh, cmd, ds, pcID, base)
	case CommandNSetRQ:
		if err := validateNContext(cmd, pcID, acceptedAbstractSyntaxResolver(acc), acc.Machine().CurrentState()); err != nil {
			return err
		}
		nh, ok := h.(NSetHandler)
		if !ok {
			return refuseUnsupportedN(ctx, acc, CommandNSetRSP, cmd, pcID)
		}
		return serveNSetMessage(ctx, acc, nh, cmd, ds, pcID, base)
	case CommandNActionRQ:
		if err := validateNContext(cmd, pcID, acceptedAbstractSyntaxResolver(acc), acc.Machine().CurrentState()); err != nil {
			return err
		}
		nh, ok := h.(NActionHandler)
		if !ok {
			return refuseUnsupportedN(ctx, acc, CommandNActionRSP, cmd, pcID)
		}
		return serveNActionMessage(ctx, acc, nh, limits, cmd, ds, pcID, base)
	case CommandNEventReportRQ:
		if err := validateNContext(cmd, pcID, acceptedAbstractSyntaxResolver(acc), acc.Machine().CurrentState()); err != nil {
			return err
		}
		nh, ok := h.(NEventReportHandler)
		if !ok {
			return refuseUnsupportedN(ctx, acc, CommandNEventReportRSP, cmd, pcID)
		}
		return serveNEventReportMessage(ctx, acc, nh, cmd, ds, pcID, base)
	default:
		return &ProtocolError{
			State:  acc.Machine().CurrentState(),
			Detail: "received an unsupported command field for this SCP",
		}
	}
}

// refuseUnsupportedEcho answers a C-ECHO-RQ that reached a handler with no EchoHandler capability:
// it writes a C-ECHO-RSP carrying StatusSOPClassNotSupported (0x0122) so the peer learns the
// service is unsupported, rather than the SCP panicking or aborting (interface segregation, PRD
// §8.2). The dataset has already been consumed from the wire by the read loop, so no PDV is left
// dangling.
func refuseUnsupportedEcho(ctx context.Context, acc *acse.Acceptor, cmd CommandSet, pcID uint8) error {
	rsp := CommandSet{
		CommandField:              CommandCEchoRSP,
		MessageIDBeingRespondedTo: cmd.MessageID,
		AffectedSOPClassUID:       cmd.AffectedSOPClassUID,
		CommandDataSetType:        CommandDataSetNotPresent,
		HasStatus:                 true,
		Status:                    StatusSOPClassNotSupported.Code,
	}
	return sendCommand(ctx, acc.Conn(), acc.Machine(), pcID, rsp)
}

// refuseUnsupportedStore answers a C-STORE-RQ that reached a handler with no StoreHandler
// capability: it writes a C-STORE-RSP carrying StatusSOPClassNotSupported (0x0122). The composite
// SOP Instance the RQ carried has already been read from the wire by the dispatch loop and is
// discarded — nothing is persisted (fail-closed), and the RSP echoes the command's Affected SOP
// Class/Instance UIDs so the peer can correlate the refusal.
func refuseUnsupportedStore(ctx context.Context, acc *acse.Acceptor, cmd CommandSet, pcID uint8) error {
	rsp := CommandSet{
		CommandField:              CommandCStoreRSP,
		MessageIDBeingRespondedTo: cmd.MessageID,
		AffectedSOPClassUID:       cmd.AffectedSOPClassUID,
		AffectedSOPInstanceUID:    cmd.AffectedSOPInstanceUID,
		CommandDataSetType:        CommandDataSetNotPresent,
		HasStatus:                 true,
		Status:                    StatusSOPClassNotSupported.Code,
	}
	return sendCommand(ctx, acc.Conn(), acc.Machine(), pcID, rsp)
}
