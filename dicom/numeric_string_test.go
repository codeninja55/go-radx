package dicom

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// readNumericString reads a synthetic Part 10 stream whose main dataset is one DS or IS
// element carrying raw as its value field, and returns the file and the stream.
func readNumericString(t *testing.T, tag Tag, vr VR, raw string) (*File, []byte) {
	t.Helper()
	stream := part10WithRawMain(t, rawElement(tag, vr, []byte(raw)))
	f, err := Read(bytes.NewReader(stream))
	if err != nil {
		t.Fatalf("Read rejected %s value %q: %v", vr, raw, err)
	}
	return f, stream
}

func decimalStrings(t *testing.T, ds *DataSet, tag Tag) []string {
	t.Helper()
	e, ok := ds.Get(tag)
	if !ok {
		t.Fatalf("element %s is absent", tag)
	}
	dv, ok := e.Value.(*Decimals)
	if !ok {
		t.Fatalf("element %s holds %T, want *Decimals", tag, e.Value)
	}
	out := make([]string, 0, len(dv.Decimals()))
	for _, d := range dv.Decimals() {
		out = append(out, d.String())
	}
	return out
}

// PS3.5 Table 6.2-1 lets a DS or IS value carry leading and trailing spaces, and
// PS3.5 6.4 lets a value of a multi-valued string be empty. Each of these is a
// conformant value field: the reader accepts it, exposes the unpadded values, and
// writes the value field back unchanged.
func TestReadAcceptsPaddedNumericStrings(t *testing.T) {
	sliceThickness := NewTag(0x0018, 0x0050)
	pixelSpacing := NewTag(0x0028, 0x0030)
	instanceNumber := NewTag(0x0020, 0x0013)

	cases := []struct {
		name string
		tag  Tag
		vr   VR
		raw  string
		want []string
	}{
		{"DS leading and trailing space", sliceThickness, VRDS, " 2.50 ", []string{"2.50"}},
		{"DS two trailing spaces", sliceThickness, VRDS, "2.50  ", []string{"2.50"}},
		{"DS two leading spaces", sliceThickness, VRDS, "  2.50", []string{"2.50"}},
		{"DS padded inside a multi-value", pixelSpacing, VRDS, "0.5 \\ 0.25 ", []string{"0.5", "0.25"}},
		{"DS empty trailing component", pixelSpacing, VRDS, `0.5\`, []string{"0.5", ""}},
		{"DS blank trailing component", pixelSpacing, VRDS, "0.5\\  ", []string{"0.5", ""}},
		{"DS empty leading component", pixelSpacing, VRDS, `\0.25 `, []string{"", "0.25"}},
		{"IS leading and trailing space", instanceNumber, VRIS, " 12 ", []string{"12"}},
		{"IS two trailing spaces", instanceNumber, VRIS, "12  ", []string{"12"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, stream := readNumericString(t, tc.tag, tc.vr, tc.raw)

			if got := decimalStrings(t, f.DataSet, tc.tag); !slices.Equal(got, tc.want) {
				t.Errorf("values = %q, want %q", got, tc.want)
			}

			var out bytes.Buffer
			if err := Write(&out, f); err != nil {
				t.Fatalf("Write: %v", err)
			}
			if !bytes.Equal(out.Bytes(), stream) {
				t.Errorf("round trip is not byte-identical for value field %q", tc.raw)
			}
		})
	}
}

// A DS or IS value outside the lexical rules of PS3.5 Table 6.2-1 does not fail the
// read. The value field is kept and written back unchanged, the typed accessor
// reports no value, and validation names the element.
func TestReadKeepsNonConformantNumericStrings(t *testing.T) {
	sliceThickness := NewTag(0x0018, 0x0050)
	instanceNumber := NewTag(0x0020, 0x0013)

	cases := []struct {
		name string
		tag  Tag
		vr   VR
		raw  string
		want []string
	}{
		{"DS text", sliceThickness, VRDS, "N/A ", []string{"N/A"}},
		{"DS comma decimal", sliceThickness, VRDS, "2,50", []string{"2,50"}},
		{"DS embedded space", sliceThickness, VRDS, "2 50", []string{"2 50"}},
		{"DS longer than 16 bytes", sliceThickness, VRDS, "1.2345678901234567", []string{"1.2345678901234567"}},
		{"DS one bad value of two", sliceThickness, VRDS, `2.5\N/A `, []string{"2.5", "N/A"}},
		{"IS with a decimal point", instanceNumber, VRIS, "1.5 ", []string{"1.5"}},
		{"IS text", instanceNumber, VRIS, "none", []string{"none"}},
		{"IS outside the 32-bit range", instanceNumber, VRIS, "4294967296", []string{"4294967296"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, stream := readNumericString(t, tc.tag, tc.vr, tc.raw)

			if got := decimalStrings(t, f.DataSet, tc.tag); !slices.Equal(got, tc.want) {
				t.Errorf("values = %q, want %q", got, tc.want)
			}

			var out bytes.Buffer
			if err := Write(&out, f); err != nil {
				t.Fatalf("Write: %v", err)
			}
			if !bytes.Equal(out.Bytes(), stream) {
				t.Errorf("round trip is not byte-identical for value field %q", tc.raw)
			}

			issues := f.DataSet.ValidateValues()
			if len(issues) != 1 {
				t.Fatalf("ValidateValues reported %d issues, want 1: %v", len(issues), issues)
			}
			if issues[0].Tag != tc.tag || issues[0].VR != tc.vr {
				t.Errorf("issue names %s %s, want %s %s", issues[0].Tag, issues[0].VR, tc.tag, tc.vr)
			}
			if msg := issues[0].Error(); bytes.Contains([]byte(msg), []byte(tc.want[len(tc.want)-1])) {
				t.Errorf("issue text carries the value: %q", msg)
			}
		})
	}
}

func TestNonConformantNumericStringHasNoTypedValue(t *testing.T) {
	sliceThickness := NewTag(0x0018, 0x0050)
	instanceNumber := NewTag(0x0020, 0x0013)

	f, _ := readNumericString(t, sliceThickness, VRDS, "N/A ")
	if d, ok := f.DataSet.GetDecimal(sliceThickness); ok {
		t.Errorf("GetDecimal returned %q for a value that is not a decimal", d.String())
	}

	f, _ = readNumericString(t, instanceNumber, VRIS, "none")
	if n, ok := f.DataSet.GetInt(instanceNumber); ok {
		t.Errorf("GetInt returned %d for a value that is not an integer", n)
	}

	f, _ = readNumericString(t, sliceThickness, VRDS, `\2.5`)
	if d, ok := f.DataSet.GetDecimal(sliceThickness); ok {
		t.Errorf("GetDecimal returned %q for an empty first value", d.String())
	}
}

func TestValidateValuesAcceptsConformantNumericStrings(t *testing.T) {
	pixelSpacing := NewTag(0x0028, 0x0030)
	for _, raw := range []string{"0.5\\0.25", " 0.5 \\ 0.25 ", `0.5\`, "-1.5E+3 ", "+12", ""} {
		f, _ := readNumericString(t, pixelSpacing, VRDS, raw)
		if issues := f.DataSet.ValidateValues(); len(issues) != 0 {
			t.Errorf("value field %q reported %v", raw, issues)
		}
	}
}

func TestValidateValuesReachesSequenceItems(t *testing.T) {
	sliceThickness := NewTag(0x0018, 0x0050)
	f, _ := readNumericString(t, sliceThickness, VRDS, "N/A ")
	inner := f.DataSet

	outer := NewDataSet()
	outer.Set(Element{Tag: NewTag(0x0008, 0x1140), VR: VRSQ, Value: NewSequenceValue(NewSequence(inner))})
	issues := outer.ValidateValues()
	if len(issues) != 1 || issues[0].Tag != sliceThickness {
		t.Fatalf("ValidateValues on the enclosing data set = %v, want one issue at %s", issues, sliceThickness)
	}
}

// Window Center and Window Width pair by index. A value that is not a decimal must
// not shift the values after it into a different pair.
func TestWindowingIgnoresWindowWithNonConformantValue(t *testing.T) {
	stream := part10WithRawMain(t, slices.Concat(
		rawElement(TagWindowCenter, VRDS, []byte(`N/A\40`)),
		rawElement(TagWindowWidth, VRDS, []byte(`400\80`)),
	))
	f, err := Read(bytes.NewReader(stream))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	in := []float64{0, 40, 100}
	out, err := ApplyWindowing(in, f.DataSet, 0, 0, 255)
	if err != nil {
		t.Fatalf("ApplyWindowing: %v", err)
	}
	if !slices.Equal(out, in) {
		t.Errorf("ApplyWindowing = %v, want the input unchanged because the window is not usable", out)
	}
}

// A value longer than the DS cap is kept as text and is never parsed, so the cost of
// a hostile value field stays linear in its length.
func TestOverLongNumericStringHasNoNumericValue(t *testing.T) {
	sliceThickness := NewTag(0x0018, 0x0050)
	long := strings.Repeat("0", 4095) + "1"
	f, stream := readNumericString(t, sliceThickness, VRDS, long)

	e, _ := f.DataSet.Get(sliceThickness)
	d := e.Value.(*Decimals).Decimals()[0]
	if d.String() != long {
		t.Errorf("text of the over-long value was not kept")
	}
	if _, ok := d.Float64(); ok {
		t.Errorf("Float64 reported a value for a DS longer than 16 bytes")
	}
	var out bytes.Buffer
	if err := Write(&out, f); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if !bytes.Equal(out.Bytes(), stream) {
		t.Errorf("round trip is not byte-identical")
	}
}

// PS3.5 6.4: delimiters alone, without any value, are an empty element value.
func TestDelimiterOnlyNumericStringIsEmpty(t *testing.T) {
	pixelSpacing := NewTag(0x0028, 0x0030)
	for _, raw := range []string{`\\\\`, "  ", `\ \ `} {
		f, stream := readNumericString(t, pixelSpacing, VRDS, raw)
		if got := decimalStrings(t, f.DataSet, pixelSpacing); len(got) != 0 {
			t.Errorf("value field %q decoded to %d values, want none", raw, len(got))
		}
		if issues := f.DataSet.ValidateValues(); len(issues) != 0 {
			t.Errorf("value field %q reported %v", raw, issues)
		}
		var out bytes.Buffer
		if err := Write(&out, f); err != nil {
			t.Fatalf("Write: %v", err)
		}
		if !bytes.Equal(out.Bytes(), stream) {
			t.Errorf("round trip is not byte-identical for value field %q", raw)
		}
	}
}

// A value that is not a decimal marshals as a JSON string, so text that happens to
// be valid JSON can never become JSON structure.
func TestNonDecimalMarshalsAsJSONString(t *testing.T) {
	sliceThickness := NewTag(0x0018, 0x0050)
	for raw, want := range map[string]string{
		"null":      `"null"`,
		"true":      `"true"`,
		`{"a":1} `:  `"{\"a\":1}"`,
		"[1]\\2.5 ": `"[1]"`,
	} {
		f, _ := readNumericString(t, sliceThickness, VRDS, raw)
		e, _ := f.DataSet.Get(sliceThickness)
		got, err := json.Marshal(e.Value.(*Decimals).Decimals()[0])
		if err != nil {
			t.Fatalf("json.Marshal of value field %q: %v", raw, err)
		}
		if string(got) != want {
			t.Errorf("value field %q marshalled to %s, want %s", raw, got, want)
		}
	}
}

// Text outside the DS repertoire has no numeric value, even where a general number
// parser would accept it: a binary exponent, or an infinity.
func TestTextOutsideDSRepertoireHasNoNumericValue(t *testing.T) {
	sliceThickness := NewTag(0x0018, 0x0050)
	for _, raw := range []string{"1p3 ", "Inf ", "+inf"} {
		f, _ := readNumericString(t, sliceThickness, VRDS, raw)
		if d, ok := f.DataSet.GetDecimal(sliceThickness); ok {
			t.Errorf("GetDecimal returned %q for value field %q", d.String(), raw)
		}
		e, _ := f.DataSet.Get(sliceThickness)
		d := e.Value.(*Decimals).Decimals()[0]
		if d.IsValid() {
			t.Errorf("IsValid is true for value field %q", raw)
		}
		if _, ok := d.Float64(); ok {
			t.Errorf("Float64 reported a value for value field %q", raw)
		}
	}
}

// A DS value within the repertoire and the 16-byte cap whose exponent is too large
// for any finite number carries no number. Every accessor agrees on that: the value
// is not valid, has no float64, is not returned by GetDecimal, marshals as a JSON
// string, and is reported by validation. The text and the value field are kept.
func TestOverflowingExponentHasNoNumericValue(t *testing.T) {
	sliceThickness := NewTag(0x0018, 0x0050)
	for _, raw := range []string{"1e999999999 ", "-1E999999999", "1e2147483647"} {
		f, stream := readNumericString(t, sliceThickness, VRDS, raw)
		want := strings.TrimSpace(raw)

		e, _ := f.DataSet.Get(sliceThickness)
		dv := e.Value.(*Decimals)
		d := dv.Decimals()[0]
		if d.String() != want {
			t.Errorf("value field %q kept text %q, want %q", raw, d.String(), want)
		}
		if d.IsValid() {
			t.Errorf("IsValid is true for value field %q", raw)
		}
		if _, ok := d.Float64(); ok {
			t.Errorf("Float64 reported a value for value field %q", raw)
		}
		if got, ok := f.DataSet.GetDecimal(sliceThickness); ok {
			t.Errorf("GetDecimal returned %q for value field %q", got.String(), raw)
		}
		if got, err := json.Marshal(d); err != nil || string(got) != `"`+want+`"` {
			t.Errorf("json.Marshal of value field %q = %s, %v; want a JSON string", raw, got, err)
		}
		if err := dv.Validate(); err == nil {
			t.Errorf("Validate accepted value field %q", raw)
		}

		var out bytes.Buffer
		if err := Write(&out, f); err != nil {
			t.Fatalf("Write: %v", err)
		}
		if !bytes.Equal(out.Bytes(), stream) {
			t.Errorf("round trip is not byte-identical for value field %q", raw)
		}
	}
}

func TestDecimalIsValid(t *testing.T) {
	good, err := ParseDecimal("2.50")
	if err != nil {
		t.Fatalf("ParseDecimal: %v", err)
	}
	if !good.IsValid() {
		t.Error("IsValid is false for a parsed decimal")
	}
	if (Decimal{}).IsValid() {
		t.Error("IsValid is true for the zero Decimal")
	}
}

// A DS value read as a deferred value is validated like any other.
func TestValidateValuesChecksDeferredValues(t *testing.T) {
	sliceThickness := NewTag(0x0018, 0x0050)
	path := filepath.Join(t.TempDir(), "deferred.dcm")
	if err := os.WriteFile(path, part10WithRawMain(t, rawElement(sliceThickness, VRDS, []byte("N/A "))), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	f, err := ReadFile(path, WithDeferredValues(0))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if e, _ := f.DataSet.Get(sliceThickness); e.Value != nil {
		if _, deferred := e.Value.(*DeferredValue); !deferred {
			t.Fatalf("value was not deferred (%T); the test does not cover the deferred path", e.Value)
		}
	}
	issues := f.DataSet.ValidateValues()
	if len(issues) != 1 || issues[0].Tag != sliceThickness {
		t.Fatalf("ValidateValues = %v, want one issue at %s", issues, sliceThickness)
	}
}

// ValidateValues loads a deferred value only when it has to check it. A deferred
// value of any other VR, such as pixel data, stays deferred: loading it would read the
// whole value into memory, which is what deferral exists to avoid.
func TestValidateValuesDoesNotLoadOtherDeferredValues(t *testing.T) {
	const size = 4 << 20
	// One Explicit VR Little Endian OB element in the long form: tag, VR, two reserved
	// bytes, 32-bit length, value.
	element := append([]byte{0x29, 0x00, 0x01, 0x10, 'O', 'B', 0, 0, 0, 0, 0x40, 0}, make([]byte, size)...)
	path := filepath.Join(t.TempDir(), "deferred.dcm")
	if err := os.WriteFile(path, part10WithRawMain(t, element), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	f, err := ReadFile(path, WithDeferredValues(1024))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if e, _ := f.DataSet.Get(NewTag(0x0029, 0x1001)); e.Value != nil {
		if _, deferred := e.Value.(*DeferredValue); !deferred {
			t.Fatalf("value was not deferred (%T); the test does not cover the deferred path", e.Value)
		}
	}

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	issues := f.DataSet.ValidateValues()
	runtime.ReadMemStats(&after)
	if len(issues) != 0 {
		t.Errorf("ValidateValues reported %v for a data set with no DS or IS value", issues)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > size/4 {
		t.Errorf("ValidateValues allocated %d bytes; it loaded a deferred value it does not check", allocated)
	}
}
