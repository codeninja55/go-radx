package dicom

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var studyFixPrivateCopy = NewTag(0x0029, 0x1001)

// studyFixDataSet returns the data set of the synthetic file with two nested study
// references added, each holding the Study Instance UID of the file: one as a Study
// Instance UID in a Request Attributes Sequence item, one as the Referenced SOP
// Instance UID of a Referenced Study Sequence item.
func studyFixDataSet(t *testing.T) *DataSet {
	t.Helper()
	ds := uidFixRead(t).DataSet

	request := NewDataSet()
	request.SetString(TagStudyInstanceUID, uidFixOldStudy)
	ds.Set(Element{Tag: TagRequestAttributesSequence, VR: VRSQ, Value: NewSequenceValue(NewSequence(request))})

	referenced := NewDataSet()
	referenced.SetString(TagReferencedSOPInstanceUID, uidFixOldStudy)
	ds.Set(Element{Tag: TagReferencedStudySequence, VR: VRSQ, Value: NewSequenceValue(NewSequence(referenced))})
	return ds
}

func studyFixNested(t *testing.T, ds *DataSet, sequence, tag Tag) string {
	t.Helper()
	seq, ok := ds.GetSequence(sequence)
	if !ok {
		t.Fatalf("%s is not a sequence", sequence)
	}
	for item := range seq.Items() {
		v, _ := item.DataSet.GetString(tag)
		return v
	}
	t.Fatalf("%s has no item", sequence)
	return ""
}

func studyFixEncode(t *testing.T, ds *DataSet) []byte {
	t.Helper()
	f := uidFixRead(t)
	f.DataSet = ds
	return uidFixWrite(t, f)
}

func TestReplaceStudyInstanceUIDChangesTheTopLevelOnly(t *testing.T) {
	ds := studyFixDataSet(t)

	if _, err := ds.ReplaceStudyInstanceUID(uidFixNewStudy); err != nil {
		t.Fatalf("ReplaceStudyInstanceUID: %v", err)
	}

	if got, _ := ds.GetString(TagStudyInstanceUID); got != uidFixNewStudy {
		t.Errorf("Study Instance UID = %q, want %q", got, uidFixNewStudy)
	}
	for what, check := range map[string]struct{ got, want string }{
		"Series Instance UID":                   {mustString(t, ds, TagSeriesInstanceUID), uidFixOldSeries},
		"SOP Instance UID":                      {mustString(t, ds, TagSOPInstanceUID), uidFixOldSOP},
		"private element holding the study UID": {mustString(t, ds, studyFixPrivateCopy), uidFixOldStudy},
		"Request Attributes Sequence study UID": {studyFixNested(t, ds, TagRequestAttributesSequence, TagStudyInstanceUID), uidFixOldStudy},
		"Referenced Study Sequence instance":    {studyFixNested(t, ds, TagReferencedStudySequence, TagReferencedSOPInstanceUID), uidFixOldStudy},
	} {
		if check.got != check.want {
			t.Errorf("%s = %q, want it unchanged as %q", what, check.got, check.want)
		}
	}
}

func TestReplaceStudyInstanceUIDChangesNoOtherByte(t *testing.T) {
	replaced := studyFixDataSet(t)
	if _, err := replaced.ReplaceStudyInstanceUID(uidFixNewStudy); err != nil {
		t.Fatalf("ReplaceStudyInstanceUID: %v", err)
	}

	// The same data set with only the top-level element set by hand is the
	// independent expectation.
	want := studyFixDataSet(t)
	want.SetString(TagStudyInstanceUID, uidFixNewStudy)

	if !bytes.Equal(studyFixEncode(t, replaced), studyFixEncode(t, want)) {
		t.Errorf("encoded data set differs from one where only (0020,000D) was set")
	}
}

func mustString(t *testing.T, ds *DataSet, tag Tag) string {
	t.Helper()
	v, ok := ds.GetString(tag)
	if !ok {
		t.Fatalf("%s is absent", tag)
	}
	return v
}

// studyFixDecode decodes a data set that holds only a Study Instance UID with the
// given stored bytes, which must have an even length.
func studyFixDecode(t *testing.T, stored string) *DataSet {
	t.Helper()
	in := uidFixElement(0x0020, 0x000D, "UI", uint32(len(stored)), []byte(stored))
	ds, err := DecodeDataSet(bytes.NewReader(in), ExplicitVRLittleEndian)
	if err != nil {
		t.Fatalf("DecodeDataSet: %v", err)
	}
	return ds
}

func TestReplaceStudyInstanceUIDReturnsThePreviousValue(t *testing.T) {
	previous, err := studyFixDataSet(t).ReplaceStudyInstanceUID(uidFixNewStudy)
	if err != nil {
		t.Fatalf("ReplaceStudyInstanceUID: %v", err)
	}
	if previous.Len() != 1 {
		t.Fatalf("previous values hold %d attributes, want only the Study Instance UID", previous.Len())
	}
	if got, _ := previous.GetString(TagStudyInstanceUID); got != uidFixOldStudy {
		t.Errorf("recorded Study Instance UID = %q, want %q", got, uidFixOldStudy)
	}
}

