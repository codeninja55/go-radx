package convert

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/codeninja55/go-radx/fhir/r4"
	"github.com/codeninja55/go-radx/fhir/r5"
	"github.com/codeninja55/go-radx/hl7v2"
)

const reverseORUHeader = "MSH|^~\\&|LIS|LAB|EHR|HOSP|20260531124500-0500||ORU^R01^ORU_R01|SYNTHETIC-ORU|P|2.5.1\r"
const reverseORUPatient = "PID|1||PAT1^^^HOSP~PAT2^^^LAB||DOE^JANE^Q||19620320|F|||1 Test St^Suite 3^Sydney^NSW^2000^AUS\r"
const reverseORUVisit = "PV1|1|O|||||||||||||||||VISIT1^^^HOSP\r"
const reverseORUOrder = "ORC|RE|PLACER|FILLER||CM||||20260531123000-0500\r"
const reverseORURequest = "OBR|1|PLACER|FILLER|24331-1^Lipid panel^LN||20260531123100-0500|20260531124000-0500||||||||||||||||||P\r"
const reverseORUResults = "OBX|1|NM|2093-3^Cholesterol^LN||242.00|mg/dL^mg/dL^UCUM|0-200|H~HH|||F\r" +
	"OBX|2|CWE|664-3^Appearance^LN||CLEAR^Clear^L||||||F\r" +
	"OBX|3|ST|8251-1^Narrative^LN||Sample mildly lipemic.||||||F\r" +
	"OBX|4|TS|101^Collected^L||20260531123800.25-0500||||||F\r" +
	"OBX|5|TM|102^Time^L||123800||||||F\r"

func TestDiagnosticReportToORURoundTrip(t *testing.T) {
	input := reverseORUHeader + reverseORUPatient + reverseORUVisit + reverseORUOrder + reverseORURequest + reverseORUResults
	msg := parseReverseORU(t, input)
	patientMsg := parseReverseORU(t, strings.Replace(reverseORUHeader, "ORU^R01^ORU_R01", "ADT^A01", 1)+reverseORUPatient)
	orderMsg := parseReverseORU(t, strings.Replace(reverseORUHeader, "ORU^R01^ORU_R01", "ORM^O01", 1)+
		reverseORUPatient+reverseORUVisit+reverseORUOrder+reverseORURequest)
	header, _ := msg.MSH()
	for _, release := range []string{"r4", "r5"} {
		t.Run(release, func(t *testing.T) {
			var rebuilt *hl7v2.Message
			var report *Report
			var err error
			if release == "r4" {
				dr, obs, _, forwardErr := ORUToDiagnosticReportR4(msg)
				mustConvertORU(t, forwardErr)
				pat, _, forwardErr := ADTToPatientR4(patientMsg)
				mustConvertORU(t, forwardErr)
				order, _, forwardErr := ORMToServiceRequestR4(orderMsg)
				mustConvertORU(t, forwardErr)
				rebuilt, report, err = DiagnosticReportToORUR4(dr, obs, pat, order, WithORUHeader(header), WithORUPatientClass("O"))
			} else {
				dr, obs, _, forwardErr := ORUToDiagnosticReportR5(msg)
				mustConvertORU(t, forwardErr)
				pat, _, forwardErr := ADTToPatientR5(patientMsg)
				mustConvertORU(t, forwardErr)
				order, _, forwardErr := ORMToServiceRequestR5(orderMsg)
				mustConvertORU(t, forwardErr)
				rebuilt, report, err = DiagnosticReportToORUR5(dr, obs, pat, order, WithORUHeader(header), WithORUPatientClass("O"))
			}
			mustConvertORU(t, err)
			if rebuilt.String() != input {
				t.Errorf("round-trip wire mismatch:\n got %q\nwant %q", rebuilt.String(), input)
			}
			for _, drop := range report.Dropped {
				if !strings.HasSuffix(drop.Source, ".id") && drop.Source != "ServiceRequest.intent" {
					t.Errorf("unexpected round-trip loss: %+v", drop)
				}
			}
		})
	}
}

