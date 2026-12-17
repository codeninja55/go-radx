package convert

import (
	"strings"
	"testing"

	"github.com/codeninja55/go-radx/fhir/r5"
	"github.com/codeninja55/go-radx/hl7v2"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
)

func TestORULegacyCharsetTextRoundTrip(t *testing.T) {
	wire := []byte(reverseORUHeader + reverseORURequest +
		"OBX|1|ST|1^Narrative^L||caf\xe9 r\xf4le " + `\XE9\` + "||||||F\r")
	msg, err := hl7v2.Parse(wire, hl7v2.WithCharset(charmap.ISO8859_1))
	mustConvertORU(t, err)
	for _, release := range []string{"r4", "r5"} {
		t.Run(release, func(t *testing.T) {
			var rebuilt *hl7v2.Message
			var value string
			if release == "r4" {
				dr, obs, report, err := ORUToDiagnosticReportR4(msg)
				mustConvertORU(t, err)
				value = string(*obs[0].ValueString)
				mustHaveNoTextLoss(t, report)
				rebuilt, _, err = DiagnosticReportToORUR4(dr, obs, nil, nil)
				mustConvertORU(t, err)
			} else {
				dr, obs, report, err := ORUToDiagnosticReportR5(msg)
				mustConvertORU(t, err)
				value = string(*obs[0].ValueString)
				mustHaveNoTextLoss(t, report)
				rebuilt, _, err = DiagnosticReportToORUR5(dr, obs, nil, nil)
				mustConvertORU(t, err)
			}
			if want := "café rôle é"; value != want {
				t.Errorf("valueString = %q, want %q", value, want)
			}
			back, _ := rebuilt.UnescapeText(rebuilt.AllOBX()[0].Value[0])
			if back != value {
				t.Errorf("round-tripped OBX-5 = %q, want %q", back, value)
			}
			reparsed, err := hl7v2.Parse([]byte(rebuilt.String()))
			mustConvertORU(t, err)
			back, _ = reparsed.UnescapeText(reparsed.AllOBX()[0].Value[0])
			if back != value {
				t.Errorf("serialized OBX-5 = %q, want %q", back, value)
			}
		})
	}
}

func TestORUUndecodableHexTextIsReported(t *testing.T) {
	checkHexLoss(t, reverseORUHeader, `text\XFF\`)
}

func TestORUHexTextRequiresExplicitDecoder(t *testing.T) {
	for _, tc := range []struct {
		label, escaped string
		charset        encoding.Encoding
	}{
		{"BIG-5", `\XA4A4\`, traditionalchinese.Big5},
		{"GB 18030-2000", `\XD6D0\`, simplifiedchinese.GB18030},
	} {
		t.Run(tc.label, func(t *testing.T) {
			header := strings.TrimSuffix(reverseORUHeader, "\r") + "||||||" + tc.label + "\r"
			checkHexLoss(t, header, tc.escaped)
			checkHexLoss(t, header, `\X41\`)

			msg, err := hl7v2.Parse([]byte(header+reverseORURequest+
				"OBX|1|ST|1^Narrative^L||"+tc.escaped+"||||||F\r"), hl7v2.WithCharset(tc.charset))
			mustConvertORU(t, err)
			_, obs, report, err := ORUToDiagnosticReportR5(msg)
			mustConvertORU(t, err)
			mustHaveNoTextLoss(t, report)
			if got := string(*obs[0].ValueString); got != "中" {
				t.Errorf("valueString = %q, want 中", got)
			}
		})
	}
}

func checkHexLoss(t *testing.T, header, want string) {
	t.Helper()
	msg, err := hl7v2.Parse([]byte(header + reverseORURequest +
		"OBX|1|ST|1^Narrative^L||" + want + "||||||F\r"))
	mustConvertORU(t, err)
	for _, release := range []string{"r4", "r5"} {
		t.Run(release, func(t *testing.T) {
			var value string
			var report *Report
			if release == "r4" {
				_, obs, r, err := ORUToDiagnosticReportR4(msg)
				mustConvertORU(t, err)
				value, report = string(*obs[0].ValueString), r
			} else {
				_, obs, r, err := ORUToDiagnosticReportR5(msg)
				mustConvertORU(t, err)
				value, report = string(*obs[0].ValueString), r
			}
			if value != want {
				t.Errorf("valueString = %q, want %q", value, want)
			}
			if len(report.Dropped) != 1 || report.Dropped[0].Source != "OBX-5 ObservationValue" {
				t.Errorf("want one loss for OBX-5, got %+v", report.Dropped)
			}
		})
	}
}

func TestORUHexTextUsesMSH18Charset(t *testing.T) {
	header := strings.Replace(reverseORUHeader, "|2.5.1\r", "|2.5.1||||||8859/1\r", 1)
	msg := parseReverseORU(t, header+reverseORURequest+
		`OBX|1|ST|1^Narrative^L||caf\XE9\||||||F\r`)
	_, obs, report, err := ORUToDiagnosticReportR5(msg)
	mustConvertORU(t, err)
	if got, want := string(*obs[0].ValueString), "café"; got != want {
		t.Errorf("valueString = %q, want %q", got, want)
	}
	mustHaveNoTextLoss(t, report)
}

// canonicalORU is a representative ORU^R01 with header, patient, an observation
// request (OBR), and a mix of OBX value types: a numeric result with units, a
// reference range, and an abnormal flag (NM); a coded result (CWE); and a free-
// text narrative (TX). The OBR observation date/time carries a -0500 offset so it
// renders as a full FHIR dateTime.
const canonicalORU = "MSH|^~\\&|LIS|HOSP|EMR|HOSP|202605311230-0500||ORU^R01|MSGORU1|P|2.4\r" +
	"PID|||555-44-4444^^^HOSP^MR||EVERYWOMAN^EVE^E^^^^L||19620320|F\r" +
	"OBR|1|PLACER123|FILLER456|24331-1^LIPID PANEL^LN|||202605311231-0500\r" +
	"OBX|1|NM|2093-3^CHOLESTEROL^LN||242|mg/dL^mg/dL^UCUM|0-200|H|||F\r" +
	"OBX|2|CWE|664-3^SPECIMEN APPEARANCE^LN||CLEAR^Clear^L|||N|||F\r" +
	"OBX|3|TX|8251-1^NARRATIVE^LN||Sample mildly lipemic.|||||\r"

func TestORUToDiagnosticReportR5(t *testing.T) {
	msg, err := hl7v2.Parse([]byte(canonicalORU))
	if err != nil {
		t.Fatalf("parse ORU: %v", err)
	}

	dr, obs, report, err := ORUToDiagnosticReportR5(msg)
	if err != nil {
		t.Fatalf("ORUToDiagnosticReportR5: %v", err)
	}
	if dr == nil {
		t.Fatal("DiagnosticReport is nil")
	}
	_ = report

	// OBR-4 becomes the required DiagnosticReport.code.
	if dr.Code == nil || len(dr.Code.Coding) == 0 || dr.Code.Coding[0].Code == nil ||
		*dr.Code.Coding[0].Code != "24331-1" {
		t.Errorf("Code = %+v, want one coding 24331-1", dr.Code)
	}

	// OBR-25 absent -> status defaulted to final and recorded.
	if dr.Status == nil || *dr.Status != r5.DiagnosticReportStatusFinal {
		t.Errorf("Status = %v, want final", dr.Status)
	}

	// PID-3 becomes a logical subject reference — identifier only, never a URL.
	if dr.Subject == nil || dr.Subject.Reference != nil {
		t.Fatalf("Subject = %+v, want a logical identifier reference (no URL)", dr.Subject)
	}
	if dr.Subject.Identifier == nil || dr.Subject.Identifier.Value == nil ||
		*dr.Subject.Identifier.Value != "555-44-4444" {
		t.Errorf("Subject.Identifier.Value = %v, want 555-44-4444", dr.Subject.Identifier)
	}

	// OBR-7 with an offset becomes effectiveDateTime.
	if dr.EffectiveDateTime == nil || string(*dr.EffectiveDateTime) != "2026-05-31T12:31:00-05:00" {
		t.Errorf("EffectiveDateTime = %v, want 2026-05-31T12:31:00-05:00", dr.EffectiveDateTime)
	}

	// Three OBX rows become three Observations, each linked from result[].
	if len(obs) != 3 {
		t.Fatalf("Observations = %d, want 3", len(obs))
	}
	if len(dr.Result) != 3 {
		t.Errorf("result[] = %d links, want 3", len(dr.Result))
	}
	for i, o := range obs {
		if o.ID == nil || *o.ID == "" {
			t.Errorf("Observation[%d] has no id for the result link", i)
		}
	}

	// OBX-1 NM -> valueQuantity carrying the units and a reference range and an
	// abnormal-flag interpretation.
	num := obs[0]
	if num.ValueQuantity == nil || num.ValueQuantity.Value == nil ||
		num.ValueQuantity.Value.String() != "242" {
		t.Errorf("NM valueQuantity = %+v, want 242", num.ValueQuantity)
	}
	if num.ValueQuantity.Code == nil || *num.ValueQuantity.Code != "mg/dL" {
		t.Errorf("NM valueQuantity.code = %v, want mg/dL", num.ValueQuantity.Code)
	}
	if len(num.ReferenceRange) != 1 || num.ReferenceRange[0].Low == nil ||
		num.ReferenceRange[0].High == nil {
		t.Errorf("NM referenceRange = %+v, want one range with low and high", num.ReferenceRange)
	}
	if num.ReferenceRange[0].Low.Value == nil || num.ReferenceRange[0].Low.Value.String() != "0" {
		t.Errorf("referenceRange low = %+v, want 0", num.ReferenceRange[0].Low)
	}
	if num.ReferenceRange[0].High.Value == nil || num.ReferenceRange[0].High.Value.String() != "200" {
		t.Errorf("referenceRange high = %+v, want 200", num.ReferenceRange[0].High)
	}
	if len(num.Interpretation) != 1 || len(num.Interpretation[0].Coding) == 0 ||
		num.Interpretation[0].Coding[0].Code == nil || *num.Interpretation[0].Coding[0].Code != "H" {
		t.Errorf("NM interpretation = %+v, want one coding H", num.Interpretation)
	}

	// OBX-2 CWE -> valueCodeableConcept.
	code := obs[1]
	if code.ValueCodeableConcept == nil || len(code.ValueCodeableConcept.Coding) == 0 ||
		code.ValueCodeableConcept.Coding[0].Code == nil || *code.ValueCodeableConcept.Coding[0].Code != "CLEAR" {
		t.Errorf("CWE valueCodeableConcept = %+v, want coding CLEAR", code.ValueCodeableConcept)
	}

	// OBX-3 TX -> valueString.
	text := obs[2]
	if text.ValueString == nil || string(*text.ValueString) != "Sample mildly lipemic." {
		t.Errorf("TX valueString = %v, want the narrative text", text.ValueString)
	}

	// The DiagnosticReport and each Observation validate by construction.
	if oo := r5.Validate(dr); oo.HasErrors() {
		t.Errorf("DiagnosticReport fails validation: %+v", oo.Issue)
	}
	for i, o := range obs {
		if oo := r5.Validate(o); oo.HasErrors() {
			t.Errorf("Observation[%d] fails validation: %+v", i, oo.Issue)
		}
	}
}

// TestORUToDiagnosticReportR5RejectsNonResult rejects a message that is not an ORU.
func TestORUToDiagnosticReportR5RejectsNonResult(t *testing.T) {
	const orm = "MSH|^~\\&|A|B|C|D|202605311230||ORM^O01|M1|P|2.4\r"
	msg, err := hl7v2.Parse([]byte(orm))
	if err != nil {
		t.Fatalf("parse ORM: %v", err)
	}
	if _, _, _, err := ORUToDiagnosticReportR5(msg); err == nil {
		t.Fatal("error = nil, want ErrUnsupportedSource for a non-ORU message")
	}
}

// TestORUToDiagnosticReportR5NilMessage rejects a nil message fail-closed.
func TestORUToDiagnosticReportR5NilMessage(t *testing.T) {
	if _, _, _, err := ORUToDiagnosticReportR5(nil); err == nil {
		t.Fatal("error = nil, want ErrMalformedSource for a nil message")
	}
}

// TestORUToDiagnosticReportR5NoOBR fails closed when there is no OBR to supply the
// required DiagnosticReport.code.
func TestORUToDiagnosticReportR5NoOBR(t *testing.T) {
	const oru = "MSH|^~\\&|LIS|HOSP|EMR|HOSP|202605311230||ORU^R01|M|P|2.4\r" +
		"PID|||555-44-4444^^^HOSP^MR||EVERYWOMAN^EVE^E^^^^L||19620320|F\r"
	msg, err := hl7v2.Parse([]byte(oru))
	if err != nil {
		t.Fatalf("parse ORU: %v", err)
	}
	if _, _, _, err := ORUToDiagnosticReportR5(msg); err == nil {
		t.Fatal("error = nil, want a fail-closed reject when no OBR is present")
	}
}

// TestORUStatusMapping confirms OBR-25 result status maps to DiagnosticReport.status.
func TestORUStatusMapping(t *testing.T) {
	cases := []struct {
		obr25 string
		want  r5.DiagnosticReportStatus
	}{
		{"F", r5.DiagnosticReportStatusFinal},
		{"P", r5.DiagnosticReportStatusPreliminary},
		{"C", r5.DiagnosticReportStatusCorrected},
		{"X", r5.DiagnosticReportStatusCancelled},
	}
	for _, c := range cases {
		oru := "MSH|^~\\&|LIS|HOSP|EMR|HOSP|202605311230||ORU^R01|M|P|2.4\r" +
			"OBR|1|P1|F1|24331-1^LIPID^LN|||||||||||||||||||||" + c.obr25 + "\r" +
			"OBX|1|TX|8251-1^N^LN||text|||||\r"
		msg, err := hl7v2.Parse([]byte(oru))
		if err != nil {
			t.Fatalf("parse ORU(%s): %v", c.obr25, err)
		}
		dr, _, _, err := ORUToDiagnosticReportR5(msg)
		if err != nil {
			t.Fatalf("ORUToDiagnosticReportR5(%s): %v", c.obr25, err)
		}
		if dr.Status == nil || *dr.Status != c.want {
			t.Errorf("status(%s) = %v, want %v", c.obr25, dr.Status, c.want)
		}
	}
}

// TestOBXToObservationR5ValueTypeDispatch confirms OBX-2 governs value[x] selection.
func TestOBXToObservationR5ValueTypeDispatch(t *testing.T) {
	cases := []struct {
		valueType string
		value     string
		check     func(*testing.T, *r5.Observation)
	}{
		{"NM", "3.14", func(t *testing.T, o *r5.Observation) {
			if o.ValueQuantity == nil || o.ValueQuantity.Value == nil || o.ValueQuantity.Value.String() != "3.14" {
				t.Errorf("NM -> valueQuantity = %+v", o.ValueQuantity)
			}
		}},
		{"ST", "a string", func(t *testing.T, o *r5.Observation) {
			if o.ValueString == nil || string(*o.ValueString) != "a string" {
				t.Errorf("ST -> valueString = %v", o.ValueString)
			}
		}},
		{"FT", "formatted", func(t *testing.T, o *r5.Observation) {
			if o.ValueString == nil || string(*o.ValueString) != "formatted" {
				t.Errorf("FT -> valueString = %v", o.ValueString)
			}
		}},
		{"DT", "20260531", func(t *testing.T, o *r5.Observation) {
			if o.ValueDateTime == nil || string(*o.ValueDateTime) != "2026-05-31" {
				t.Errorf("DT -> valueDateTime = %v", o.ValueDateTime)
			}
		}},
		{"TM", "1230", func(t *testing.T, o *r5.Observation) {
			if o.ValueTime == nil || string(*o.ValueTime) != "12:30:00" {
				t.Errorf("TM -> valueTime = %v", o.ValueTime)
			}
		}},
	}
	for _, c := range cases {
		obx := hl7v2.OBX{
			ValueType:     c.valueType,
			ObservationID: hl7v2.CWE{Code: "X", Text: "test", CodingSystem: "LN"},
			Value:         []string{c.value},
		}
		o, _, ok := obxToObservationR5(obx, &Report{})
		if !ok {
			t.Fatalf("obxToObservationR5(%s) returned ok=false", c.valueType)
		}
		c.check(t, o)
		if oo := r5.Validate(o); oo.HasErrors() {
			t.Errorf("Observation(%s) fails validation: %+v", c.valueType, oo.Issue)
		}
	}
}

// TestOBXUnknownValueTypeDropped confirms an unknown OBX-2 value type produces no
// value[x] and records the drop by locus, never the raw value.
func TestOBXUnknownValueTypeDropped(t *testing.T) {
	obx := hl7v2.OBX{
		ValueType:     "ZZ",
		ObservationID: hl7v2.CWE{Code: "X", Text: "secret-observed", CodingSystem: "LN"},
		Value:         []string{"secret-value-42"},
	}
	o, report, ok := obxToObservationR5(obx, &Report{})
	if !ok {
		t.Fatal("obxToObservationR5 returned ok=false for a coded leaf with an unknown value type")
	}
	if o.ValueQuantity != nil || o.ValueString != nil || o.ValueCodeableConcept != nil {
		t.Errorf("unknown value type set a value[x]: %+v", o)
	}
	if !hasDroppedContaining(report, "OBX-5") {
		t.Errorf("Report.Dropped does not record the unmapped OBX value: %+v", report.Dropped)
	}
	for _, d := range report.Dropped {
		if strings.Contains(d.Source+d.Reason, "secret") {
			t.Errorf("Report leaks a raw OBX value: %+v", d)
		}
	}
}

// TestORUSkippedOBXRecordsDropped confirms an OBX with no OBX-3 identifier (which
// has no FHIR home, since Observation.code is required) is recorded on Report.Dropped
// rather than skipped silently, so the OBX-5 value is not lost without a trace.
func TestORUSkippedOBXRecordsDropped(t *testing.T) {
	const oru = "MSH|^~\\&|LIS|HOSP|EMR|HOSP|202605311230||ORU^R01|MSGORU2|P|2.4\r" +
		"OBR|1|P1|F1|24331-1^LIPID^LN|||202605311230\r" +
		"OBX|1|NM|2093-3^CHOLESTEROL^LN||242|mg/dL^mg/dL^UCUM|||||F\r" +
		"OBX|2|TX|||secret-narrative|||||\r"
	msg, err := hl7v2.Parse([]byte(oru))
	if err != nil {
		t.Fatalf("parse ORU: %v", err)
	}
	_, obs, report, err := ORUToDiagnosticReportR5(msg)
	if err != nil {
		t.Fatalf("ORUToDiagnosticReportR5: %v", err)
	}
	// Only the coded OBX becomes an Observation; the OBX-3-less row is dropped.
	if len(obs) != 1 {
		t.Fatalf("Observations = %d, want 1 (the OBX-3-less row is dropped)", len(obs))
	}
	if !hasDroppedContaining(report, "OBX") {
		t.Errorf("Report.Dropped does not record the skipped OBX: %+v", report.Dropped)
	}
	for _, d := range report.Dropped {
		if strings.Contains(d.Source+d.Reason, "secret-narrative") {
			t.Errorf("Report leaks the raw OBX value: %+v", d)
		}
	}
	// Under strict-loss the skipped OBX escalates to a *LossError.
	if _, _, _, serr := ORUToDiagnosticReportR5(msg, WithStrictLoss()); serr == nil {
		t.Error("error = nil under WithStrictLoss, want a *LossError for the skipped OBX")
	}
}

// TestOBXUnparsableTemporalDropped confirms a non-empty but unparsable DT/TM OBX-5
// records a Dropped entry and emits no value-less Observation value[x].
func TestOBXUnparsableTemporalDropped(t *testing.T) {
	cases := []struct {
		name      string
		valueType string
		value     string
		locus     string
	}{
		{"DT", "DT", "not-a-date", "DT/TS"},
		{"TS", "TS", "20XX0531", "DT/TS"},
		{"TM", "TM", "99:99", "TM"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			obx := hl7v2.OBX{
				ValueType:     c.valueType,
				ObservationID: hl7v2.CWE{Code: "X", Text: "test", CodingSystem: "LN"},
				Value:         []string{c.value},
			}
			o, report, ok := obxToObservationR5(obx, &Report{})
			if !ok {
				t.Fatalf("obxToObservationR5(%s) returned ok=false for a coded leaf", c.valueType)
			}
			if o.ValueDateTime != nil || o.ValueTime != nil {
				t.Errorf("%s set a value[x] for an unparsable value: %+v", c.valueType, o)
			}
			if !hasDroppedContaining(report, c.locus) {
				t.Errorf("%s did not record a Dropped entry: %+v", c.valueType, report.Dropped)
			}
			for _, d := range report.Dropped {
				if strings.Contains(d.Source+d.Reason, c.value) {
					t.Errorf("Report leaks the raw temporal value: %+v", d)
				}
			}
			if oo := r5.Validate(o); oo.HasErrors() {
				t.Errorf("Observation(%s) fails validation: %+v", c.valueType, oo.Issue)
			}
		})
	}
}

// TestOBXEmptyTemporalNotDropped confirms an empty DT/TM OBX-5 records nothing: an
// absent value is not a loss.
func TestOBXEmptyTemporalNotDropped(t *testing.T) {
	for _, vt := range []string{"DT", "TM"} {
		obx := hl7v2.OBX{
			ValueType:     vt,
			ObservationID: hl7v2.CWE{Code: "X", Text: "test", CodingSystem: "LN"},
			Value:         nil,
		}
		_, report, ok := obxToObservationR5(obx, &Report{})
		if !ok {
			t.Fatalf("obxToObservationR5(%s) returned ok=false", vt)
		}
		if len(report.Dropped) != 0 {
			t.Errorf("%s with no value recorded a Dropped entry: %+v", vt, report.Dropped)
		}
	}
}

// TestOBXRepeatedValueExtrasDropped confirms repeated OBX-5 values map the first to
// value[x] and record the unconverted repetitions on Report.Dropped (never the raw
// values), so nothing is lost silently and strict-loss can escalate it.
func TestOBXRepeatedValueExtrasDropped(t *testing.T) {
	obx := hl7v2.OBX{
		ValueType:     "ST",
		ObservationID: hl7v2.CWE{Code: "X", Text: "test", CodingSystem: "LN"},
		Value:         []string{"first-value", "second-value", "third-value"},
	}
	o, report, ok := obxToObservationR5(obx, &Report{})
	if !ok {
		t.Fatal("obxToObservationR5 returned ok=false")
	}
	if o.ValueString == nil || string(*o.ValueString) != "first-value" {
		t.Errorf("valueString = %v, want the first OBX-5 repetition", o.ValueString)
	}
	if !hasDroppedContaining(report, "OBX-5") {
		t.Errorf("Report.Dropped does not record the extra OBX-5 repetitions: %+v", report.Dropped)
	}
	for _, d := range report.Dropped {
		if strings.Contains(d.Source+d.Reason, "second-value") || strings.Contains(d.Source+d.Reason, "third-value") {
			t.Errorf("Report leaks a raw OBX-5 repetition: %+v", d)
		}
	}
	if oo := r5.Validate(o); oo.HasErrors() {
		t.Errorf("Observation fails validation: %+v", oo.Issue)
	}
}

func mustHaveNoTextLoss(t *testing.T, report *Report) {
	t.Helper()
	for _, field := range report.Dropped {
		if field.Source == "OBX-5 ObservationValue" {
			t.Fatalf("unexpected OBX-5 loss: %+v", field)
		}
	}
}
