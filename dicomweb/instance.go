package dicomweb

import (
	"bytes"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/codeninja55/go-radx/dicom"
)

// defaultStorageTransferSyntax is the transfer syntax a dataset is encoded in when it
// carries none of its own: Explicit VR Little Endian, the universal uncompressed syntax
// every DICOMweb origin accepts. A STOW-RS application/dicom part is a complete Part 10
// object, so an encoding must always be chosen.
const defaultStorageTransferSyntax = dicom.ExplicitVRLittleEndian

// encodeInstance renders ds as a complete Part 10 application/dicom object: preamble,
// File Meta group, and the main dataset in ts. The File Meta SOP Class / SOP Instance
// UIDs are derived from the dataset's (0008,0016) and (0008,0018); a dataset missing
// either is rejected, because a STOW-RS part with no SOP identity cannot be referenced
// in the store response (PRD §9.2).
func encodeInstance(ds *dicom.DataSet, ts dicom.TransferSyntax) ([]byte, error) {
	if err := requireSOPIdentity(ds); err != nil {
		return nil, err
	}
	sopClass, _ := ds.GetString(dicom.TagSOPClassUID)
	sopInstance, _ := ds.GetString(dicom.TagSOPInstanceUID)
	if ts == "" {
		ts = defaultStorageTransferSyntax
	}
	f := &dicom.File{
		Meta: &dicom.FileMeta{
			MediaStorageSOPClassUID:    dicom.SOPClassUID(sopClass),
			MediaStorageSOPInstanceUID: dicom.SOPInstanceUID(sopInstance),
			TransferSyntaxUID:          ts,
		},
		DataSet: ds,
	}
	var buf bytes.Buffer
	if err := dicom.Write(&buf, f); err != nil {
		return nil, fmt.Errorf("dicomweb: encode application/dicom part: %w", err)
	}
	return buf.Bytes(), nil
}

// encodeFile renders f as a complete Part 10 application/dicom object in its own transfer
// syntax, so a file read in an encapsulated transfer syntax keeps its fragment stream. A nil
// Meta or an empty transfer syntax selects the default. The File Meta SOP Class and SOP
// Instance UIDs are taken from the data set when empty and must match it otherwise: an
// object whose File Meta names a different instance than its content would be indexed
// under the wrong identity. Native pixel data under an encapsulated transfer syntax is
// rejected: the origin would receive a compressed object holding uncompressed pixels.
// f is not modified.
func encodeFile(f *dicom.File) ([]byte, error) {
	if f == nil {
		return nil, fmt.Errorf("%w: file is nil", ErrInvalidResource)
	}
	if err := requireSOPIdentity(f.DataSet); err != nil {
		return nil, err
	}
	if err := requireFileMetaMatchesDataSet(f); err != nil {
		return nil, err
	}
	sopClass, _ := f.DataSet.GetString(dicom.TagSOPClassUID)
	sopInstance, _ := f.DataSet.GetString(dicom.TagSOPInstanceUID)

	var meta dicom.FileMeta
	if f.Meta != nil {
		meta = *f.Meta
	}
	if meta.MediaStorageSOPClassUID == "" {
		meta.MediaStorageSOPClassUID = dicom.SOPClassUID(sopClass)
	}
	if meta.MediaStorageSOPInstanceUID == "" {
		meta.MediaStorageSOPInstanceUID = dicom.SOPInstanceUID(sopInstance)
	}
	if meta.TransferSyntaxUID == "" {
		meta.TransferSyntaxUID = defaultStorageTransferSyntax
	}
	if err := requireEncapsulatedPixelData(f.DataSet, meta.TransferSyntaxUID); err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	if err := dicom.Write(&buf, &dicom.File{Preamble: f.Preamble, Meta: &meta, DataSet: f.DataSet}); err != nil {
		return nil, fmt.Errorf("dicomweb: encode application/dicom part: %w", err)
	}
	return buf.Bytes(), nil
}

// requireFileMetaMatchesDataSet rejects a file whose File Meta SOP Class UID (0002,0002) or
// SOP Instance UID (0002,0003) names a different object than the data set's (0008,0016) or
// (0008,0018). Trailing SPACE and NUL are ignored on both sides: PS3.5 §6.2 pads UI with
// NUL, writers that pad with a space are common, and the reader keeps a trailing space. An
// empty File Meta UID contradicts nothing. A nil file, Meta or DataSet returns nil; the
// caller checks those. The error names tags only, never a UID.
func requireFileMetaMatchesDataSet(f *dicom.File) error {
	if f == nil || f.Meta == nil || f.DataSet == nil {
		return nil
	}
	if uidContradicts(string(f.Meta.MediaStorageSOPClassUID), f.DataSet, dicom.TagSOPClassUID) {
		return fmt.Errorf("%w: File Meta SOP Class UID (0002,0002) differs from the data set's (0008,0016)", ErrInvalidResource)
	}
	if uidContradicts(string(f.Meta.MediaStorageSOPInstanceUID), f.DataSet, dicom.TagSOPInstanceUID) {
		return fmt.Errorf("%w: File Meta SOP Instance UID (0002,0003) differs from the data set's (0008,0018)", ErrInvalidResource)
	}
	return nil
}

