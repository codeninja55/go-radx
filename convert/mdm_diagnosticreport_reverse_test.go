package convert

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/codeninja55/go-radx/fhir/r4"
	"github.com/codeninja55/go-radx/fhir/r5"
)

const mdmReportJSON = `{"resourceType":"DiagnosticReport","status":"final",
 "identifier":[{"system":"LAB","value":"DOC|1"}],"code":{"coding":[{"code":"RAD"}]},
 "issued":"2026-05-31T12:40:00-05:00","encounter":{"identifier":{"value":"V1"}},
 "presentedForm":[{"contentType":"text/plain","data":"SGVsbG8="},{"contentType":"application/pdf","data":"JVBERi0A/w=="}]}`
const mdmPatientJSON = `{"resourceType":"Patient","identifier":[{"value":"P1"}],"name":[{"family":"Synthetic"}]}`

func mdmFixture[T any](t *testing.T, raw string) *T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatal(err)
	}
	return &v
}

func TestDiagnosticReportToMDM(t *testing.T) {
	header, _ := parseReverseORU(t, reverseORUHeader).MSH()
	opts := []Option{WithMDMHeader(header), WithMDMTranscriptionTime(header.DateTime), WithMDMPatientClass("O"), WithStrictLoss()}
	msg, report, err := DiagnosticReportToMDMR5(mdmFixture[r5.DiagnosticReport](t, mdmReportJSON), mdmFixture[r5.Patient](t, mdmPatientJSON), opts...)
	if err != nil {
		t.Fatalf("%v: %+v", err, report)
	}
	twin, report, err := DiagnosticReportToMDMR4(mdmFixture[r4.DiagnosticReport](t, mdmReportJSON), mdmFixture[r4.Patient](t, mdmPatientJSON), opts...)
	if err != nil || twin.String() != msg.String() {
		t.Fatalf("R4 mismatch: %v %+v", err, report)
	}
	parsed := parseReverseORU(t, msg.String())
	var ids []string
	for _, seg := range parsed.Segments {
		ids = append(ids, seg.ID())
	}
	if !slices.Equal(ids, []string{"MSH", "EVN", "PID", "PV1", "TXA", "OBX", "OBX"}) {
		t.Fatal(ids)
	}
	for key, want := range map[string]string{
		"MSH.9.1.1": "MDM", "MSH.9.1.2": "T02", "MSH.9.1.3": "MDM_T02", "EVN.2": "20260531124000-0500",
		"PID.3": "P1", "PV1.2": "O", "PV1.19": "V1", "TXA.2": "RAD", "TXA.3": "TEXT", "TXA.7": header.DateTime.String(), "TXA.12.1.1": "DOC|1", "TXA.12.1.2": "LAB", "TXA.17": "DO",
		"OBX.2": "TX", "OBX.5": "Hello", "OBX.11": "F", "OBX2.1": "2", "OBX2.2": "ED", "OBX2.5.1.2": "AP", "OBX2.5.1.3": "PDF", "OBX2.5.1.4": "Base64", "OBX2.5.1.5": "JVBERi0A/w==",
	} {
		if got, err := parsed.Get(key); err != nil || got != want {
			t.Errorf("%s = %q, %v; want %q", key, got, err, want)
		}
	}
}

func TestMDMAttachmentLoss(t *testing.T) {
	dr := mdmFixture[r5.DiagnosticReport](t, mdmReportJSON)
	patient := mdmFixture[r5.Patient](t, mdmPatientJSON)
	text := "résumé|^~\\&\r\nOBX|synthetic"
	data := base64.StdEncoding.EncodeToString([]byte(text))
	dr.PresentedForm[0].Data = &data
	bad, url := "sensitive!", "https://example.org/private"
	dr.PresentedForm[1].Data = &bad
	dr.PresentedForm = append(dr.PresentedForm, r5.Attachment{URL: &url})
	header, _ := parseReverseORU(t, reverseORUHeader).MSH()
	opts := []Option{WithMDMHeader(header), WithMDMTranscriptionTime(header.DateTime), WithMDMPatientClass("O")}
	msg, rep, err := DiagnosticReportToMDMR5(dr, patient, opts...)
	if err != nil || len(rep.Dropped) < 2 {
		t.Fatalf("%v %+v", err, rep)
	}
	parsed := parseReverseORU(t, msg.String())
	if got, err := parsed.Get("MSH.18"); err != nil || got != "UNICODE UTF-8" {
		t.Fatalf("MSH-18 = %q, %v", got, err)
	}
	if got, err := parsed.Get("OBX.5"); err != nil || got != text || len(parsed.AllSegments("OBX")) != 1 {
		t.Fatalf("text = %q, %v", got, err)
	}
	for _, d := range rep.Dropped {
		if strings.Contains(d.Source+d.Reason, bad) || strings.Contains(d.Source+d.Reason, url) {
			t.Fatal("attachment data disclosed")
		}
	}
	_, _, err = DiagnosticReportToMDMR5(dr, patient, append(opts, WithStrictLoss())...)
	var loss *LossError
	if !errors.As(err, &loss) {
		t.Fatal(err)
	}
	dr.PresentedForm = dr.PresentedForm[1:]
	if msg, _, err = DiagnosticReportToMDMR5(dr, patient, opts...); msg != nil || !errors.Is(err, ErrMalformedSource) {
		t.Fatal(err)
	}
}

