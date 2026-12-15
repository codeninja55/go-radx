package dicom

import (
	"fmt"
	"strings"
)

// ReplaceUIDs replaces every UI value in ds that is a key of uids with the value it
// maps to, at every nesting level. It looks at each element whose VR is UI, in the
// data set and in the items of every sequence, private elements included. The same
// map applied to every instance of a study keeps the references between them intact.
//
// To change the top-level Study Instance UID only, and keep each nested study
// reference, use ReplaceStudyInstanceUID.
//
// It returns the previous values in the form PS3.3 C.12.1.1.9 gives the single item
// of the Modified Attributes Sequence (0400,0550): each changed top-level attribute
// with its previous value, the entire prior value of each top-level sequence that
// holds a change, and the Private Creator of each changed private element. Pass it
// to AppendOriginalAttributes to record the change. It is empty when nothing matched;
// there is then no change to record, and AppendOriginalAttributes rejects it.
//
// The Original Attributes Sequence (0400,0561) is never changed: it records previous
// values. Every replacement is checked as a conformant UID before anything changes,
// so on an error ds is unmodified.
func (ds *DataSet) ReplaceUIDs(uids map[UID]UID) (*DataSet, error) {
	if err := checkUIDReplacements(ds, uids); err != nil {
		return nil, err
	}
	previous := NewDataSet()
	for _, e := range elementsOf(ds) {
		if e.Tag == TagOriginalAttributesSequence {
			continue
		}
		sv, isSeq := e.Value.(*sequenceValue)
		switch {
		case isSeq && sequenceHoldsUID(sv.seq, uids):
			previous.Set(Element{Tag: e.Tag, VR: e.VR, Value: cloneValue(e.Value)})
			replaceUIDsInSequence(sv.seq, uids)
		case !isSeq && replaceUIDsInElement(ds, e, uids):
			previous.Set(e)
		default:
			continue
		}
		if creator, ok := privateCreatorOf(ds, e.Tag); ok {
			previous.Set(creator)
		}
	}
	return previous, nil
}

// ReplaceUIDs replaces UIDs in the data set of f as DataSet.ReplaceUIDs does, and
// applies the same map to the File Meta SOP Class and SOP Instance UIDs, so the File
// Meta keeps naming the instance the data set holds. It returns the previous values
// of the data set; the File Meta is not part of that record. A File without a data
// set is rejected.
func (f *File) ReplaceUIDs(uids map[UID]UID) (*DataSet, error) {
	if f == nil || f.DataSet == nil {
		return nil, fmt.Errorf("dicom: ReplaceUIDs requires a File with a DataSet")
	}
	previous, err := f.DataSet.ReplaceUIDs(uids)
	if err != nil {
		return nil, err
	}
	if f.Meta != nil {
		if to, ok := uids[UID(f.Meta.MediaStorageSOPClassUID)]; ok {
			f.Meta.MediaStorageSOPClassUID = SOPClassUID(to)
		}
		if to, ok := uids[UID(f.Meta.MediaStorageSOPInstanceUID)]; ok {
			f.Meta.MediaStorageSOPInstanceUID = SOPInstanceUID(to)
		}
	}
	return previous, nil
}

// checkUIDReplacements fails before any change when a replacement is not a
// conformant UID, or when a UI value that would have to be inspected cannot be read.
func checkUIDReplacements(ds *DataSet, uids map[UID]UID) error {
	for _, to := range uids {
		if err := to.Validate(); err != nil {
			return fmt.Errorf("dicom: a replacement value is not a valid UID: %w", err)
		}
	}
	return checkUIDValuesReadable(ds)
}

func checkUIDValuesReadable(ds *DataSet) error {
	for e := range ds.All() {
		if sv, ok := e.Value.(*sequenceValue); ok {
			for it := range sv.seq.Items() {
				if err := checkUIDValuesReadable(it.DataSet); err != nil {
					return err
				}
			}
			continue
		}
		if e.VR != VRUI {
			continue
		}
		if _, ok := materialise(e.Value); !ok {
			return &ValueError{Tag: e.Tag, VR: VRUI, Msg: "deferred UID value cannot be loaded"}
		}
	}
	return nil
}

// elementsOf snapshots the elements of ds so the caller can Set while it walks.
func elementsOf(ds *DataSet) []Element {
	out := make([]Element, 0, ds.Len())
	for e := range ds.All() {
		out = append(out, e)
	}
	return out
}

