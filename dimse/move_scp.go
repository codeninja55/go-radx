package dimse

import (
	"context"
	"errors"
	"iter"
	"slices"
	"time"

	"github.com/codeninja55/go-radx/dicom"
	"github.com/codeninja55/go-radx/dimse/acse"
)

// moveSupport carries the dependencies the C-MOVE SCP dispatch needs beyond the handler: the
// Server's local AE (the calling AE that opens the outbound sub-operation association to the
// destination) and the configured Move Destination AE-Title → address table. It is passed by value
// through the dispatch path; a Server with no C-MOVE destinations leaves destinations nil and every
// move is refused as "Move Destination Unknown".
type moveSupport struct {
	ae           *AE
	destinations map[AETitle]string
}

// resolveDestination maps a Move Destination AE Title to its network address, returning false when
// the destination is not in the configured table (an unresolvable destination, answered 0xA801).
func (s moveSupport) resolveDestination(dest AETitle) (string, bool) {
	addr, ok := s.destinations[dest]
	return addr, ok
}

type moveStorageAssociation interface {
	Store(context.Context, *dicom.DataSet, ...StoreOption) (Status, error)
	Release(context.Context) error
	nextMessageID() uint16
	closeTransport()
}

func (a *Association) closeTransport() {
	_ = a.requestor.Conn().Close()
}

type moveDestination struct {
	assoc       moveStorageAssociation
	open        func(context.Context, []PresentationContext) (moveStorageAssociation, error)
	acseTimeout time.Duration
	pairs       []StorageSyntax
	// opened records that one association opened. Until then, a failed open of the known pairs
	// marks the destination unreachable, and the later instances fail without another dial.
	opened      bool
	unreachable error
	// A permanent A-ASSOCIATE-RJ is an answer to one proposal, not a sign that the destination is
	// away. refused holds the pairs whose proposal the destination rejected that way, and
	// knownRefused holds the rejection of the known pairs alone. Neither proposal is sent again in
	// this retrieve, and a pair that the destination has not seen still gets its own proposal.
	refused      []StorageSyntax
	knownRefused error
}

// rejectedPermanently reports whether err is an A-ASSOCIATE-RJ with the result rejected-permanent
// (PS3.8 Table 9-21). A transient rejection, a failed dial and a timeout say nothing about the proposal.
func rejectedPermanently(err error) bool {
	assocErr, ok := errors.AsType[*AssociationError](err)
	return ok && assocErr.Kind == AssociationRejected && assocErr.Result == 1
}

func (d *moveDestination) store(
	ctx context.Context, file *dicom.File, originator AETitle, messageID uint16,
) (Status, error) {
	declared := fileTransferSyntax(file)
	pixelData, hasPixelData := file.DataSet.Get(dicom.TagPixelData)
	if err := validateStoreTransferSyntax(declared, pixelData, hasPixelData); err != nil {
		return Status{}, err
	}
	sop, _ := file.DataSet.GetString(tagSOPClassUID)
	pair := StorageSyntax{SOPClass: dicom.SOPClassUID(sop), TransferSyntax: declared}
	exact := hasPixelData && isEncapsulatedDeclaration(declared) && dicom.UID(sop).IsValid()
	assoc, err := d.association(ctx, pair, exact)
	if err != nil {
		return Status{}, err
	}
	return assoc.Store(ctx, file.DataSet,
		WithStoreMessageID(assoc.nextMessageID()),
		WithMoveOriginator(originator, messageID),
		WithStoreTransferSyntax(declared),
	)
}

