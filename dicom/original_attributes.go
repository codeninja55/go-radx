package dicom

import (
	"errors"
	"regexp"
	"strings"
	"time"
)

// Defined Terms for Reason for the Attribute Modification (0400,0565), PS3.3
// Table C.12.1.1.9-1.
const (
	// ReasonCoerce: values were replaced, added or removed to match the receiving
	// system, for example during import or reconciliation.
	ReasonCoerce = "COERCE"
	// ReasonCorrect: incorrect values were replaced or removed, or correct values added.
	ReasonCorrect = "CORRECT"
	// ReasonConvert: values were replaced, added or removed during a conversion.
	ReasonConvert = "CONVERT"
)

// OriginalAttributes describes one modification of a data set, as one item of the
// Original Attributes Sequence (0400,0561) records it (PS3.3 C.12.1.1.9).
type OriginalAttributes struct {
	// ModifiedAt is the Attribute Modification DateTime (0400,0562). Required.
	ModifiedAt time.Time
	// ModifyingSystem is the Modifying System (0400,0563), a single LO value.
	// Required.
	ModifyingSystem string
	// Reason is the Reason for the Attribute Modification (0400,0565), a single CS
	// value. The Reason constants are its Defined Terms; another CS value is allowed.
	// Required.
	Reason string
	// SourceOfPreviousValues is the Source of Previous Values (0400,0564), a single LO
	// value. It is Type 2: the element is written empty when this is "".
	SourceOfPreviousValues string
	// Previous holds the modified or removed attributes with their previous values.
	// It becomes the single item of the Modified Attributes Sequence (0400,0550).
	// Required and not empty; DataSet.ReplaceUIDs returns it for a UID replacement.
	Previous *DataSet
}

// attributeModificationLayout is the DT form of (0400,0562): microseconds and a UTC
// offset, so the recorded instant does not depend on the reader's time zone.
const attributeModificationLayout = "20060102150405.000000-0700"

// codeStringRE is one non-empty CS value: at most 16 bytes of upper-case letters,
// digits, SPACE and underscore (PS3.5 Table 6.2-1).
var codeStringRE = regexp.MustCompile(`^[0-9A-Z _]{1,16}$`)

// AppendOriginalAttributes records m as a new item at the end of the Original
// Attributes Sequence (0400,0561) of ds, creating the sequence when it is absent.
// Existing items are preserved, as PS3.3 C.12.1.1.9 requires. The item holds a clone
// of m.Previous. An incomplete m, an m whose Previous holds no attribute (nothing
// was modified), or a value that is not a single value of its VR is rejected, and ds
// is unmodified.
func (ds *DataSet) AppendOriginalAttributes(m OriginalAttributes) error {
	switch {
	case m.ModifiedAt.IsZero():
		return errors.New("dicom: original attributes: ModifiedAt is required")
	case strings.TrimSpace(m.ModifyingSystem) == "":
		return errors.New("dicom: original attributes: ModifyingSystem is required")
	case strings.Contains(m.ModifyingSystem, `\`):
		return &ValueError{Tag: TagModifyingSystem, VR: VRLO, Msg: "value contains a backslash"}
	case strings.TrimSpace(m.Reason) == "":
		return errors.New("dicom: original attributes: Reason is required")
	case !codeStringRE.MatchString(m.Reason):
		return &ValueError{Tag: TagReasonForTheAttributeModification, VR: VRCS,
			Msg: "value must be at most 16 characters from A-Z, 0-9, SPACE and underscore"}
	case strings.Contains(m.SourceOfPreviousValues, `\`):
		return &ValueError{Tag: TagSourceOfPreviousValues, VR: VRLO, Msg: "value contains a backslash"}
	case m.Previous == nil:
		return errors.New("dicom: original attributes: Previous is required")
	case m.Previous.Len() == 0:
		return errors.New("dicom: original attributes: Previous holds no modified attribute")
	}

	var seq *Sequence
	if e, ok := ds.Get(TagOriginalAttributesSequence); ok {
		sv, isSeq := e.Value.(*sequenceValue)
		if !isSeq {
			return &ValueError{Tag: TagOriginalAttributesSequence, VR: e.VR, Msg: "existing element is not a sequence"}
		}
		seq = sv.seq
	}

	item := NewDataSet()
	if m.SourceOfPreviousValues == "" {
		item.SetEmpty(TagSourceOfPreviousValues)
	} else {
		item.SetString(TagSourceOfPreviousValues, m.SourceOfPreviousValues)
	}
	item.SetString(TagAttributeModificationDateTime, m.ModifiedAt.Format(attributeModificationLayout))
	item.SetString(TagModifyingSystem, m.ModifyingSystem)
	item.SetString(TagReasonForTheAttributeModification, m.Reason)
	item.Set(Element{
		Tag:   TagModifiedAttributesSequence,
		VR:    VRSQ,
		Value: NewSequenceValue(NewSequence(m.Previous.Clone())),
	})

	if seq == nil {
		ds.Set(Element{Tag: TagOriginalAttributesSequence, VR: VRSQ, Value: NewSequenceValue(NewSequence(item))})
		return nil
	}
	seq.Append(item)
	return nil
}