func TestDiagnosticReportToORULoss(t *testing.T) {
	dr, obs, _, err := ORUToDiagnosticReportR5(parseReverseORU(t, canonicalORU))
	mustConvertORU(t, err)
	dr.Conclusion = strPtr("synthetic conclusion")
	dr.Encounter = &r5.Reference{Reference: strPtr("Encounter/no-logical-id")}
	dr.Code.Coding = append(dr.Code.Coding, r5.Coding{Code: strPtr("synthetic-alt-code")})
	badStatus := r5.ObservationStatus("unsupported")
	obs[0].Status = &badStatus
	obs[0].SetValueBoolean(true)
	obs[0].ReferenceRange = append(obs[0].ReferenceRange, r5.ObservationReferenceRange{Text: strPtr("synthetic range")})
	obs[1].SetValueString(r5.FHIRString("left|right^tilde~amp&slash\\\rOBX|never a segment"))
	sr := &r5.ServiceRequest{Identifier: []r5.Identifier{{Value: strPtr("synthetic-untyped-order")}}}
	msg, report, err := DiagnosticReportToORUR5(dr, obs, nil, sr, WithStrictLoss())
	var loss *LossError
	if !errors.As(err, &loss) {
		t.Fatalf("got %v, want LossError", err)
	}
	for _, path := range []string{
		"DiagnosticReport.conclusion", "DiagnosticReport.encounter.reference", "DiagnosticReport.code.coding[1].code",
		"ServiceRequest.identifier[0].value", "Observation[0].status", "Observation[0].valueBoolean", "Observation[0].referenceRange[1].text",
	} {
		if !slices.ContainsFunc(report.Dropped, func(field DroppedField) bool { return field.Source == path }) {
			t.Errorf("missing loss for %s: %+v", path, report.Dropped)
		}
	}
	if strings.Contains(err.Error(), "synthetic") {
		t.Errorf("error disclosed a source value: %v", err)
	}
	parsed := parseReverseORU(t, msg.String())
	if got := len(parsed.AllOBX()); got != 3 {
		t.Fatalf("got %d OBX segments, want 3", got)
	}
	for key, want := range map[string]string{
		"OBX-11": "", "OBX-5": "", "ORC-2": "", "ORC-3": "", "PV1-19": "", "MSH-10": "",
		"OBX2-5": string(*obs[1].ValueString),
	} {
		if got, getErr := parsed.Get(key); getErr != nil || got != want {
			t.Errorf("%s = %q, %v; want %q", key, got, getErr, want)
		}
	}
}

func TestDiagnosticReportToORUMissingReportCode(t *testing.T) {
	if _, _, err := DiagnosticReportToORUR5(nil, nil, nil, nil); !errors.Is(err, ErrMalformedSource) {
		t.Errorf("nil report: got %v, want ErrMalformedSource", err)
	}
	if _, _, err := DiagnosticReportToORUR5(&r5.DiagnosticReport{}, nil, nil, nil); !errors.Is(err, ErrMissingIdentifier) {
		t.Errorf("empty code: got %v, want ErrMissingIdentifier", err)
	}
}

