package dimse

import (
	"context"
	"math"

	"github.com/codeninja55/go-radx/dicom"
	"github.com/codeninja55/go-radx/dimse/acse"
)

// RetrieveCounter is an optional interface of a C-GET or C-MOVE handler. A Pending response shall
// carry the number of remaining sub-operations (PS3.4 C.4.2.1.6 and C.4.3.1.5), and the runtime
// cannot know that number while the handler still yields matches. A handler that implements
// RetrieveCounter supplies the number of instances that its iterator will yield for the same
// request. Without it, or when CountRetrieve returns false, the Pending responses omit the element.
type RetrieveCounter interface {
	CountRetrieve(ctx context.Context, query *dicom.DataSet, level QueryLevel, info OpInfo) (count int, ok bool)
}

func countRetrieve(ctx context.Context, h any, query *dicom.DataSet, level QueryLevel, info OpInfo) (int, bool) {
	counter, ok := h.(RetrieveCounter)
	if !ok {
		return 0, false
	}
	count, ok := counter.CountRetrieve(ctx, query, level, info)
	return count, ok && count >= 0
}

// statusSubOperationsAllFailed is the final status of a retrieve whose sub-operations all failed:
// "Failed: Sub-operations Complete - All yielding Failure" in the Cxxx range (PS3.4 Tables C.4-2 and
// C.4-3). 0xA702 is "Refused: Out of resources", which names another condition. DCMTK and
// pynetdicom answer 0xA702 for this case, so a requestor must accept either Failure status.
const statusSubOperationsAllFailed = 0xC000

// maxFailedUIDListLength is the longest UI value that an explicit VR transfer syntax can carry (PS3.5 7.1.2).
const maxFailedUIDListLength = 0xFFFE

// retrieveProgress holds the outcomes of the sub-operations of one C-GET or C-MOVE, and what its
// responses report from them.
type retrieveProgress struct {
	total      int
	totalKnown bool
	// The wire counts are 16-bit. These counts are wider, so the final status stays right when a
	// retrieve has more than 65,535 sub-operations.
	completed int
	failures  int
	warnings  int
	failed    []string
	failedLen int
}

func (p *retrieveProgress) complete() { p.completed++ }

func (p *retrieveProgress) warn() { p.warnings++ }

// fail counts one failed sub-operation and records its SOP Instance UID for the Failed SOP Instance
// UID List. The list omits an instance without a UID and the UIDs that no longer fit in one UI value.
func (p *retrieveProgress) fail(ds *dicom.DataSet) {
	p.failures++
	if ds == nil {
		return
	}
	uid, _ := ds.GetString(tagSOPInstanceUID)
	if !dicom.UID(uid).IsValid() {
		return
	}
	length := p.failedLen + len(uid)
	if len(p.failed) > 0 {
		length++
	}
	if length > maxFailedUIDListLength {
		return
	}
	p.failed = append(p.failed, uid)
	p.failedLen = length
}

// counts returns the counts for a response. A count above 65,535 is sent as 65,535.
func (p *retrieveProgress) counts() SubOperationCounts {
	return SubOperationCounts{
		Completed: wireCount(p.completed),
		Failed:    wireCount(p.failures),
		Warning:   wireCount(p.warnings),
	}
}

// pending returns the counts of a Pending response, with the remaining sub-operations when known.
func (p *retrieveProgress) pending() SubOperationCounts {
	counts := p.counts()
	if !p.totalKnown {
		return counts
	}
	counts.Remaining = wireCount(p.total - p.completed - p.failures - p.warnings)
	counts.RemainingKnown = true
	return counts
}

func wireCount(n int) uint16 {
	return uint16(min(max(n, 0), math.MaxUint16)) //nolint:gosec // bounded by min and max
}

// failedIdentifier returns the identifier of a final response: the Failed SOP Instance UID List for
// a Failure, Warning or Cancel status with at least one listed failure (PS3.4 C.4.2.1.4.2 and
// C.4.3.1.3.2), and nil otherwise.
func (p *retrieveProgress) failedIdentifier(status Status) *dicom.DataSet {
	if len(p.failed) == 0 || status.IsSuccess() || status.IsPending() {
		return nil
	}
	identifier := dicom.NewDataSet()
	identifier.SetString(dicom.TagFailedSOPInstanceUIDList, p.failed...)
	return identifier
}

// sendRetrieveResponse writes one C-GET-RSP or C-MOVE-RSP with the status and the sub-operation
// counts, echoing the request's Affected SOP Class UID and Message ID. Number of Remaining
// Sub-operations (0000,1020) goes only in a Pending response whose counts hold a known value: a
// final response shall not contain it. A non-nil identifier is sent as the data set of the response.
func sendRetrieveResponse(
	ctx context.Context, acc *acse.Acceptor, field CommandField, cmd CommandSet, pcID uint8,
	status Status, counts SubOperationCounts, identifier *dicom.DataSet,
) error {
	rsp := CommandSet{
		CommandField:              field,
		MessageIDBeingRespondedTo: cmd.MessageID,
		AffectedSOPClassUID:       cmd.AffectedSOPClassUID,
		HasStatus:                 true,
		Status:                    status.Code,
		CommandDataSetType:        CommandDataSetNotPresent,
		HasSubOpCounts:            true,
		OmitRemainingSubOp:        !status.IsPending() || !counts.RemainingKnown,
		RemainingSubOperations:    counts.Remaining,
		CompletedSubOperations:    counts.Completed,
		FailedSubOperations:       counts.Failed,
		WarningSubOperations:      counts.Warning,
	}
	if identifier == nil {
		return sendCommand(ctx, acc.Conn(), acc.Machine(), pcID, rsp)
	}
	ts, err := acceptedTransferSyntaxResolver(acc)(pcID)
	if err != nil {
		return sendCommand(ctx, acc.Conn(), acc.Machine(), pcID, rsp)
	}
	rsp.CommandDataSetType = CommandDataSetPresent
	sendCap := MaxPDULength(acc.PeerMaxPDULength()).SendCap(defaultMaxPDULength)
	return sendMessage(ctx, acc.Conn(), acc.Machine(), pcID, rsp, identifier, ts, sendCap)
}
