package dicom

import (
	"fmt"
	"math"
	"strings"
)

// maxISLen is the PS3.5 byte cap for a single IS value.
const maxISLen = 12

// Validate reports the first value that breaks the lexical rules PS3.5 Table 6.2-1
// sets for the VR: the character repertoire, the 16-byte (DS) or 12-byte (IS) cap
// measured without padding, and for IS the 32-bit signed range. The padding the
// table permits and an empty value (PS3.5 §6.4) conform. The returned *ValueError
// carries the position of the value, never its text.
func (v *Decimals) Validate() error {
	if ve := v.fault(); ve != nil {
		return ve
	}
	return nil
}

func (v *Decimals) fault() *ValueError {
	for i, d := range v.vals {
		if msg := numericStringFault(v.vr, d); msg != "" {
			return &ValueError{VR: v.vr, Msg: fmt.Sprintf("value %d of %d %s", i+1, len(v.vals), msg)}
		}
	}
	return nil
}

// ValidateValues reports every element whose value breaks the lexical rules of its
// VR, in tag order, descending into sequence items. It checks the VRs the reader
// accepts without failing the read on a non-conformant value: DS and IS. It returns
// nil when every checked value conforms. Each *ValueError names the element's tag
// and VR and never carries the value.
func (ds *DataSet) ValidateValues() []*ValueError {
	var out []*ValueError
	for e := range ds.All() {
		switch v := e.Value.(type) {
		case *Decimals:
			if ve := v.fault(); ve != nil {
				ve.Tag = e.Tag
				out = append(out, ve)
			}
		case *sequenceValue:
			for it := range v.seq.Items() {
				out = append(out, it.DataSet.ValidateValues()...)
			}
		}
	}
	return out
}

// numericStringFault describes why d does not conform to vr's lexical rules, or
// returns "" when it conforms.
func numericStringFault(vr VR, d Decimal) string {
	s := d.lexical
	if s == "" {
		return ""
	}
	if vr == VRIS {
		return integerStringFault(d)
	}
	switch {
	case len(s) > maxDSLen:
		return fmt.Sprintf("exceeds %d bytes", maxDSLen)
	case strings.Trim(s, "0123456789+-Ee.") != "":
		return "has a character outside the DS repertoire"
	case d.val == nil || d.val.IsInf():
		return "is not a decimal string"
	}
	return ""
}

func integerStringFault(d Decimal) string {
	s := d.lexical
	digits := strings.TrimLeft(s, "+-")
	switch {
	case len(s) > maxISLen:
		return fmt.Sprintf("exceeds %d bytes", maxISLen)
	case digits == "" || len(s)-len(digits) > 1 || strings.Trim(digits, "0123456789") != "":
		return "is not an integer string"
	}
	n, ok := d.Int64()
	if !ok || n < math.MinInt32 || n > math.MaxInt32 {
		return "is outside the 32-bit signed range"
	}
	return ""
}