func TestDiagnosticReportToORUEscapedText(t *testing.T) {
	const escaped = `pipe\F\ caret\S\ repeat\R\ amp\T\ slash\E\`
	const decoded = "pipe| caret^ repeat~ amp& slash\\"
	msg := parseReverseORU(t, reverseORUHeader+reverseORURequest+"OBX|1|ST|1^Narrative^L||"+escaped+"||||||F\r")
	for _, release := range []string{"r4", "r5"} {
		t.Run(release, func(t *testing.T) {
			var rebuilt *hl7v2.Message
			var err error
			if release == "r4" {
				dr, obs, _, forwardErr := ORUToDiagnosticReportR4(msg)
				mustConvertORU(t, forwardErr)
				if got := string(*obs[0].ValueString); got != decoded {
					t.Errorf("FHIR value = %q, want %q", got, decoded)
				}
				rebuilt, _, err = DiagnosticReportToORUR4(dr, obs, nil, nil)
			} else {
				dr, obs, _, forwardErr := ORUToDiagnosticReportR5(msg)
				mustConvertORU(t, forwardErr)
				if got := string(*obs[0].ValueString); got != decoded {
					t.Errorf("FHIR value = %q, want %q", got, decoded)
				}
				rebuilt, _, err = DiagnosticReportToORUR5(dr, obs, nil, nil)
			}
			mustConvertORU(t, err)
			if got := rebuilt.AllOBX()[0].Value[0]; got != escaped {
				t.Errorf("OBX-5 = %q, want %q", got, escaped)
			}
		})
	}
}

func TestDiagnosticReportToORUOmitsMissingPatientAndVisit(t *testing.T) {
	dr, obs, _, err := ORUToDiagnosticReportR5(parseReverseORU(t, reverseORUHeader+reverseORURequest+reverseORUResults))
	mustConvertORU(t, err)
	msg, _, err := DiagnosticReportToORUR5(dr, obs, nil, nil)
	mustConvertORU(t, err)
	for _, id := range []string{"PID", "PV1"} {
		if _, ok := msg.Segment(id); ok {
			t.Errorf("found %s despite missing patient and visit context", id)
		}
	}
	partial := &r5.Patient{Identifier: []r5.Identifier{{Value: strPtr("PAT1")}}}
	msg, report, err := DiagnosticReportToORUR5(dr, obs, partial, nil)
	mustConvertORU(t, err)
	if _, ok := msg.Segment("PID"); ok {
		t.Error("found PID despite missing patient name")
	}
	if !slices.ContainsFunc(report.Dropped, func(field DroppedField) bool { return field.Source == "Patient.identifier[0]" }) {
		t.Errorf("missing loss for omitted patient identifier: %+v", report.Dropped)
	}
	partial.Name = []r5.HumanName{{Family: strPtr("Synthetic")}}
	order := &r5.ServiceRequest{Encounter: &r5.Reference{Identifier: &r5.Identifier{Value: strPtr("VISIT1")}}}
	msg, report, err = DiagnosticReportToORUR5(dr, obs, partial, order)
	mustConvertORU(t, err)
	if _, ok := msg.Segment("PV1"); ok {
		t.Error("found PV1 despite missing patient class")
	}
	if !slices.ContainsFunc(report.Dropped, func(field DroppedField) bool { return field.Source == "ServiceRequest.encounter.identifier" }) {
		t.Errorf("missing loss for omitted encounter: %+v", report.Dropped)
	}
}

func TestDiagnosticReportToORUPatientClassWithoutVisitNumber(t *testing.T) {
	dr, obs, _, err := ORUToDiagnosticReportR5(parseReverseORU(t, reverseORUHeader+reverseORURequest+reverseORUResults))
	mustConvertORU(t, err)
	patient := &r5.Patient{
		Identifier: []r5.Identifier{{Value: new("PAT1")}},
		Name:       []r5.HumanName{{Family: new("Synthetic")}},
	}
	msg, _, err := DiagnosticReportToORUR5(dr, obs, patient, nil, WithORUPatientClass("O"))
	mustConvertORU(t, err)
	visit, ok := msg.PV1()
	if !ok || visit.PatientClass != "O" || visit.VisitNumber.ID != "" {
		t.Errorf("PV1 = %+v, present = %t; want class O and no visit number", visit, ok)
	}
}

func TestDiagnosticReportToORUTextOnlyConcept(t *testing.T) {
	for _, release := range []string{"r4", "r5"} {
		t.Run(release, func(t *testing.T) {
			var msg *hl7v2.Message
			var report *Report
			var err error
			if release == "r4" {
				code := r4.CodeableConcept{Text: strPtr("Observation name")}
				o := &r4.Observation{Code: &code}
				o.SetValueCodeableConcept(r4.CodeableConcept{Text: strPtr("Observation result")})
				msg, report, err = DiagnosticReportToORUR4(&r4.DiagnosticReport{Code: &code}, []*r4.Observation{o}, nil, nil)
			} else {
				code := r5.CodeableConcept{Text: strPtr("Observation name")}
				o := &r5.Observation{Code: &code}
				o.SetValueCodeableConcept(r5.CodeableConcept{Text: strPtr("Observation result")})
				msg, report, err = DiagnosticReportToORUR5(&r5.DiagnosticReport{Code: &code}, []*r5.Observation{o}, nil, nil)
			}
			mustConvertORU(t, err)
			if len(report.Dropped) != 0 {
				t.Errorf("unexpected losses: %+v", report.Dropped)
			}
			for key, want := range map[string]string{"OBX-2": "CWE", "OBX-3-1-2": "Observation name", "OBX-5-1-2": "Observation result"} {
				if got := getField(msg, key); got != want {
					t.Errorf("%s = %q, want %q", key, got, want)
				}
			}
		})
	}
}

func TestDiagnosticReportToORUUpperOnlyRange(t *testing.T) {
	dr, obs, _, err := ORUToDiagnosticReportR5(parseReverseORU(t, reverseORUHeader+reverseORURequest+reverseORUResults))
	mustConvertORU(t, err)
	obs[0].ReferenceRange[0].Low = nil
	msg, report, err := DiagnosticReportToORUR5(dr, obs, nil, nil)
	mustConvertORU(t, err)
	if got := getField(msg, "OBX-7"); got != "" {
		t.Errorf("OBX-7 = %q, want empty rather than changing the bound", got)
	}
	if !slices.ContainsFunc(report.Dropped, func(field DroppedField) bool { return field.Source == "Observation[0].referenceRange[0].high" }) {
		t.Errorf("missing loss for the upper bound: %+v", report.Dropped)
	}
}

func parseReverseORU(t *testing.T, wire string) *hl7v2.Message {
	t.Helper()
	msg, err := hl7v2.Parse([]byte(wire))
	mustConvertORU(t, err)
	return msg
}

func mustConvertORU(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
