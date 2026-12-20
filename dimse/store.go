package dimse

import (
	"context"
	"slices"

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
	transferSyntax   dicom.TransferSyntax
	sentSyntax       *dicom.TransferSyntax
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

// WithStoreTransferSyntax declares the transfer syntax of the data set. An empty syntax leaves
// the data set without a declared transfer syntax.
func WithStoreTransferSyntax(ts dicom.TransferSyntax) StoreOption {
	return func(c *storeConfig) { c.transferSyntax = ts }
}

// WithStoreSentTransferSyntax records in sent the transfer syntax of the presentation context that
// carries the data set. It differs from the declared transfer syntax when Store decompresses
// lossless pixel data. Store leaves sent unchanged when it selects no presentation context.
func WithStoreSentTransferSyntax(sent *dicom.TransferSyntax) StoreOption {
	return func(c *storeConfig) { c.sentSyntax = sent }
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

// StoreFile sends a Part 10 file through Store. The Transfer Syntax UID from
// File Meta Information takes precedence over any WithStoreTransferSyntax option.
// Store selects the presentation context and handles lossless fallback without
// changing the file. Use StorageSyntaxForFile before opening the association
// to propose the file's compressed transfer syntax.
func (a *Association) StoreFile(ctx context.Context, file *dicom.File, opts ...StoreOption) (Status, error) {
	if file == nil || fileTransferSyntax(file) == "" {
		return Status{}, &ValidationError{Detail: "StoreFile requires a file with a Transfer Syntax UID (0002,0010)"}
	}
	opts = append(slices.Clip(opts), WithStoreTransferSyntax(file.Meta.TransferSyntaxUID))
	return a.Store(ctx, file.DataSet, opts...)
}

// Store transmits one data set via C-STORE (PS3.4 B.2). WithStoreTransferSyntax declares its
// transfer syntax. Encapsulated pixel data goes unchanged in an accepted context for the SOP Class
// with that exact syntax. Without such a context, Store decompresses lossless pixel data and sends
// a copy in an accepted uncompressed context (PS3.5 10.1); ds is unchanged, and
// WithStoreSentTransferSyntax reports the syntax in use. Store never decompresses lossy pixel data.
// Without pixel data, an encapsulated declaration selects only an
// uncompressed context (PS3.5 A.4). An uncompressed or absent declaration
// selects only an uncompressed context. Store encodes the data set in the selected syntax.
// A missing context returns an *AssociationError of kind AssociationNoAcceptedContext before
// any PDU is sent: it never reports success on work it did not do (PRD §9.2 fail-closed).
// A failure status is reported through status.IsFailure().
// The Go error reports a validation, transport, association, or protocol fault.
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
		return Status{}, &ValidationError{
			Detail: "dataset has no SOP Instance UID (0008,0018); a C-STORE-RQ requires it (Type 1)",
		}
	}

	cfg := storeConfig{priority: PriorityMedium}
	for _, opt := range opts {
		opt(&cfg)
	}

	pixelData, hasPixelData := ds.Get(dicom.TagPixelData)
	if err := validateStoreTransferSyntax(cfg.transferSyntax, pixelData, hasPixelData); err != nil {
		return Status{}, err
	}

	// No matching context is fail-closed: return before any PDU is written (PRD §9.2).
	pcID, ts, ds, err := prepareStorage(
		ctx, ds, dicom.SOPClassUID(sopClass), cfg.transferSyntax, a.storageCandidates(), a.limits.maxDecompressedBytes)
	if err != nil {
		return Status{}, err
	}

	if cfg.sentSyntax != nil {
		*cfg.sentSyntax = ts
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

func validateStoreTransferSyntax(declared dicom.TransferSyntax, pixelData dicom.Element, hasPixelData bool) error {
	if declared != "" && !declared.IsRecognised() {
		return &ValidationError{Detail: "unrecognised declared transfer syntax"}
	}
	if !hasPixelData {
		return nil
	}
	encapsulatedSyntax := isEncapsulatedDeclaration(declared)
	encapsulatedPixels := dicom.IsEncapsulatedValue(pixelData.Value)
	switch {
	case encapsulatedSyntax && !encapsulatedPixels:
		return &ValidationError{Detail: "encapsulated declared transfer syntax cannot carry native pixel data"}
	case !encapsulatedSyntax && encapsulatedPixels:
		return &ValidationError{Detail: "encapsulated pixel data requires an encapsulated declared transfer syntax"}
	default:
		return nil
	}
}

func isEncapsulatedDeclaration(declared dicom.TransferSyntax) bool {
	return declared != "" && declared.IsEncapsulated()
}

// contextForStorage preserves proposal order when it selects among the accepted contexts.
func (a *Association) contextForStorage(
	sopClass dicom.SOPClassUID, declared dicom.TransferSyntax, hasPixelData bool,
) (uint8, dicom.TransferSyntax, bool) {
	return selectStorageContext(sopClass, declared, hasPixelData, a.storageCandidates())
}

func (a *Association) storageCandidates() []storageContext {
	candidates := make([]storageContext, 0, len(a.accepted))
	for _, pc := range a.accepted {
		if pc.Result != ContextAccepted || len(pc.TransferSyntaxes) == 0 {
			continue
		}
		candidates = append(candidates, storageContext{
			id:       pc.ID,
			sopClass: pc.AbstractSyntax,
			syntax:   pc.TransferSyntaxes[0],
		})
	}
	return candidates
}

// prepareStorage selects the presentation context for ds and returns the data set to send in it.
// A sender converts lossless pixel data to an uncompressed transfer syntax when the peer accepted
// no context with the declared syntax (PS3.5 10.1). The returned data set is then a decompressed
// copy, and ds is unchanged. Lossy pixel data is never decompressed.
func prepareStorage(
	ctx context.Context, ds *dicom.DataSet, sopClass dicom.SOPClassUID, declared dicom.TransferSyntax,
	candidates []storageContext, maxDecompressedBytes int64,
) (uint8, dicom.TransferSyntax, *dicom.DataSet, error) {
	_, hasPixelData := ds.Get(dicom.TagPixelData)
	if id, ts, ok := selectStorageContext(sopClass, declared, hasPixelData, candidates); ok {
		return id, ts, ds, nil
	}
	noContext := &AssociationError{Kind: AssociationNoAcceptedContext}
	if dicom.UID(sopClass).IsValid() {
		noContext.SOPClassUID = sopClass
	}
	if !isEncapsulatedDeclaration(declared) || !hasPixelData {
		return 0, "", nil, noContext
	}
	noContext.TransferSyntax = declared
	if declared.IsLossy() {
		return 0, "", nil, noContext
	}
	// The decoders give little-endian samples, so a Big Endian context cannot carry them unchanged.
	littleEndian := slices.DeleteFunc(slices.Clone(candidates), func(c storageContext) bool {
		return c.syntax.IsBigEndian()
	})
	id, ts, ok := selectStorageContext(sopClass, "", false, littleEndian)
	if !ok {
		return 0, "", nil, noContext
	}
	decompressed, err := decompressForStorage(ctx, ds, declared, ts, maxDecompressedBytes)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return 0, "", nil, ctxErr
		}
		noContext.Err = err
		return 0, "", nil, noContext
	}
	return id, ts, decompressed, nil
}

