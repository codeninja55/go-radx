package dicom

import (
	"bytes"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// The helpers below assemble a Part 10 object by hand, so an input never comes from
// the writer under test. Old UIDs have an even length and new UIDs an odd length, so
// every replacement changes the padded length and forces enclosing defined-length
// items and sequences to be re-counted.

const (
	uidFixClass     = "1.2.840.10008.5.1.4.1.1.2"
	uidFixOldStudy  = "1.2.826.0.1.3680043.8.498.100000001"
	uidFixOldSeries = "1.2.826.0.1.3680043.8.498.100000002"
	uidFixOldSOP    = "1.2.826.0.1.3680043.8.498.100000003"
	uidFixOldRef    = "1.2.826.0.1.3680043.8.498.100000004"
	uidFixNewStudy  = "2.25.11111111111111111111111111111111111"
	uidFixNewSeries = "2.25.222222222222222222222222222222222222222"
	uidFixNewSOP    = "2.25.3333333333333333333333333333333333333"
	uidFixNewRef    = "2.25.44444444444444444444444444444444444444444"
)

var (
	uidFixMap = map[UID]UID{
		uidFixOldStudy: uidFixNewStudy, uidFixOldSeries: uidFixNewSeries,
		uidFixOldSOP: uidFixNewSOP, uidFixOldRef: uidFixNewRef,
	}
	uidFixReferencedSeries = NewTag(0x0008, 0x1115)
	uidFixReferencedSOPSeq = NewTag(0x0008, 0x1199)
	uidFixReferencedSOP    = NewTag(0x0008, 0x1155)
)

func uidFixLE16(v uint16) []byte { return binary.LittleEndian.AppendUint16(nil, v) }
func uidFixLE32(v uint32) []byte { return binary.LittleEndian.AppendUint32(nil, v) }

func uidFixPad(v string, pad byte) []byte {
	if len(v)%2 == 1 {
		return append([]byte(v), pad)
	}
	return []byte(v)
}

// uidFixElement encodes one Explicit VR Little Endian element.
func uidFixElement(group, element uint16, vr string, length uint32, value []byte) []byte {
	tag := slices.Concat(uidFixLE16(group), uidFixLE16(element))
	switch vr {
	case "OB", "OW", "SQ", "UN":
		return slices.Concat(tag, []byte(vr), []byte{0, 0}, uidFixLE32(length), value)
	default:
		return slices.Concat(tag, []byte(vr), uidFixLE16(uint16(length)), value)
	}
}

func uidFixUI(group, element uint16, uids ...string) []byte {
	v := uidFixPad(strings.Join(uids, `\`), 0x00)
	return uidFixElement(group, element, "UI", uint32(len(v)), v)
}

func uidFixDefinedItem(content []byte) []byte {
	return slices.Concat(uidFixLE16(0xFFFE), uidFixLE16(0xE000), uidFixLE32(uint32(len(content))), content)
}

func uidFixUndefinedItem(content []byte) []byte {
	return slices.Concat(
		uidFixLE16(0xFFFE), uidFixLE16(0xE000), uidFixLE32(0xFFFFFFFF), content,
		uidFixLE16(0xFFFE), uidFixLE16(0xE00D), uidFixLE32(0),
	)
}

func uidFixPixelData() []byte {
	return uidFixElement(0x7FE0, 0x0010, "OW", 8, []byte{0, 1, 2, 3, 4, 5, 6, 7})
}

// uidFixFile is a synthetic Part 10 object in Explicit VR Little Endian. A
// defined-length sequence holds a defined-length item, which holds an
// undefined-length sequence with an undefined-length item. UIDs to replace sit at
// the top level, at both nested levels, in a multi-valued element and in a private
// element.
func uidFixFile() []byte {
	version := uidFixPad("SYNTH_TEST_1", ' ')
	group := slices.Concat(
		uidFixElement(0x0002, 0x0001, "OB", 2, []byte{0x00, 0x01}),
		uidFixUI(0x0002, 0x0002, uidFixClass),
		uidFixUI(0x0002, 0x0003, uidFixOldSOP),
		uidFixUI(0x0002, 0x0010, string(ExplicitVRLittleEndian)),
		uidFixUI(0x0002, 0x0012, "1.2.826.0.1.3680043.8.498.1"),
		uidFixElement(0x0002, 0x0013, "SH", uint32(len(version)), version),
	)
	inner := slices.Concat(
		uidFixUndefinedItem(slices.Concat(
			uidFixUI(0x0008, 0x1150, uidFixClass),
			uidFixUI(0x0008, 0x1155, uidFixOldRef),
		)),
		uidFixLE16(0xFFFE), uidFixLE16(0xE0DD), uidFixLE32(0),
	)
	referencedSeries := uidFixDefinedItem(slices.Concat(
		uidFixElement(0x0008, 0x1199, "SQ", 0xFFFFFFFF, inner),
		uidFixUI(0x0020, 0x000E, uidFixOldSeries),
	))
	creator := uidFixPad("ACME SYNTHETIC", ' ')
	dataSet := slices.Concat(
		uidFixUI(0x0008, 0x0016, uidFixClass),
		uidFixUI(0x0008, 0x0018, uidFixOldSOP),
		uidFixElement(0x0008, 0x1115, "SQ", uint32(len(referencedSeries)), referencedSeries),
		uidFixElement(0x0010, 0x0010, "PN", 18, []byte("SYNTHETIC^PATIENT ")),
		uidFixUI(0x0020, 0x000D, uidFixOldStudy),
		uidFixUI(0x0020, 0x000E, uidFixOldSeries),
		uidFixUI(0x0020, 0x9161, "1.2.826.0.1.3680043.8.498.555", uidFixOldRef),
		uidFixElement(0x0029, 0x0010, "LO", uint32(len(creator)), creator),
		uidFixUI(0x0029, 0x1001, uidFixOldStudy),
		uidFixPixelData(),
	)
	return slices.Concat(
		make([]byte, 128), []byte("DICM"),
		uidFixElement(0x0002, 0x0000, "UL", 4, uidFixLE32(uint32(len(group)))),
		group, dataSet,
	)
}

func uidFixRead(t *testing.T) *File {
	t.Helper()
	f, err := Read(bytes.NewReader(uidFixFile()))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	return f
}

func uidFixWrite(t *testing.T, f *File) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := Write(&out, f); err != nil {
		t.Fatalf("Write: %v", err)
	}
	return out.Bytes()
}

// nestedReferencedSOP returns the Referenced SOP Instance UID two sequence levels down.
func nestedReferencedSOP(t *testing.T, ds *DataSet) string {
	t.Helper()
	outer, ok := ds.GetSequence(uidFixReferencedSeries)
	if !ok {
		t.Fatalf("%s is not a sequence", uidFixReferencedSeries)
	}
	for item := range outer.Items() {
		inner, ok := item.DataSet.GetSequence(uidFixReferencedSOPSeq)
		if !ok {
			t.Fatalf("%s is not a sequence", uidFixReferencedSOPSeq)
		}
		for leaf := range inner.Items() {
			uid, _ := leaf.DataSet.GetString(uidFixReferencedSOP)
			return uid
		}
	}
	t.Fatal("nested Referenced SOP Instance UID not found")
	return ""
}

func TestFileReplaceUIDsAtEveryNestingLevel(t *testing.T) {
	f := uidFixRead(t)
	if _, err := f.ReplaceUIDs(uidFixMap); err != nil {
		t.Fatalf("ReplaceUIDs: %v", err)
	}
	out := uidFixWrite(t, f)

	for old := range uidFixMap {
		if bytes.Contains(out, []byte(old)) {
			t.Errorf("replaced UID %s is still in the written file", old)
		}
	}
	if !bytes.HasSuffix(out, uidFixPixelData()) {
		t.Errorf("pixel data element is not the unchanged tail of the written file")
	}

	g, err := Read(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("re-read: %v", err)
	}
	if g.Meta.MediaStorageSOPInstanceUID != uidFixNewSOP {
		t.Errorf("File Meta SOP Instance UID = %q, want %q", g.Meta.MediaStorageSOPInstanceUID, uidFixNewSOP)
	}
	if g.Meta.MediaStorageSOPClassUID != uidFixClass {
		t.Errorf("File Meta SOP Class UID changed to %q", g.Meta.MediaStorageSOPClassUID)
	}
	for tag, want := range map[Tag]string{
		TagSOPInstanceUID: uidFixNewSOP, TagStudyInstanceUID: uidFixNewStudy,
		TagSeriesInstanceUID: uidFixNewSeries, NewTag(0x0029, 0x1001): uidFixNewStudy,
	} {
		if got, _ := g.DataSet.GetString(tag); got != want {
			t.Errorf("%s = %q, want %q", tag, got, want)
		}
	}
	if got, _ := g.DataSet.GetStrings(NewTag(0x0020, 0x9161)); !slices.Equal(got, []string{"1.2.826.0.1.3680043.8.498.555", uidFixNewRef}) {
		t.Errorf("multi-valued UID element = %q", got)
	}
	if got := nestedReferencedSOP(t, g.DataSet); got != uidFixNewRef {
		t.Errorf("nested Referenced SOP Instance UID = %q, want %q", got, uidFixNewRef)
	}
}

// PS3.3 C.12.1.1.9: a changed top-level attribute is recorded with its previous
// value, a change inside a sequence records the entire prior value of the enclosing
// top-level sequence, and a private element is recorded with its private creator.
func TestReplaceUIDsReturnsPreviousTopLevelValues(t *testing.T) {
	f := uidFixRead(t)
	previous, err := f.DataSet.ReplaceUIDs(uidFixMap)
	if err != nil {
		t.Fatalf("ReplaceUIDs: %v", err)
	}

	var tags []Tag
	for e := range previous.All() {
		tags = append(tags, e.Tag)
	}
	want := []Tag{
		TagSOPInstanceUID, uidFixReferencedSeries, TagStudyInstanceUID, TagSeriesInstanceUID,
		NewTag(0x0020, 0x9161), NewTag(0x0029, 0x0010), NewTag(0x0029, 0x1001),
	}
	if !slices.Equal(tags, want) {
		t.Fatalf("previous values hold %v, want %v", tags, want)
	}
	if got, _ := previous.GetString(TagStudyInstanceUID); got != uidFixOldStudy {
		t.Errorf("previous Study Instance UID = %q, want %q", got, uidFixOldStudy)
	}
	if got := nestedReferencedSOP(t, previous); got != uidFixOldRef {
		t.Errorf("previous nested Referenced SOP Instance UID = %q, want %q", got, uidFixOldRef)
	}
	if got := nestedReferencedSOP(t, f.DataSet); got != uidFixNewRef {
		t.Errorf("data set nested Referenced SOP Instance UID = %q, want %q", got, uidFixNewRef)
	}
}

func TestReplaceUIDsWithNoMatchChangesNothing(t *testing.T) {
	f := uidFixRead(t)
	previous, err := f.ReplaceUIDs(map[UID]UID{"1.2.3": "1.2.4"})
	if err != nil {
		t.Fatalf("ReplaceUIDs: %v", err)
	}
	if previous.Len() != 0 {
		t.Errorf("previous values hold %d attributes, want none", previous.Len())
	}
	if !bytes.Equal(uidFixWrite(t, f), uidFixFile()) {
		t.Errorf("file is not byte-identical after a replacement that matched nothing")
	}
}

func TestReplaceUIDsRejectsInvalidReplacementBeforeAnyChange(t *testing.T) {
	f := uidFixRead(t)
	_, err := f.ReplaceUIDs(map[UID]UID{uidFixOldStudy: uidFixNewStudy, uidFixOldSOP: "not.a.uid"})
	if err == nil {
		t.Fatal("ReplaceUIDs accepted a replacement that is not a UID")
	}
	if !bytes.Equal(uidFixWrite(t, f), uidFixFile()) {
		t.Errorf("file changed although the replacement was rejected")
	}
}

func uidFixModification(previous *DataSet) OriginalAttributes {
	return OriginalAttributes{
		ModifiedAt:             time.Date(2026, 12, 5, 1, 2, 3, 0, time.UTC),
		ModifyingSystem:        "SYNTH_GATEWAY",
		Reason:                 ReasonCoerce,
		SourceOfPreviousValues: "SYNTH_SOURCE",
		Previous:               previous,
	}
}

func TestAppendOriginalAttributesRecordsPreviousValues(t *testing.T) {
	f := uidFixRead(t)
	previous, err := f.ReplaceUIDs(uidFixMap)
	if err != nil {
		t.Fatalf("ReplaceUIDs: %v", err)
	}
	if err := f.DataSet.AppendOriginalAttributes(uidFixModification(previous)); err != nil {
		t.Fatalf("AppendOriginalAttributes: %v", err)
	}

	g, err := Read(bytes.NewReader(uidFixWrite(t, f)))
	if err != nil {
		t.Fatalf("re-read: %v", err)
	}
	seq, ok := g.DataSet.GetSequence(TagOriginalAttributesSequence)
	if !ok || seq.Len() != 1 {
		t.Fatalf("Original Attributes Sequence was not written as one item")
	}
	for item := range seq.Items() {
		for tag, want := range map[Tag]string{
			TagAttributeModificationDateTime:     "20261205010203.000000+0000",
			TagModifyingSystem:                   "SYNTH_GATEWAY",
			TagReasonForTheAttributeModification: "COERCE",
			TagSourceOfPreviousValues:            "SYNTH_SOURCE",
		} {
			if got, _ := item.DataSet.GetString(tag); got != want {
				t.Errorf("%s = %q, want %q", tag, got, want)
			}
		}
		modified, ok := item.DataSet.GetSequence(TagModifiedAttributesSequence)
		if !ok || modified.Len() != 1 {
			t.Fatalf("Modified Attributes Sequence does not hold exactly one item")
		}
		for m := range modified.Items() {
			if got, _ := m.DataSet.GetString(TagSOPInstanceUID); got != uidFixOldSOP {
				t.Errorf("recorded SOP Instance UID = %q, want %q", got, uidFixOldSOP)
			}
			if got := nestedReferencedSOP(t, m.DataSet); got != uidFixOldRef {
				t.Errorf("recorded nested Referenced SOP Instance UID = %q, want %q", got, uidFixOldRef)
			}
		}
	}
	if got, _ := g.DataSet.GetString(TagSOPInstanceUID); got != uidFixNewSOP {
		t.Errorf("SOP Instance UID outside the record = %q, want %q", got, uidFixNewSOP)
	}
}

// PS3.3 C.12.1.1.9: existing items of the Original Attributes Sequence are preserved,
// and a later replacement must not rewrite the previous values they record.
func TestOriginalAttributesSurviveALaterReplacement(t *testing.T) {
	f := uidFixRead(t)
	previous, err := f.ReplaceUIDs(uidFixMap)
	if err != nil {
		t.Fatalf("ReplaceUIDs: %v", err)
	}
	if err := f.DataSet.AppendOriginalAttributes(uidFixModification(previous)); err != nil {
		t.Fatalf("AppendOriginalAttributes: %v", err)
	}

	again, err := f.ReplaceUIDs(map[UID]UID{uidFixNewStudy: "2.25.5", uidFixOldSOP: "2.25.6"})
	if err != nil {
		t.Fatalf("second ReplaceUIDs: %v", err)
	}
	if err := f.DataSet.AppendOriginalAttributes(uidFixModification(again)); err != nil {
		t.Fatalf("second AppendOriginalAttributes: %v", err)
	}

	seq, _ := f.DataSet.GetSequence(TagOriginalAttributesSequence)
	if seq.Len() != 2 {
		t.Fatalf("Original Attributes Sequence holds %d items, want 2", seq.Len())
	}
	var recorded []string
	for item := range seq.Items() {
		modified, _ := item.DataSet.GetSequence(TagModifiedAttributesSequence)
		for m := range modified.Items() {
			sop, _ := m.DataSet.GetString(TagSOPInstanceUID)
			study, _ := m.DataSet.GetString(TagStudyInstanceUID)
			recorded = append(recorded, sop, study)
		}
	}
	if want := []string{uidFixOldSOP, uidFixOldStudy, "", uidFixNewStudy}; !slices.Equal(recorded, want) {
		t.Errorf("recorded previous values = %q, want %q", recorded, want)
	}
}

func TestAppendOriginalAttributesRejectsIncompleteRecord(t *testing.T) {
	previous := NewDataSet()
	previous.SetString(TagStudyInstanceUID, uidFixOldStudy)
	complete := uidFixModification(previous)
	if err := NewDataSet().AppendOriginalAttributes(complete); err != nil {
		t.Fatalf("AppendOriginalAttributes rejected the complete record: %v", err)
	}
	cases := map[string]func(*OriginalAttributes){
		"no modification time":            func(m *OriginalAttributes) { m.ModifiedAt = time.Time{} },
		"no modifying system":             func(m *OriginalAttributes) { m.ModifyingSystem = "" },
		"blank modifying system":          func(m *OriginalAttributes) { m.ModifyingSystem = "   " },
		"multi-valued modifying system":   func(m *OriginalAttributes) { m.ModifyingSystem = `SYNTH\GATEWAY` },
		"no reason":                       func(m *OriginalAttributes) { m.Reason = "" },
		"blank reason":                    func(m *OriginalAttributes) { m.Reason = " " },
		"multi-valued reason":             func(m *OriginalAttributes) { m.Reason = `COERCE\CORRECT` },
		"lower-case reason":               func(m *OriginalAttributes) { m.Reason = "coerce" },
		"reason over 16 bytes":            func(m *OriginalAttributes) { m.Reason = "COERCE_COERCE_COE" },
		"reason outside the repertoire":   func(m *OriginalAttributes) { m.Reason = "COERCE-1" },
		"multi-valued source of previous": func(m *OriginalAttributes) { m.SourceOfPreviousValues = `SYNTH\SOURCE` },
		"no previous values":              func(m *OriginalAttributes) { m.Previous = nil },
		"empty previous values":           func(m *OriginalAttributes) { m.Previous = NewDataSet() },
	}
	for name, breakIt := range cases {
		m := complete
		breakIt(&m)
		ds := NewDataSet()
		if err := ds.AppendOriginalAttributes(m); err == nil {
			t.Errorf("%s: AppendOriginalAttributes returned nil error", name)
		}
		if ds.Len() != 0 {
			t.Errorf("%s: data set changed although the record was rejected", name)
		}
	}

	// Source of Previous Values is Type 2: present, and empty when unknown.
	m := complete
	m.SourceOfPreviousValues = ""
	ds := NewDataSet()
	if err := ds.AppendOriginalAttributes(m); err != nil {
		t.Fatalf("AppendOriginalAttributes with no source: %v", err)
	}
	seq, _ := ds.GetSequence(TagOriginalAttributesSequence)
	for item := range seq.Items() {
		if _, ok := item.DataSet.Get(TagSourceOfPreviousValues); !ok {
			t.Errorf("Source of Previous Values is absent, want present and empty")
		}
	}
}

// PS3.3 C.12.1.1.9 lists Defined Terms for the reason, so another CS value is allowed.
func TestAppendOriginalAttributesAcceptsAReasonOutsideTheDefinedTerms(t *testing.T) {
	previous := NewDataSet()
	previous.SetString(TagStudyInstanceUID, uidFixOldStudy)
	m := uidFixModification(previous)
	m.Reason = "SITE MERGE 2_ABC"
	ds := NewDataSet()
	if err := ds.AppendOriginalAttributes(m); err != nil {
		t.Fatalf("AppendOriginalAttributes: %v", err)
	}
	seq, _ := ds.GetSequence(TagOriginalAttributesSequence)
	for item := range seq.Items() {
		if got, _ := item.DataSet.GetString(TagReasonForTheAttributeModification); got != m.Reason {
			t.Errorf("reason = %q, want %q", got, m.Reason)
		}
	}
}

// A replacement that matched nothing changed nothing, so there is no modification to
// record: the documented ReplaceUIDs then AppendOriginalAttributes sequence fails.
func TestAppendOriginalAttributesRejectsAReplacementThatMatchedNothing(t *testing.T) {
	f := uidFixRead(t)
	previous, err := f.ReplaceUIDs(map[UID]UID{"1.2.3": "1.2.4"})
	if err != nil {
		t.Fatalf("ReplaceUIDs: %v", err)
	}
	if err := f.DataSet.AppendOriginalAttributes(uidFixModification(previous)); err == nil {
		t.Fatal("AppendOriginalAttributes recorded a modification that did not happen")
	}
	if !bytes.Equal(uidFixWrite(t, f), uidFixFile()) {
		t.Errorf("file changed although the record was rejected")
	}
}

// PS3.3 C.12.1.1.9.1: a private element in the Modified Attributes Sequence is
// accompanied by its Private Creator, also when the element is a sequence.
func TestReplaceUIDsRecordsThePrivateCreatorOfAChangedPrivateSequence(t *testing.T) {
	creator := uidFixPad("SYNTH CREATOR", ' ')
	item := uidFixDefinedItem(uidFixUI(0x0008, 0x1155, uidFixOldRef))
	in := slices.Concat(
		uidFixElement(0x0029, 0x0010, "LO", uint32(len(creator)), creator),
		uidFixElement(0x0029, 0x1020, "SQ", uint32(len(item)), item),
	)
	ds, err := DecodeDataSet(bytes.NewReader(in), ExplicitVRLittleEndian)
	if err != nil {
		t.Fatalf("DecodeDataSet: %v", err)
	}
	previous, err := ds.ReplaceUIDs(uidFixMap)
	if err != nil {
		t.Fatalf("ReplaceUIDs: %v", err)
	}
	var tags []Tag
	for e := range previous.All() {
		tags = append(tags, e.Tag)
	}
	if want := []Tag{NewTag(0x0029, 0x0010), NewTag(0x0029, 0x1020)}; !slices.Equal(tags, want) {
		t.Fatalf("previous values hold %v, want %v", tags, want)
	}
	if got, _ := previous.GetString(NewTag(0x0029, 0x0010)); got != "SYNTH CREATOR" {
		t.Errorf("recorded Private Creator = %q, want %q", got, "SYNTH CREATOR")
	}
}

// UIDs can link back to a patient, so neither the source nor the replacement UID
// appears in the error text.
func TestReplaceUIDsErrorOmitsTheUIDs(t *testing.T) {
	const bad = "1.2.826.0.1.3680043.8.498.0999"
	_, err := uidFixRead(t).ReplaceUIDs(map[UID]UID{uidFixOldSOP: bad})
	if err == nil {
		t.Fatal("ReplaceUIDs accepted a replacement with a leading-zero component")
	}
	for _, uid := range []string{uidFixOldSOP, bad} {
		if strings.Contains(err.Error(), uid) {
			t.Errorf("error %q contains the UID %s", err, uid)
		}
	}
	var ve *ValueError
	if !errors.As(err, &ve) {
		t.Errorf("error %q does not wrap the UID validation error", err)
	}
}

func TestFileReplaceUIDsRejectsAFileWithoutADataSet(t *testing.T) {
	for name, f := range map[string]*File{"nil file": nil, "no data set": {}} {
		if _, err := f.ReplaceUIDs(uidFixMap); err == nil {
			t.Errorf("%s: ReplaceUIDs returned nil error", name)
		}
	}

	// The File Meta is optional: without it only the data set is changed.
	ds := NewDataSet()
	ds.SetString(TagStudyInstanceUID, uidFixOldStudy)
	if _, err := (&File{DataSet: ds}).ReplaceUIDs(uidFixMap); err != nil {
		t.Fatalf("ReplaceUIDs without File Meta: %v", err)
	}
	if got, _ := ds.GetString(TagStudyInstanceUID); got != uidFixNewStudy {
		t.Errorf("Study Instance UID = %q, want %q", got, uidFixNewStudy)
	}
}

// uidFixNestedOriginalAttributes decodes a data set whose Referenced Series Sequence
// item holds outer, then an Original Attributes Sequence recording uidFixOldRef.
func uidFixNestedOriginalAttributes(t *testing.T, outer []byte) *DataSet {
	t.Helper()
	recorded := uidFixDefinedItem(uidFixUI(0x0008, 0x1155, uidFixOldRef))
	item := uidFixDefinedItem(slices.Concat(
		outer,
		uidFixElement(0x0400, 0x0561, "SQ", uint32(len(recorded)), recorded),
	))
	in := uidFixElement(0x0008, 0x1115, "SQ", uint32(len(item)), item)
	ds, err := DecodeDataSet(bytes.NewReader(in), ExplicitVRLittleEndian)
	if err != nil {
		t.Fatalf("DecodeDataSet: %v", err)
	}
	return ds
}

// nestedRecordedSOP returns the Referenced SOP Instance UID that the Original
// Attributes Sequence inside the Referenced Series Sequence item records.
func nestedRecordedSOP(t *testing.T, ds *DataSet) string {
	t.Helper()
	outer, _ := ds.GetSequence(uidFixReferencedSeries)
	for item := range outer.Items() {
		oas, ok := item.DataSet.GetSequence(TagOriginalAttributesSequence)
		if !ok {
			t.Fatal("nested Original Attributes Sequence not found")
		}
		for rec := range oas.Items() {
			uid, _ := rec.DataSet.GetString(uidFixReferencedSOP)
			return uid
		}
	}
	t.Fatal("nested recorded Referenced SOP Instance UID not found")
	return ""
}

// An Original Attributes Sequence records previous values wherever it is, so a match
// inside one nested in a sequence item is neither replaced nor counted as a change.
func TestReplaceUIDsLeavesANestedOriginalAttributesSequence(t *testing.T) {
	t.Run("only match is recorded", func(t *testing.T) {
		ds := uidFixNestedOriginalAttributes(t, nil)
		previous, err := ds.ReplaceUIDs(uidFixMap)
		if err != nil {
			t.Fatalf("ReplaceUIDs: %v", err)
		}
		if previous.Len() != 0 {
			t.Errorf("previous values hold %d attributes, want none", previous.Len())
		}
		if got := nestedRecordedSOP(t, ds); got != uidFixOldRef {
			t.Errorf("recorded value = %q, want %q", got, uidFixOldRef)
		}
	})
	t.Run("sibling match is replaced", func(t *testing.T) {
		ds := uidFixNestedOriginalAttributes(t, uidFixUI(0x0020, 0x000E, uidFixOldSeries))
		previous, err := ds.ReplaceUIDs(uidFixMap)
		if err != nil {
			t.Fatalf("ReplaceUIDs: %v", err)
		}
		if _, ok := previous.Get(uidFixReferencedSeries); !ok {
			t.Errorf("previous values do not hold the changed sequence")
		}
		outer, _ := ds.GetSequence(uidFixReferencedSeries)
		for item := range outer.Items() {
			if got, _ := item.DataSet.GetString(TagSeriesInstanceUID); got != uidFixNewSeries {
				t.Errorf("Series Instance UID = %q, want %q", got, uidFixNewSeries)
			}
		}
		if got := nestedRecordedSOP(t, ds); got != uidFixOldRef {
			t.Errorf("recorded value = %q, want %q", got, uidFixOldRef)
		}
	})
}

// Some writers pad a UID with SPACE in place of NULL. The padding is not part of the
// UID, so the value still matches its key.
func TestReplaceUIDsMatchesASpacePaddedUID(t *testing.T) {
	in := uidFixElement(0x0020, 0x000D, "UI", 8, []byte("1.2.3.4 "))
	ds, err := DecodeDataSet(bytes.NewReader(in), ExplicitVRLittleEndian)
	if err != nil {
		t.Fatalf("DecodeDataSet: %v", err)
	}
	previous, err := ds.ReplaceUIDs(map[UID]UID{"1.2.3.4": "1.2.3.5"})
	if err != nil {
		t.Fatalf("ReplaceUIDs: %v", err)
	}
	if got, _ := ds.GetString(TagStudyInstanceUID); got != "1.2.3.5" {
		t.Errorf("Study Instance UID = %q, want %q", got, "1.2.3.5")
	}
	if previous.Len() != 1 {
		t.Errorf("previous values hold %d attributes, want 1", previous.Len())
	}
}

// The reader removes one pad byte. A non-conformant writer can add more NULL bytes;
// they are not part of the UID, so the value still matches its key.
func TestReplaceUIDsMatchesAUIDWithExtraNULPadding(t *testing.T) {
	stored := "1.2.3.4\x00\x00\x00"
	in := uidFixElement(0x0020, 0x000D, "UI", uint32(len(stored)), []byte(stored))
	ds, err := DecodeDataSet(bytes.NewReader(in), ExplicitVRLittleEndian)
	if err != nil {
		t.Fatalf("DecodeDataSet: %v", err)
	}
	item := NewDataSet()
	item.SetString(TagReferencedSOPInstanceUID, "1.2.3.9\x00\x00")
	ds.Set(Element{Tag: TagReferencedStudySequence, VR: VRSQ, Value: NewSequenceValue(NewSequence(item))})

	previous, err := ds.ReplaceUIDs(map[UID]UID{"1.2.3.4": "1.2.3.5", "1.2.3.9": "1.2.3.10"})
	if err != nil {
		t.Fatalf("ReplaceUIDs: %v", err)
	}
	if got, _ := ds.GetString(TagStudyInstanceUID); got != "1.2.3.5" {
		t.Errorf("Study Instance UID = %q, want %q", got, "1.2.3.5")
	}
	if got, _ := item.GetString(TagReferencedSOPInstanceUID); got != "1.2.3.10" {
		t.Errorf("nested Referenced SOP Instance UID = %q, want %q", got, "1.2.3.10")
	}
	if previous.Len() != 2 {
		t.Errorf("previous values hold %d attributes, want 2", previous.Len())
	}
}