func TestReplaceStudyInstanceUIDRecordKeepsTheStoredValue(t *testing.T) {
	for name, stored := range map[string]string{
		"trailing SPACE":                    "1.2.3.4 ",
		"component with a leading zero":     "1.2.03.4",
		"text that is not a UID, as stored": "STUDY-01",
	} {
		t.Run(name, func(t *testing.T) {
			ds := studyFixDecode(t, stored)
			previous, err := ds.ReplaceStudyInstanceUID(uidFixNewStudy)
			if err != nil {
				t.Fatalf("ReplaceStudyInstanceUID: %v", err)
			}
			if got, _ := previous.GetString(TagStudyInstanceUID); got != stored {
				t.Errorf("recorded Study Instance UID = %q, want the stored value %q", got, stored)
			}
			if got, _ := ds.GetString(TagStudyInstanceUID); got != uidFixNewStudy {
				t.Errorf("Study Instance UID = %q, want %q", got, uidFixNewStudy)
			}
		})
	}
}

func TestAppendOriginalAttributesRecordsAStudyInstanceUIDReplacement(t *testing.T) {
	f := uidFixRead(t)
	f.DataSet = studyFixDataSet(t)
	previous, err := f.DataSet.ReplaceStudyInstanceUID(uidFixNewStudy)
	if err != nil {
		t.Fatalf("ReplaceStudyInstanceUID: %v", err)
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
		modified, ok := item.DataSet.GetSequence(TagModifiedAttributesSequence)
		if !ok || modified.Len() != 1 {
			t.Fatalf("Modified Attributes Sequence does not hold exactly one item")
		}
		for m := range modified.Items() {
			if m.DataSet.Len() != 1 {
				t.Errorf("record holds %d attributes, want only the Study Instance UID", m.DataSet.Len())
			}
			if got, _ := m.DataSet.GetString(TagStudyInstanceUID); got != uidFixOldStudy {
				t.Errorf("recorded Study Instance UID = %q, want %q", got, uidFixOldStudy)
			}
		}
	}
	if got, _ := g.DataSet.GetString(TagStudyInstanceUID); got != uidFixNewStudy {
		t.Errorf("Study Instance UID = %q, want %q", got, uidFixNewStudy)
	}
	if got := studyFixNested(t, g.DataSet, TagRequestAttributesSequence, TagStudyInstanceUID); got != uidFixOldStudy {
		t.Errorf("nested study reference = %q, want it unchanged as %q", got, uidFixOldStudy)
	}
}

func TestReplaceStudyInstanceUIDKeepsAnExistingOriginalAttributesSequence(t *testing.T) {
	f := uidFixRead(t)
	first, err := f.ReplaceUIDs(map[UID]UID{uidFixOldSOP: uidFixNewSOP})
	if err != nil {
		t.Fatalf("ReplaceUIDs: %v", err)
	}
	if err := f.DataSet.AppendOriginalAttributes(uidFixModification(first)); err != nil {
		t.Fatalf("AppendOriginalAttributes: %v", err)
	}
	before, _ := f.DataSet.Get(TagOriginalAttributesSequence)
	want := encodeElementForTest(t, before)

	if _, err := f.DataSet.ReplaceStudyInstanceUID(uidFixNewStudy); err != nil {
		t.Fatalf("ReplaceStudyInstanceUID: %v", err)
	}
	after, _ := f.DataSet.Get(TagOriginalAttributesSequence)
	if !bytes.Equal(encodeElementForTest(t, after), want) {
		t.Errorf("Original Attributes Sequence changed")
	}
}

// encodeElementForTest encodes one element alone, to compare it before and after.
func encodeElementForTest(t *testing.T, e Element) []byte {
	t.Helper()
	ds := NewDataSet()
	ds.Set(Element{Tag: e.Tag, VR: e.VR, Value: cloneValue(e.Value)})
	var out bytes.Buffer
	if err := EncodeDataSet(&out, ds, ExplicitVRLittleEndian); err != nil {
		t.Fatalf("EncodeDataSet: %v", err)
	}
	return out.Bytes()
}

func TestReplaceStudyInstanceUIDWithTheCurrentValueChangesNothing(t *testing.T) {
	for name, stored := range map[string]string{
		"same value":                 "1.2.3.44",
		"stored with trailing SPACE": "1.2.3.4 ",
		"stored with extra NUL":      "1.2.3.4\x00\x00\x00",
	} {
		t.Run(name, func(t *testing.T) {
			ds := studyFixDecode(t, stored)
			before, _ := ds.Get(TagStudyInstanceUID)
			previous, err := ds.ReplaceStudyInstanceUID(UID(strings.TrimRight(stored, " \x00")))
			if err != nil {
				t.Fatalf("ReplaceStudyInstanceUID: %v", err)
			}
			if previous.Len() != 0 {
				t.Errorf("previous values hold %d attributes, want none", previous.Len())
			}
			if after, _ := ds.Get(TagStudyInstanceUID); after.Value != before.Value || after.VR != before.VR {
				t.Errorf("Study Instance UID element was written again although the value is the same")
			}
		})
	}
}