// maxNativePixelDataLength is the longest Pixel Data value with a defined 32-bit length (PS3.5 7.1).
const maxNativePixelDataLength = 0xFFFFFFFE

func decompressForStorage(
	ctx context.Context, ds *dicom.DataSet, source, target dicom.TransferSyntax, maxBytes int64,
) (*dicom.DataSet, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	pixels, err := dicom.NewPixelData(ds, source)
	if err != nil {
		return nil, err
	}
	if _, ok := nativePixelDataLength(pixels.Geometry); !ok {
		return nil, &ValidationError{Detail: "decompressed pixel data is too long for an uncompressed transfer syntax"}
	}
	if hasNestedEncapsulatedPixelData(ds) {
		return nil, &ValidationError{Detail: "encapsulated pixel data in a sequence item cannot be decompressed"}
	}
	if !framesEndOnByteBoundary(pixels.Geometry) {
		return nil, &ValidationError{Detail: "frames of sub-byte samples that end inside a byte cannot be decompressed"}
	}
	// One pass decodes each frame, compares it with the Image Pixel attributes, and stops when ctx
	// ends or the attributes describe more than maxBytes.
	native, err := dicom.DecompressPixelData(ctx, pixels, target, maxBytes)
	if err != nil {
		return nil, err
	}
	// The copy shares every element value with ds. SetPixelData replaces elements and changes no value.
	out := dicom.NewDataSet()
	for element := range ds.All() {
		out.Set(element)
	}
	file := &dicom.File{Meta: &dicom.FileMeta{TransferSyntaxUID: source}, DataSet: out}
	if err := file.SetPixelData(native); err != nil {
		return nil, err
	}
	// Decoded frames that do not fill the Image Pixel attributes of the copy give a data set
	// that a receiver reads as other pixels, so it is not sent.
	element, _ := out.Get(dicom.TagPixelData)
	value, ok := element.Value.(*dicom.Bytes)
	geometry, err := dicom.ResolvePixelGeometry(out, target)
	if err != nil {
		return nil, err
	}
	want, fits := nativePixelDataLength(geometry)
	if !ok || !fits || int64(len(value.Bytes())) != want {
		return nil, &ValidationError{Detail: "decompressed pixel data does not match the Image Pixel attributes"}
	}
	return out, nil
}