// singleValued reports whether each of tags that is present in ds holds exactly one
// value. These UIDs have VM 1 (PS3.6): a reader that takes the first value of a
// multi-valued one and a reader that takes another see different objects. An absent
// tag is left to the caller's other checks.
func singleValued(ds *dicom.DataSet, tags ...dicom.Tag) bool {
	for _, t := range tags {
		if _, present := ds.Get(t); !present {
			continue
		}
		if vals, ok := ds.GetStrings(t); !ok || len(vals) != 1 {
			return false
		}
	}
	return true
}

// fileMetaUIDsSingleValued reports whether the File Meta SOP Class UID (0002,0002) and
// SOP Instance UID (0002,0003), where present, each hold exactly one value.
func fileMetaUIDsSingleValued(f *dicom.File) bool {
	if f == nil || f.Meta == nil || f.Meta.Elements == nil {
		return true
	}
	return singleValued(f.Meta.Elements, dicom.TagMediaStorageSOPClassUID, dicom.TagMediaStorageSOPInstanceUID)
}

func uidContradicts(metaUID string, ds *dicom.DataSet, t dicom.Tag) bool {
	m := strings.TrimRight(metaUID, " \x00")
	if m == "" {
		return false
	}
	v, _ := ds.GetString(t)
	return m != strings.TrimRight(v, " \x00")
}

// requireEncapsulatedPixelData rejects a data set whose Pixel Data (7FE0,0010) is native when
// ts is an encapsulated (compressed) transfer syntax. dicom.Write refuses the reverse but
// would emit this one as a compressed object holding uncompressed pixels. A data set with no
// Pixel Data is accepted under any transfer syntax.
func requireEncapsulatedPixelData(ds *dicom.DataSet, ts dicom.TransferSyntax) error {
	if !ts.IsEncapsulated() {
		return nil
	}
	e, ok := ds.Get(dicom.TagPixelData)
	if !ok || dicom.IsEncapsulatedValue(e.Value) {
		return nil
	}
	return fmt.Errorf("%w: transfer syntax %s is encapsulated but Pixel Data (7FE0,0010) is native",
		ErrInvalidResource, ts.Name())
}

// part10PrefixOffset is where the "DICM" prefix follows the 128-byte preamble (PS3.10 §7.1).
const part10PrefixOffset = 128

// requirePart10Prefix rejects bytes that do not start with the Part 10 preamble and "DICM"
// prefix. It reads nothing past the prefix, so the object is never decoded.
func requirePart10Prefix(object []byte) error {
	if len(object) < part10PrefixOffset+4 || string(object[part10PrefixOffset:part10PrefixOffset+4]) != "DICM" {
		return fmt.Errorf("%w: object is not a Part 10 file (no DICM prefix)", ErrInvalidResource)
	}
	return nil
}

// encodeRetrievedInstance renders a retrieved instance as a Part-10 application/dicom object
// for a WADO-RS response, honouring the transfer-syntax decision. The decision is taken to be
// acceptable; the caller has already answered 406 otherwise.
//
// A passthrough of a syntax go-radx cannot write (every encapsulated/compressed syntax) is
// served byte-exact from the instance's stored Encoded bytes, never re-encoded through
// dicom.Write, which emits only the four uncompressed syntaxes. When such a passthrough has no
// stored bytes the instance has no writable representation, reported as ErrNotAcceptable so the
// caller answers 406 rather than 500 from a doomed re-encode. A writable syntax (passthrough or
// transcode) is encoded from the DataSet as before.
func encodeRetrievedInstance(si RetrievedInstance, decision transferSyntaxDecision) ([]byte, error) {
	if decision.passthrough && decision.syntax.IsEncapsulated() {
		if len(si.Encoded) == 0 {
			return nil, fmt.Errorf("%w: stored instance is in encapsulated transfer syntax %s with no byte-exact "+
				"representation to pass through, and go-radx transcodes no pixel data in this slice",
				ErrNotAcceptable, decision.syntax.Name())
		}
		return si.Encoded, nil
	}
	return encodeInstance(si.DataSet, decision.syntax)
}