func TestMDMRequiredInputs(t *testing.T) {
	header, _ := parseReverseORU(t, reverseORUHeader).MSH()
	dr := mdmFixture[r5.DiagnosticReport](t, mdmReportJSON)
	patient := mdmFixture[r5.Patient](t, mdmPatientJSON)
	opts := []Option{WithMDMHeader(header), WithMDMTranscriptionTime(header.DateTime), WithMDMPatientClass("O")}
	for _, tc := range []struct {
		name    string
		patient *r5.Patient
		opts    []Option
		want    error
	}{
		{"missing patient", nil, opts, ErrMissingIdentifier},
		{"missing identifiers", &r5.Patient{Name: patient.Name}, opts, ErrMissingIdentifier},
		{"missing visit class", patient, opts[:2], ErrMalformedSource},
		{"missing transcription time", patient, []Option{opts[0], opts[2]}, ErrMalformedSource},
		{"missing header", patient, opts[1:], ErrMalformedSource},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if msg, _, err := DiagnosticReportToMDMR5(dr, tc.patient, tc.opts...); msg != nil || !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
	dr.Identifier = nil
	if msg, _, err := DiagnosticReportToMDMR5(dr, patient, opts...); msg != nil || !errors.Is(err, ErrMissingIdentifier) {
		t.Fatalf("missing document number: %v", err)
	}
}

func TestMDMPreliminaryDocument(t *testing.T) {
	dr := mdmFixture[r5.DiagnosticReport](t, mdmReportJSON)
	patient := mdmFixture[r5.Patient](t, mdmPatientJSON)
	header, _ := parseReverseORU(t, reverseORUHeader).MSH()
	header.VersionID = ""
	opts := []Option{WithMDMHeader(header), WithMDMTranscriptionTime(header.DateTime), WithMDMPatientClass("I")}
	dr.Issued = nil
	dr.PresentedForm = dr.PresentedForm[1:]
	status := r5.DiagnosticReportStatusPreliminary
	dr.Status = &status
	msg, report, err := DiagnosticReportToMDMR5(dr, patient, opts...)
	if err != nil || len(report.Defaulted) != 1 {
		t.Fatalf("%v %+v", err, report)
	}
	parsed := parseReverseORU(t, msg.String())
	for key, want := range map[string]string{
		"MSH.12": "2.5.1", "EVN.2": header.DateTime.String(), "TXA.3": "AP", "TXA.17": "IP", "OBX.11": "P",
	} {
		if got, err := parsed.Get(key); err != nil || got != want {
			t.Errorf("%s = %q, %v; want %q", key, got, err, want)
		}
	}
	status = r5.DiagnosticReportStatusCancelled
	if msg, _, err = DiagnosticReportToMDMR5(dr, patient, opts...); msg != nil || !errors.Is(err, ErrUnsupportedSource) {
		t.Fatalf("cancelled: %v", err)
	}
}

func TestMDMSubjectIdentity(t *testing.T) {
	dr := mdmFixture[r5.DiagnosticReport](t, mdmReportJSON)
	patient := mdmFixture[r5.Patient](t, mdmPatientJSON)
	header, _ := parseReverseORU(t, reverseORUHeader).MSH()
	opts := []Option{WithMDMHeader(header), WithMDMTranscriptionTime(header.DateTime), WithMDMPatientClass("O")}
	system, other := "urn:example:mrn", "P2"
	dr.Subject = &r5.Reference{Identifier: &r5.Identifier{Value: &other}}
	if _, report, err := DiagnosticReportToMDMR5(dr, patient, opts...); err != nil || len(report.Dropped) != 1 || report.Dropped[0].Source != "DiagnosticReport.subject.identifier.value" {
		t.Fatalf("unscoped identifiers: %v %+v", err, report)
	}
	patient.Identifier[0].System = &system
	dr.Subject.Identifier.System = &system
	if msg, _, err := DiagnosticReportToMDMR5(dr, patient, opts...); msg != nil || !errors.Is(err, ErrMalformedSource) || strings.Contains(err.Error(), other) {
		t.Fatalf("conflicting patient: %v", err)
	}
	patient.Identifier = append(patient.Identifier, *dr.Subject.Identifier)
	if _, _, err := DiagnosticReportToMDMR5(dr, patient, opts...); err != nil {
		t.Fatal(err)
	}
}

func TestMDMRelativePatientReference(t *testing.T) {
	header, _ := parseReverseORU(t, reverseORUHeader).MSH()
	opts := []Option{WithMDMHeader(header), WithMDMTranscriptionTime(header.DateTime), WithMDMPatientClass("O")}
	patient := strings.Replace(mdmPatientJSON, `"identifier"`, `"id":"alpha","identifier"`, 1)
	for _, tc := range []struct {
		ref      string
		conflict bool
	}{
		{"Patient/alpha", false}, {"Patient/beta", true}, {"Patient/beta/_history/2", true},
		{"https://example.org/Patient/beta", false},
	} {
		t.Run(tc.ref, func(t *testing.T) {
			report := strings.Replace(mdmReportJSON, `"status"`, `"subject":{"reference":"`+tc.ref+`"},"status"`, 1)
			msg4, _, err4 := DiagnosticReportToMDMR4(mdmFixture[r4.DiagnosticReport](t, report), mdmFixture[r4.Patient](t, patient), opts...)
			msg5, _, err5 := DiagnosticReportToMDMR5(mdmFixture[r5.DiagnosticReport](t, report), mdmFixture[r5.Patient](t, patient), opts...)
			if tc.conflict {
				if msg4 != nil || msg5 != nil || !errors.Is(err4, ErrMalformedSource) || !errors.Is(err5, ErrMalformedSource) {
					t.Fatalf("expected rejection in both releases: %v %v", err4, err5)
				}
				return
			}
			if err4 != nil || err5 != nil || msg4.String() != msg5.String() {
				t.Fatalf("unexpected R4/R5 result: %v %v", err4, err5)
			}
		})
	}
}

func TestMDMEncodedDocumentLimit(t *testing.T) {
	header, _ := parseReverseORU(t, reverseORUHeader).MSH()
	opts := []Option{WithMDMHeader(header), WithMDMTranscriptionTime(header.DateTime), WithMDMPatientClass("O")}
	patient := mdmFixture[r5.Patient](t, mdmPatientJSON)
	for _, tc := range []struct{ media, prefix string }{
		{"application/pdf", "^AP^PDF^Base64^"}, {"application/octet-stream", "^AP^Octet-stream^Base64^"},
	} {
		t.Run(tc.media, func(t *testing.T) {
			dr := mdmFixture[r5.DiagnosticReport](t, mdmReportJSON)
			dr.PresentedForm[1].ContentType = &tc.media
			maxRaw := (65536 - len(tc.prefix)) / 4 * 3
			data := base64.StdEncoding.EncodeToString(make([]byte, maxRaw))
			dr.PresentedForm[1].Data = &data
			msg, _, err := DiagnosticReportToMDMR5(dr, patient, append(opts, WithStrictLoss())...)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := msg.Get("OBX2.5.1.5"); err != nil || got != data {
				t.Fatalf("largest fitting attachment changed: %v", err)
			}
			data = base64.StdEncoding.EncodeToString(make([]byte, maxRaw+1))
			msg, rep, err := DiagnosticReportToMDMR5(dr, patient, opts...)
			if err != nil || len(msg.AllSegments("OBX")) != 1 || len(rep.Dropped) == 0 || rep.Dropped[0].Source != "DiagnosticReport.presentedForm[1].data" {
				t.Fatalf("oversized attachment: %v %+v", err, rep)
			}
			_, _, err = DiagnosticReportToMDMR5(dr, patient, append(opts, WithStrictLoss())...)
			var loss *LossError
			if !errors.As(err, &loss) {
				t.Fatalf("expected strict loss: %v", err)
			}
			dr.PresentedForm = dr.PresentedForm[1:]
			if msg, _, err = DiagnosticReportToMDMR5(dr, patient, opts...); msg != nil || !errors.Is(err, ErrMalformedSource) {
				t.Fatalf("oversized only: %v", err)
			}
			msg, _, err = DiagnosticReportToMDMR5(dr, patient, append(opts, WithStrictLoss())...)
			if msg != nil || !errors.Is(err, ErrMalformedSource) || !errors.As(err, &loss) {
				t.Fatalf("expected malformed source and strict loss: %v", err)
			}
		})
	}
}