// hasNestedEncapsulatedPixelData reports whether a sequence item of ds, at any depth, holds
// encapsulated Pixel Data, for example in an Icon Image Sequence. The decompression replaces the
// Pixel Data of ds only, and an uncompressed transfer syntax cannot carry the nested fragments.
func hasNestedEncapsulatedPixelData(ds *dicom.DataSet) bool {
	for element := range ds.All() {
		sequence, ok := ds.GetSequence(element.Tag)
		if !ok {
			continue
		}
		for item := range sequence.Items() {
			if item.DataSet == nil {
				continue
			}
			if pixelData, ok := item.DataSet.Get(dicom.TagPixelData); ok && dicom.IsEncapsulatedValue(pixelData.Value) {
				return true
			}
			if hasNestedEncapsulatedPixelData(item.DataSet) {
				return true
			}
		}
	}
	return false
}

// framesEndOnByteBoundary reports whether joined frames are valid native Pixel Data. Native frames
// are packed without padding between them (PS3.5 8.1.1), and each decoded frame is padded to a
// whole byte, so several frames of sub-byte samples are valid only when each frame fills its bytes.
func framesEndOnByteBoundary(geometry dicom.PixelGeometry) bool {
	if geometry.BitsAllocated >= 8 || geometry.NumberOfFrames <= 1 {
		return true
	}
	bits := int64(geometry.Rows) * int64(geometry.Columns) * int64(geometry.SamplesPerPixel) * int64(geometry.BitsAllocated)
	return bits%8 == 0
}

// nativePixelDataLength returns the length of the native Pixel Data that geometry describes. It
// returns false when that length exceeds maxNativePixelDataLength, without an overflow.
func nativePixelDataLength(geometry dicom.PixelGeometry) (int64, bool) {
	frameLength := int64(geometry.FrameLength())
	frames := int64(max(geometry.NumberOfFrames, 1))
	if frameLength < 0 || frameLength > maxNativePixelDataLength/frames {
		return 0, false
	}
	return frameLength * frames, true
}

type storageContext struct {
	id       uint8
	sopClass dicom.SOPClassUID
	syntax   dicom.TransferSyntax
}

func selectStorageContext(
	sopClass dicom.SOPClassUID, declared dicom.TransferSyntax, hasPixelData bool, candidates []storageContext,
) (uint8, dicom.TransferSyntax, bool) {
	// An encapsulated transfer syntax applies only when Pixel Data is present (PS3.5 A.4).
	preferExact := isEncapsulatedDeclaration(declared) && hasPixelData
	allowUncompressed := !preferExact
	var uncompressed storageContext
	var foundUncompressed bool
	for _, candidate := range candidates {
		if candidate.sopClass != sopClass {
			continue
		}
		if preferExact && candidate.syntax == declared {
			return candidate.id, candidate.syntax, true
		}
		if allowUncompressed && !foundUncompressed && !candidate.syntax.IsEncapsulated() {
			uncompressed = candidate
			foundUncompressed = true
		}
	}
	return uncompressed.id, uncompressed.syntax, foundUncompressed
}