// replacedUIDs returns the values of a UI element after replacement, and whether any
// value changed. Trailing padding is ignored when a value is looked up: the reader
// removes one pad byte, and a non-conformant value can hold more NULL bytes, or SPACE
// in place of NULL.
func replacedUIDs(e Element, uids map[UID]UID) ([]string, bool) {
	if e.VR != VRUI {
		return nil, false
	}
	v, ok := materialise(e.Value)
	if !ok {
		return nil, false
	}
	sv, ok := v.(*Strings)
	if !ok {
		return nil, false
	}
	vals := sv.Strings()
	changed := false
	for i, s := range vals {
		if to, ok := uids[UID(strings.TrimRight(s, " \x00"))]; ok {
			vals[i] = string(to)
			changed = true
		}
	}
	return vals, changed
}

func replaceUIDsInElement(ds *DataSet, e Element, uids map[UID]UID) bool {
	vals, changed := replacedUIDs(e, uids)
	if changed {
		ds.Set(Element{Tag: e.Tag, VR: VRUI, Value: NewStrings(VRUI, vals...)})
	}
	return changed
}

func replaceUIDsInSequence(seq *Sequence, uids map[UID]UID) {
	for it := range seq.Items() {
		for _, e := range elementsOf(it.DataSet) {
			if e.Tag == TagOriginalAttributesSequence {
				continue
			}
			if sv, ok := e.Value.(*sequenceValue); ok {
				replaceUIDsInSequence(sv.seq, uids)
				continue
			}
			replaceUIDsInElement(it.DataSet, e, uids)
		}
	}
}

func sequenceHoldsUID(seq *Sequence, uids map[UID]UID) bool {
	for it := range seq.Items() {
		for e := range it.DataSet.All() {
			if e.Tag == TagOriginalAttributesSequence {
				continue
			}
			if sv, ok := e.Value.(*sequenceValue); ok {
				if sequenceHoldsUID(sv.seq, uids) {
					return true
				}
				continue
			}
			if _, changed := replacedUIDs(e, uids); changed {
				return true
			}
		}
	}
	return false
}

// privateCreatorOf returns the Private Creator element (gggg,00xx) that reserves the
// block of private element t (gggg,xxee) in ds (PS3.5 §7.8.1).
func privateCreatorOf(ds *DataSet, t Tag) (Element, bool) {
	if t.Group()%2 == 0 || t.Element() <= 0x00FF {
		return Element{}, false
	}
	return ds.Get(NewTag(t.Group(), t.Element()>>8))
}

// ReplaceStudyInstanceUID sets the top-level Study Instance UID (0020,000D) of ds to
// uid and changes nothing else. A nested study reference, which is a sequence item
// element that holds the UID of the study, keeps its value even when it equals the
// value that is replaced. Use ReplaceUIDs to replace a UID at every nesting level.
//
// It returns the previous value in the form ReplaceUIDs returns it: a data set that
// holds the Study Instance UID element as it was stored. Pass it to
// AppendOriginalAttributes to record the change. The stored value does not have to be
// a conformant UID; it is recorded as received, and the element is written with VR
// UI. When uid equals the stored value, trailing NUL and SPACE padding ignored,
// nothing changes and the returned data set is empty; there is then no change to
// record, and AppendOriginalAttributes rejects it.
//
// A Study Instance UID that is absent, empty, multi-valued or cannot be loaded as
// text is an error, and so is a uid that is not a conformant UID. A value that holds
// only padding is empty. A value that was read with VR UN is held as bytes and cannot
// be loaded as text. A data set without a Study Instance UID does not gain one. On an
// error ds is unmodified.
func (ds *DataSet) ReplaceStudyInstanceUID(uid UID) (*DataSet, error) {
	if err := uid.Validate(); err != nil {
		return nil, fmt.Errorf("dicom: a replacement value is not a valid UID: %w", err)
	}
	e, ok := ds.Get(TagStudyInstanceUID)
	if !ok {
		return nil, studyInstanceUIDError("element is absent")
	}
	vals, ok := ds.GetStrings(TagStudyInstanceUID)
	switch {
	case !ok:
		return nil, studyInstanceUIDError("value cannot be loaded as text")
	case len(vals) > 1:
		return nil, studyInstanceUIDError("element holds more than one value")
	case len(vals) == 0:
		return nil, studyInstanceUIDError("element is empty")
	}
	// A value set in memory is not split at the value delimiter, but it is written as
	// more than one value.
	if strings.Contains(vals[0], "\\") {
		return nil, studyInstanceUIDError("element holds more than one value")
	}
	// The reader removes one pad byte. A non-conformant value can hold more.
	stored := strings.TrimRight(vals[0], " \x00")
	if stored == "" {
		return nil, studyInstanceUIDError("element is empty")
	}
	previous := NewDataSet()
	if stored == string(uid) {
		return previous, nil
	}
	previous.Set(e)
	ds.Set(Element{Tag: TagStudyInstanceUID, VR: VRUI, Value: NewStrings(VRUI, string(uid))})
	return previous, nil
}

func studyInstanceUIDError(msg string) error {
	return &ValueError{Tag: TagStudyInstanceUID, VR: VRUI, Msg: msg}
}