func (d *moveDestination) association(
	ctx context.Context, pair StorageSyntax, exact bool,
) (moveStorageAssociation, error) {
	// An instance of a pair that the destination rejected goes with the known pairs. Store then
	// decompresses it, or fails it, on that association.
	newPair := exact && !slices.Contains(d.pairs, pair) && !slices.Contains(d.refused, pair)
	if d.assoc != nil && !newPair {
		return d.assoc, nil
	}
	if d.unreachable != nil {
		return nil, d.unreachable
	}
	if !newPair && d.knownRefused != nil {
		return nil, d.knownRefused
	}
	pairs := d.pairs
	if newPair {
		pairs = append(pairs, pair)
	}
	contexts, err := AddDedicatedContexts(StorageContexts(), pairs...)
	if err != nil {
		return nil, err
	}
	// A replacement release rides the move ctx so that a C-CANCEL-RQ or a shutdown interrupts a
	// destination that withholds the A-RELEASE-RP.
	d.release(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	assoc, err := d.open(ctx, contexts)
	if err != nil {
		// Association setup wraps dial and negotiation errors. Use the handler context to
		// distinguish an interrupted reopen from a timeout while the handler is still live.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		permanent := rejectedPermanently(err)
		if permanent && newPair {
			d.refused = append(d.refused, pair)
		}
		if !d.opened {
			if newPair {
				// The refusal can concern the new pair alone. One more open, with the known pairs,
				// tells a destination that refuses the pair from a destination that does not answer.
				return d.association(ctx, pair, false)
			}
			if permanent {
				d.knownRefused = err
			} else {
				d.unreachable = err
			}
		}
		return nil, err
	}
	// A pair joins the known pairs only when its association opens. After a refused proposal, the
	// next instance proposes the previous pairs, which the destination accepted.
	d.pairs = pairs
	d.assoc = assoc
	d.opened = true
	// The known pairs changed, so an earlier rejection of them is no longer an answer.
	d.knownRefused = nil
	return assoc, nil
}

func (d *moveDestination) release(parent context.Context) {
	if d.assoc == nil {
		return
	}
	// Track and release every destination association; never fire-and-forget (PRD §9.4).
	// The final release rides a fresh context (NOT the move ctx, which may be cancelled) bounded
	// by the AE's ACSE timeout; a non-positive timeout means unbounded (mirroring AE.acseContext) so a
	// Server configured with WithACSETimeout(0) still writes the A-RELEASE-RQ rather than handing the
	// release an already-expired context.
	releaseCtx := parent
	if d.acseTimeout > 0 {
		var cancel context.CancelFunc
		releaseCtx, cancel = context.WithTimeout(releaseCtx, d.acseTimeout)
		defer cancel()
	}
	if err := d.assoc.Release(releaseCtx); err != nil {
		// An incomplete release can leave the transport open after the requestor stops reading.
		d.assoc.closeTransport()
	}
	d.assoc = nil
}

type dataSetMoveAdapter struct{ MoveHandler }

func (h dataSetMoveAdapter) CountRetrieve(
	ctx context.Context, query *dicom.DataSet, level QueryLevel, info OpInfo,
) (int, bool) {
	return countRetrieve(ctx, h.MoveHandler, query, level, info)
}

func (h dataSetMoveAdapter) MoveFile(
	ctx context.Context, query *dicom.DataSet, level QueryLevel, dest AETitle, info OpInfo,
) iter.Seq2[Status, *dicom.File] {
	return func(yield func(Status, *dicom.File) bool) {
		for status, ds := range h.Move(ctx, query, level, dest, info) {
			if !yield(status, &dicom.File{DataSet: ds}) {
				return
			}
		}
	}
}

// serveMoveMessage services one inbound C-MOVE-RQ over an established acceptor association. It
// validates the negotiated context is a Query/Retrieve MOVE model (the guard analogous to
// validateFindContext), reads the query identifier and level, resolves the Move Destination AE
// against the Server's known-AE table, opens a SEPARATE outbound association to that destination,
// drives the MoveHandler or MoveFileHandler iterator, and C-STOREs each matched instance to the destination as a
// sub-operation — each with a distinct, non-zero Message ID read through the full receiveMessage
// reassembly loop (DIMSE-016). It reports the running Remaining/Completed/Failed/Warning counts in
// one Pending C-MOVE-RSP per matched instance, then a terminal C-MOVE-RSP: 0x0000 when all
// sub-operations succeeded, 0xC000 when every one failed, and 0xB000 (Warning) when some failed
// (never laundered into Success, PRD §9.2). An unresolvable destination is answered with a single
// terminal 0xA801 RSP before any match is requested.
//
// The outbound destination association is opened from this dispatch goroutine and released when
// superseded or when the move ends (success, failure, or fault). It never dangles (PRD §9.4). Failure to open
// the association counts each instance as a failed sub-operation, not a panic. The handler's context is derived from ctx, so Server.Shutdown
// (which cancels ctx) stops an in-flight move and the destination association is torn down.
//
// The dispatcher honours a C-CANCEL-RQ arriving on the inbound association mid-retrieve by cancelling
// the handler's context (so no further sub-operation is dispatched, and an IN-FLIGHT sub-operation
// C-STORE — which rides that context — is aborted rather than awaited) and sending the terminal
// Cancel RSP carrying the counts accumulated so far as the next protocol message, never another
// Pending (PS3.4 C.4.2.2.3, PS3.7 §9.3.2.3). It reuses the C-FIND cancel watcher: the sub-operation
// C-STOREs ride the separate destination association, so the only valid inbound message while a move
// is in flight is a C-CANCEL-RQ.
func serveMoveMessage(ctx context.Context, acc *acse.Acceptor, h MoveFileHandler, move moveSupport, limits receiveLimits, sink faultSink, cmd CommandSet, ds *dicom.DataSet, pcID uint8, info OpInfo) error {
	m := acc.Machine()
	if err := validateMoveContext(cmd, pcID, acceptedAbstractSyntaxResolver(acc), m.CurrentState()); err != nil {
		return err
	}

	model := dicom.SOPClassUID(cmd.AffectedSOPClassUID)

	// A C-MOVE-RQ ALWAYS carries an identifier (CommandDataSetType present); a request that declares
	// none is malformed. Fail closed with 0xA900 rather than fabricating an empty identifier (PRD §9.2).
	if ds == nil {
		return sendMoveResponse(ctx, acc, cmd, pcID, NewStatus(0xA900, ServiceClassMove), SubOperationCounts{})
	}
	query := ds

	// The query identifier carries the Query/Retrieve Level (0008,0052) the SCU wrote (DIMSE-015). A
	// missing or unparseable level for a levelled MOVE model is a malformed query: fail closed.
	level, levelErr := queryLevelFromIdentifier(query, model)
	if levelErr != nil {
		return sendMoveResponse(ctx, acc, cmd, pcID, NewStatus(0xA900, ServiceClassMove), SubOperationCounts{})
	}
	// The parsed level must be admissible for THIS retrieve model: queryLevelFromIdentifier accepts any
	// known keyword, so a peer could send a Composite Instance Root C-MOVE at STUDY, or a Patient/Study
	// Only retrieve at IMAGE. Enforce the same per-model level table the SCU preflight uses (symmetric
	// inbound boundary) and fail closed with 0xA900 "Identifier Does Not Match SOP Class" BEFORE the
	// handler runs (PS3.4 Annex C, PS3.7 — malformed identifier).
	if err := validateModelLevel(model, level); err != nil {
		return sendMoveResponse(ctx, acc, cmd, pcID, NewStatus(0xA900, ServiceClassMove), SubOperationCounts{})
	}

	dest := cmd.MoveDestination
	destAddr, ok := move.resolveDestination(dest)
	if !ok || move.ae == nil {
		// The Move Destination AE Title is not in the Server's known-AE table: the retrieve cannot be
		// performed. Answer the terminal 0xA801 before requesting any match (PS3.4 C.4.2.1.5).
		return sendMoveResponse(ctx, acc, cmd, pcID, StatusMoveDestinationUnknown, SubOperationCounts{})
	}

	ts, _ := acceptedTransferSyntaxResolver(acc)(pcID)
	info.PresentationID = pcID
	info.TransferSyntax = ts
	info.MessageID = cmd.MessageID
	info.SOPClassUID = model

	// The SEPARATE outbound association to the destination AE opens for the first matched instance,
	// proposing the Storage contexts so the sub-operation C-STOREs negotiate a Storage presentation
	// context. A sub-operation that the SCP cannot initiate, because the association does not open,
	// is a failed sub-operation (PS3.4 C.4.2.3.1), not a refusal of the whole retrieve.
	destination := moveDestination{
		acseTimeout: move.ae.config().acseTimeout,
		open: func(ctx context.Context, contexts []PresentationContext) (moveStorageAssociation, error) {
			return move.ae.Associate(ctx, destAddr, dest, contexts)
		},
	}
	defer destination.release(context.Background())

	// Derive a cancellable context for the handler so a C-CANCEL-RQ (or Server.Shutdown) stops its
	// iterator.
	handlerCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var progress retrieveProgress
	sendFinal := func(status Status) error {
		return sendRetrieveResponse(ctx, acc, CommandCMoveRSP, cmd, pcID, status, progress.counts(), progress.failedIdentifier(status))
	}

	// A single inbound watcher reads the inbound association for an interleaved C-CANCEL-RQ for the
	// lifetime of the sub-operation loop. A C-MOVE occupies the inbound association until it
	// terminates (the sub-operation C-STOREs ride the separate destination association), so the only
	// valid inbound message is a C-CANCEL-RQ; the watcher's context is the drain's, so ending the
	// move cancels its blocking read (no dangling goroutine, PRD §9.4). The watcher cancels
	// handlerCtx the moment a C-CANCEL arrives: the sub-operation C-STORE below rides handlerCtx, so
	// an IN-FLIGHT store to a slow destination is aborted promptly rather than the cancel waiting for
	// the store to finish (PS3.4 C.4.2.2.3 "as soon as possible").
	watcher := newFindCancelWatcher(handlerCtx, acc.Conn(), m, limits, cmd.MessageID, cancel)
	defer watcher.stop()

	// The count runs after the watcher starts, so a C-CANCEL-RQ interrupts a handler that waits. It
	// runs before the handler starts its matches: a handler whose count and matches share a resource
	// would otherwise wait on itself, because the first match waits for the loop below.
	progress.total, progress.totalKnown = countRetrieve(handlerCtx, h, query, level, info)
	select {
	case res := <-watcher.result:
		if res.err != nil {
			return res.err
		}
		return sendFinal(StatusMoveCancel)
	default:
	}

	instances := h.MoveFile(handlerCtx, query, level, dest, info)
	matches := newFindMatchPump(handlerCtx, instances, sink, errorInfoFor(info))
	defer matches.stop()

	for {
		match, res, err := nextMoveEvent(ctx, watcher, matches)
		if err != nil {
			return err
		}
		if res != nil {
			if res.err != nil {
				return res.err
			}
			// A C-CANCEL-RQ for this move: stop the handler (no further sub-operation is dispatched)
			// and send the terminal Cancel RSP carrying the counts accumulated so far (PS3.4 C.4.2.3).
			cancel()
			matches.stop()
			return sendFinal(StatusMoveCancel)
		}
		if match.panicked != nil {
			panic(match.panicked)
		}
		if !match.ok {
			// All matches exhausted: send the terminal C-MOVE-RSP carrying the final counts. The
			// status is faithful — Success only when nothing failed, the all-failed 0xC000 when
			// every sub-operation failed, otherwise the 0xB000 partial-failure Warning (PRD §9.2
			// fail-closed). Stop the cancel watcher's blocking read FIRST so the PDU the SCU sends
			// next (an A-RELEASE-RQ or its next request) is not consumed by the watcher and lost
			// from the main dispatch loop.
			if res, ok := watcher.stopAndTake(); ok {
				if res.err != nil {
					return res.err
				}
				return sendFinal(StatusMoveCancel)
			}
			return sendFinal(moveTerminalStatus(&progress))
		}
		// A non-Pending yield signals the handler's matches are done. A handler-level FAILURE
		// (e.g. out-of-resources resolving the matches) propagates as the terminal status — the
		// handler could not produce the instances. A handler-level Success/Warning is NOT
		// forwarded verbatim: the handler does not know the sub-operation store outcomes, so the
		// runtime computes the real terminal from the accumulated counts (a partial store failure
		// must surface as 0xB000, never be laundered into the handler's Success — PRD §9.2). Stop
		// the watcher before sending so the SCU's next PDU reaches the main dispatch loop.
		if !match.status.IsPending() {
			if res, ok := watcher.stopAndTake(); ok {
				if res.err != nil {
					return res.err
				}
				return sendFinal(StatusMoveCancel)
			}
			if match.status.IsFailure() {
				return sendFinal(match.status)
			}
			return sendFinal(moveTerminalStatus(&progress))
		}
		instance := match.identifier
		if instance == nil || instance.DataSet == nil {
			// A Pending match must carry an instance to store; a nil instance is a handler bug.
			// Count it as a failed sub-operation rather than panicking (fail-closed).
			progress.fail(nil)
			if perr := sendMoveResponse(ctx, acc, cmd, pcID, StatusMovePending, progress.pending()); perr != nil {
				return perr
			}
			continue
		}

		// C-STORE the matched instance to the destination as a sub-operation, with a distinct
		// non-zero Message ID from the destination association's allocator (DIMSE-016),
		// propagating the move originator: the AE Title that INVOKED the C-MOVE (the calling AE
		// of the inbound C-MOVE association) and the original C-MOVE Message ID (PS3.7 §9.1.1;
		// the originator is the request SCU, not this Move SCP, so destinations attribute the
		// retrieve to the right AE). The store rides handlerCtx so the cancel watcher aborts an
		// in-flight store the moment a C-CANCEL-RQ arrives.
		subStatus, storeErr := destination.store(handlerCtx, instance, info.CallingAETitle, cmd.MessageID)

		// Re-check the cancel watch BEFORE counting or sending the Pending: a C-CANCEL-RQ that
		// arrived while the store was in flight queued its result and only THEN cancelled
		// handlerCtx (the watcher's queue-then-cancel order), so a store the cancellation
		// unblocked always finds the result already queued here — never miscounted as a
		// destination failure — and the next message the SCU sees after its cancel is the
		// terminal Cancel with the accumulated counts, never another Pending (PS3.4 C.4.2.2.3
		// "as soon as possible").
		canceled := false
		select {
		case res := <-watcher.result:
			if res.err != nil {
				return res.err
			}
			canceled = true
		default:
		}

		switch {
		case storeErr != nil && canceled && errors.Is(storeErr, context.Canceled):
			// The store was interrupted by the C-CANCEL (it unwound from the context
			// cancellation), not refused by the destination: it is neither completed nor a
			// destination failure, so it is left out of the counts the terminal Cancel
			// reports. A genuine wire fault that merely raced the cancel does not satisfy
			// errors.Is(context.Canceled) and still counts as failed below.
		case storeErr != nil:
			// A negotiation, validation, or wire error fails this sub-operation. A wire fault can
			// break the destination association, but the retrieve can continue reporting progress.
			progress.fail(instance.DataSet)
		case subStatus.IsWarning():
			progress.warn()
		case subStatus.IsSuccess():
			progress.complete()
		default:
			progress.fail(instance.DataSet)
		}

		if canceled {
			matches.stop()
			return sendFinal(StatusMoveCancel)
		}

		if perr := sendMoveResponse(ctx, acc, cmd, pcID, StatusMovePending, progress.pending()); perr != nil {
			return perr
		}
	}
}

// nextMoveEvent waits for the next match of the handler or an inbound C-CANCEL-RQ, and prefers the
// C-CANCEL-RQ when both are ready. A handler that
// blocks awaiting more matches must not wedge the SCP: the cancel watch runs in parallel, so a
// C-CANCEL stops the retrieve promptly (PS3.7 §9.3.2.3). It returns the context error when the parent
// context ended (Server.Shutdown) while the drain was waiting between events: neither helper is
// guaranteed to send in that case, so without that arm the wait would block forever (DIMSE-014
// cooperative shutdown applied to the C-MOVE drain).
func nextMoveEvent(
	ctx context.Context, watcher *findCancelWatcher, matches *findMatchPump[*dicom.File],
) (findMatch[*dicom.File], *findCancelResult, error) {
	select {
	case <-ctx.Done():
		return findMatch[*dicom.File]{}, nil, ctx.Err()
	case res := <-watcher.result:
		return findMatch[*dicom.File]{}, &res, nil
	case match := <-matches.ch:
		// A select takes any ready case. A C-CANCEL-RQ that is queued by now comes first, so that
		// no sub-operation starts and no other final status follows the cancel.
		select {
		case res := <-watcher.result:
			return findMatch[*dicom.File]{}, &res, nil
		default:
			return match, nil, nil
		}
	}
}

// moveTerminalStatus resolves the terminal C-MOVE-RSP status from the accumulated sub-operation
// counts: a clean Success only when every
// sub-operation completed without failure or warning, the 0xC000 "Sub-operations Complete - All yielding
// Failure" Failure when every attempted sub-operation failed, and the 0xB000 "Sub-operations Complete — One
// or More Failures" Warning when at least one sub-operation failed OR warned but not all failed
// (PS3.4 C.4.2.1.5 — a warning is not laundered into Success, PRD §9.2).
func moveTerminalStatus(progress *retrieveProgress) Status {
	if progress.failures == 0 && progress.warnings == 0 {
		return StatusMoveSuccess
	}
	if progress.completed == 0 && progress.warnings == 0 {
		return NewStatus(statusSubOperationsAllFailed, ServiceClassMove)
	}
	return StatusMoveSubOpsCompleteWithFailures
}

// sendMoveResponse writes one C-MOVE-RSP without a data set. See sendRetrieveResponse.
func sendMoveResponse(ctx context.Context, acc *acse.Acceptor, cmd CommandSet, pcID uint8, status Status, counts SubOperationCounts) error {
	return sendRetrieveResponse(ctx, acc, CommandCMoveRSP, cmd, pcID, status, counts, nil)
}

// refuseUnsupportedMove answers a C-MOVE-RQ that reached a handler with no Move capability: it writes
// a single terminal C-MOVE-RSP carrying StatusSOPClassNotSupported (0x0122) and no dataset, so the
// peer learns the retrieve service is unsupported rather than the SCP panicking or aborting
// (interface segregation, PRD §8.2). The query identifier the RQ carried has already been read from
// the wire by the dispatch loop and is discarded.
func refuseUnsupportedMove(ctx context.Context, acc *acse.Acceptor, cmd CommandSet, pcID uint8) error {
	return sendMoveResponse(ctx, acc, cmd, pcID, StatusSOPClassNotSupported, SubOperationCounts{})
}