// studyFixUnloadable returns a data set whose Study Instance UID is a deferred value
// that can no longer be loaded, because its source file was truncated after the read.
func studyFixUnloadable(t *testing.T) *DataSet {
	t.Helper()
	path := filepath.Join(t.TempDir(), "deferred.dcm")
	if err := os.WriteFile(path, uidFixFile(), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	f, err := ReadFile(path, WithDeferredValues(0))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	e, _ := f.DataSet.Get(TagStudyInstanceUID)
	deferred, ok := e.Value.(*DeferredValue)
	if !ok {
		t.Fatalf("value was not deferred (%T); the test does not cover the deferred path", e.Value)
	}
	if err := os.Truncate(path, 0); err != nil {
		t.Fatalf("Truncate: %v", err)
	}
	if _, err := deferred.Load(); err == nil {
		t.Fatal("deferred value still loads; the test does not cover the failed load")
	}
	return f.DataSet
}

func TestReplaceStudyInstanceUIDFailsWithoutAChange(t *testing.T) {
	multi := func(*testing.T) *DataSet {
		ds := NewDataSet()
		ds.SetString(TagStudyInstanceUID, uidFixOldStudy, uidFixOldRef)
		return ds
	}
	delimited := func(*testing.T) *DataSet {
		ds := NewDataSet()
		ds.SetString(TagStudyInstanceUID, uidFixOldStudy+"\\"+uidFixOldRef)
		return ds
	}
	unknownVR := func(t *testing.T) *DataSet {
		in := uidFixElement(0x0020, 0x000D, "UN", 8, []byte("1.2.3.44"))
		ds, err := DecodeDataSet(bytes.NewReader(in), ExplicitVRLittleEndian)
		if err != nil {
			t.Fatalf("DecodeDataSet: %v", err)
		}
		return ds
	}
	cases := map[string]struct {
		dataSet     func(*testing.T) *DataSet
		replacement UID
	}{
		"Study Instance UID is absent":        {func(*testing.T) *DataSet { return NewDataSet() }, uidFixNewStudy},
		"Study Instance UID is empty":         {func(*testing.T) *DataSet { ds := NewDataSet(); ds.SetEmpty(TagStudyInstanceUID); return ds }, uidFixNewStudy},
		"Study Instance UID is padding only":  {func(t *testing.T) *DataSet { return studyFixDecode(t, "  ") }, uidFixNewStudy},
		"Study Instance UID is NUL only":      {func(t *testing.T) *DataSet { return studyFixDecode(t, "\x00\x00") }, uidFixNewStudy},
		"Study Instance UID has two values":   {multi, uidFixNewStudy},
		"Study Instance UID has a delimiter":  {delimited, uidFixNewStudy},
		"Study Instance UID cannot be loaded": {studyFixUnloadable, uidFixNewStudy},
		"Study Instance UID has VR UN":        {unknownVR, uidFixNewStudy},
		"replacement is not a UID":            {studyFixDataSet, "1.2.826.0.1.3680043.8.498.0999"},
		"replacement is empty":                {studyFixDataSet, ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ds := tc.dataSet(t)
			before := slices.Collect(ds.All())

			previous, err := ds.ReplaceStudyInstanceUID(tc.replacement)
			if err == nil {
				t.Fatal("ReplaceStudyInstanceUID returned no error")
			}
			if previous != nil {
				t.Errorf("a record was returned with the error")
			}
			ve, ok := errors.AsType[*ValueError](err)
			if !ok {
				t.Fatalf("error %q is not a *ValueError", err)
			}
			if ve.VR != VRUI {
				t.Errorf("error names VR %s, want UI", ve.VR)
			}
			for _, uid := range []string{uidFixOldStudy, uidFixOldRef, string(tc.replacement)} {
				if uid != "" && strings.Contains(err.Error(), uid) {
					t.Errorf("error %q contains the UID %s", err, uid)
				}
			}

			after := slices.Collect(ds.All())
			if len(after) != len(before) {
				t.Fatalf("data set holds %d elements, want %d", len(after), len(before))
			}
			for i, e := range after {
				if e.Tag != before[i].Tag || e.VR != before[i].VR || e.Value != before[i].Value {
					t.Errorf("element %s was changed although the call failed", e.Tag)
				}
			}
		})
	}
}

func TestReplaceStudyInstanceUIDErrorNamesTheTag(t *testing.T) {
	_, err := NewDataSet().ReplaceStudyInstanceUID(uidFixNewStudy)
	ve, ok := errors.AsType[*ValueError](err)
	if !ok {
		t.Fatalf("error %v is not a *ValueError", err)
	}
	if ve.Tag != TagStudyInstanceUID {
		t.Errorf("error names %s, want %s", ve.Tag, TagStudyInstanceUID)
	}
}