// requireSOPIdentity rejects a dataset that lacks the SOP Class UID (0008,0016) or SOP
// Instance UID (0008,0018) a STOW-RS store response must reference. An instance with no
// SOP identity cannot be reported as accepted or failed, so it is rejected as an invalid
// resource (PRD §9.2). It carries no patient value.
func requireSOPIdentity(ds *dicom.DataSet) error {
	if ds == nil {
		return fmt.Errorf("%w: instance is nil", ErrInvalidResource)
	}
	if v, ok := ds.GetString(dicom.TagSOPClassUID); !ok || v == "" {
		return fmt.Errorf("%w: instance has no SOP Class UID (0008,0016)", ErrInvalidResource)
	}
	if v, ok := ds.GetString(dicom.TagSOPInstanceUID); !ok || v == "" {
		return fmt.Errorf("%w: instance has no SOP Instance UID (0008,0018)", ErrInvalidResource)
	}
	return nil
}

// decodePostedInstance parses a complete Part 10 application/dicom object from r into a
// PostedInstance. When captureBytes is true the reader is teed into a buffer so Encoded
// holds every byte of the part, and the tags of any repeated or out-of-order top-level
// element are returned; when false no buffer is allocated and Encoded stays nil, so a
// backend that takes data sets only does not pay for bytes it never sees.
func decodePostedInstance(r io.Reader, captureBytes bool) (PostedInstance, []dicom.Tag, error) {
	if !captureBytes {
		f, err := dicom.Read(r)
		if err != nil {
			return PostedInstance{}, nil, fmt.Errorf("dicomweb: decode application/dicom part: %w", err)
		}
		return postedInstance(f, nil), nil, nil
	}

	var raw bytes.Buffer
	src := io.TeeReader(r, &raw)
	var violations []dicom.Tag
	f, err := dicom.Read(src, dicom.WithTagOrderViolations(&violations))
	if err != nil {
		return PostedInstance{}, nil, fmt.Errorf("dicomweb: decode application/dicom part: %w", err)
	}
	// A deflate stream ends before any bytes that follow it in the part, so the decoder
	// may stop short. The part reader bounds this drain by the per-part size cap.
	if _, err := io.Copy(io.Discard, src); err != nil {
		return PostedInstance{}, nil, fmt.Errorf("dicomweb: read application/dicom part: %w", err)
	}
	// The buffer grew by doubling. Copy to the exact length so a backend that keeps
	// Encoded does not also keep the unused half.
	return postedInstance(f, slices.Clip(bytes.Clone(raw.Bytes()))), violations, nil
}

func postedInstance(f *dicom.File, encoded []byte) PostedInstance {
	inst := PostedInstance{File: f, Encoded: encoded}
	if f.Meta != nil {
		inst.TransferSyntax = f.Meta.TransferSyntaxUID
	}
	return inst
}

// decodeRetrievedInstance parses a Part 10 application/dicom object into a RetrievedInstance.
//
// captureBytes selects between the two retrieve paths and their memory profiles. When true (the
// object-returning variants — RetrieveInstanceObject, RetrieveSeriesObjects, RetrieveStudyObjects),
// the reader is teed into a buffer so Encoded holds the byte-exact Part 10 object and TransferSyntax
// reports the origin's syntax: the caller can write the object back unchanged rather than re-encoding
// (which would silently transcode), which matters for an encapsulated syntax go-radx cannot re-encode
// from a dataset. When false (the dataset-only variants — RetrieveInstance, RetrieveSeries,
// RetrieveStudy), no buffer is allocated and Encoded stays nil: the common path streams the part
// straight into the decoder, so a large study does not pay the doubled per-instance memory of teeing
// bytes the caller is about to discard.
//
// An encapsulated (compressed) transfer syntax is a fail-closed parse error on either path: go-radx
// reads only the four uncompressed syntaxes, so a compressed object cannot be decoded faithfully —
// the honest outcome is the reader's error, never a corrupted uncompressed file. A body that ends
// mid-object surfaces the same way (the multipart layer has already typed a short part as a
// TruncatedError).
func decodeRetrievedInstance(r io.Reader, captureBytes bool) (RetrievedInstance, error) {
	src := r
	var raw bytes.Buffer
	if captureBytes {
		src = io.TeeReader(r, &raw)
	}
	f, err := dicom.Read(src)
	if err != nil {
		return RetrievedInstance{}, fmt.Errorf("dicomweb: decode application/dicom part: %w", err)
	}
	si := RetrievedInstance{DataSet: f.DataSet}
	if captureBytes {
		si.Encoded = raw.Bytes()
	}
	if f.Meta != nil {
		si.TransferSyntax = f.Meta.TransferSyntaxUID
	}
	return si, nil
}
