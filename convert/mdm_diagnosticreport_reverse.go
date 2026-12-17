package convert

import (
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/codeninja55/go-radx/fhir/r4"
	"github.com/codeninja55/go-radx/fhir/r5"
	"github.com/codeninja55/go-radx/hl7v2"
)

// WithMDMHeader supplies MSH metadata, including the required message time,
// control ID and processing ID. The default version is 2.5.1.
func WithMDMHeader(header hl7v2.MSH) Option { return WithORUHeader(header) }

// WithMDMPatientClass supplies the required PV1-2 patient class.
func WithMDMPatientClass(class string) Option { return WithORUPatientClass(class) }

// WithMDMTranscriptionTime supplies TXA-7. The report issue time does not
// establish when the document was transcribed.
func WithMDMTranscriptionTime(when hl7v2.DTM) Option {
	return func(c *config) { c.transcriptionTime = when }
}

// DiagnosticReportToMDMR5 builds an MDM^T02 from inline report attachments.
// Supply a named, identified patient, WithMDMHeader, WithMDMPatientClass and WithMDMTranscriptionTime.
func DiagnosticReportToMDMR5(dr *r5.DiagnosticReport, patient *r5.Patient, opts ...Option) (*hl7v2.Message, *Report, error) {
	return diagnosticReportToMDM(dr, patient, newConfig(opts...))
}

// DiagnosticReportToMDMR4 is the R4 counterpart of DiagnosticReportToMDMR5.
func DiagnosticReportToMDMR4(dr *r4.DiagnosticReport, patient *r4.Patient, opts ...Option) (*hl7v2.Message, *Report, error) {
	return diagnosticReportToMDM(dr, patient, newConfig(opts...))
}

func diagnosticReportToMDM(dr, patient any, cfg config) (*hl7v2.Message, *Report, error) {
	report := &Report{}
	result := newORUSource(dr, "DiagnosticReport", report)
	pat := newORUSource(patient, "Patient", report)
	pid := oruPatient(pat)
	if len(pid.AllPatientIDs) == 0 {
		return nil, report, fmt.Errorf("%w: MDM requires Patient.identifier and name", ErrMissingIdentifier)
	}
	subject := result.object("subject")
	if id, relative := strings.CutPrefix(subject.text("reference"), patientReferenceType+"/"); relative {
		resourceID, _, _ := strings.Cut(id, "/_history/")
		if patientID := pat.text("id"); patientID != "" && resourceID != patientID {
			return nil, report, fmt.Errorf("%w: DiagnosticReport.subject.reference conflicts with Patient.id", ErrMalformedSource)
		}
	}
	if consumeORUSubject(subject, pid) {
		return nil, report, fmt.Errorf("%w: DiagnosticReport.subject.identifier conflicts with Patient.identifier", ErrMalformedSource)
	}
	if cfg.patientClass == "" {
		return nil, report, fmt.Errorf("%w: MDM requires PV1-2 patient class", ErrMalformedSource)
	}
	header := cfg.messageHeader
	if header.ControlID == "" || header.ProcessingID == "" || header.DateTime.String() == "" {
		return nil, report, fmt.Errorf("%w: MDM requires MSH-7, MSH-10 and MSH-11", ErrMalformedSource)
	}
	header.MessageType = hl7v2.MessageType{Code: "MDM", TriggerEvent: "T02", Structure: "MDM_T02"}
	if header.VersionID == "" {
		header.VersionID = "2.5.1"
	}

	enc := hl7v2.DefaultEncoding()
	code := oruCode(result.object("code"))
	if code.Code == "" {
		return nil, report, fmt.Errorf("%w: DiagnosticReport.code requires a document type for TXA-2", ErrMissingIdentifier)
	}
	txa := mdmDocument(result, code.Code)
	if txa.DocumentNumber == "" {
		return nil, report, fmt.Errorf("%w: DiagnosticReport.identifier required for TXA-12", ErrMissingIdentifier)
	}
	status := oruObservationStatus(result.text("status"))
	if txa.CompletionStatus == "" {
		return nil, report, fmt.Errorf("%w: unsupported DiagnosticReport.status for MDM T02", ErrUnsupportedSource)
	}
	if cfg.transcriptionTime.String() == "" {
		return nil, report, fmt.Errorf("%w: MDM requires TXA-7 transcription time", ErrMalformedSource)
	}
	txa.TranscriptionTime = cfg.transcriptionTime
	result.remove("status")
	contents := mdmContents(result, escapedORUCWE(code, enc), status, enc)
	if len(contents) == 0 {
		rep, loss := cfg.finalize(report)
		err := fmt.Errorf("%w: no usable inline DiagnosticReport.presentedForm", ErrMalformedSource)
		return nil, rep, errors.Join(err, loss)
	}
	txa.Presentation = "TEXT"
	if contents[0].ValueType == "ED" {
		txa.Presentation = "AP"
	}
	recorded := result.dateTime("issued")
	if recorded.String() == "" {
		recorded = header.DateTime
		report.defaulted("EVN-2", "MSH-7", "report issue time unavailable")
	}
	msg := hl7v2.NewMessage(enc)
	msg.SetMSH(header)
	if err := msg.Set("MSH.18", "UNICODE UTF-8"); err != nil {
		return nil, report, err
	}
	msg.AppendSegment(hl7v2.EVN{EventTypeCode: "T02", RecordedDateTime: recorded}.Segment(enc))
	msg.AppendSegment(pid.Segment(enc))
	visit := result.object("encounter")
	msg.AppendSegment(visitSegment(visit, cfg.patientClass, enc))
	msg.AppendSegment(txa.Segment(enc))
	for _, obx := range contents {
		msg.AppendSegment(obx.Segment(enc))
	}
	visit.reportRemaining()
	pat.reportRemaining()
	result.reportRemaining()
	rep, err := cfg.finalize(report)
	return msg, rep, err
}

func mdmDocument(result oruSource, code string) hl7v2.TXA {
	txa := hl7v2.TXA{SetID: "1", DocumentType: code, ActivityDateTime: result.dateTime("effectiveDateTime")}
	for _, id := range result.items("identifier") {
		if txa.DocumentNumber == "" && id.text("value") != "" {
			txa.DocumentNumber = id.take("value")
			txa.NamespaceID = id.take("system")
		}
		id.reportRemaining()
	}
	// A final result alone does not establish authentication or legal signature.
	switch result.text("status") {
	case "final":
		txa.CompletionStatus = "DO"
	case "preliminary":
		txa.CompletionStatus = "IP"
	}
	return txa
}

func mdmContents(result oruSource, code hl7v2.CWE, status string, enc hl7v2.EncodingCharacters) []hl7v2.OBX {
	var contents []hl7v2.OBX
	for _, form := range result.items("presentedForm") {
		kind, value := mdmValue(form, enc)
		if kind != "" {
			contents = append(contents, hl7v2.OBX{SetID: strconv.Itoa(len(contents) + 1), ObservationID: code, ValueType: kind, Value: []string{value}, ResultStatus: status})
			form.remove("contentType", "data")
		}
		form.reportRemaining()
	}
	return contents
}

func mdmValue(form oruSource, enc hl7v2.EncodingCharacters) (string, string) {
	media, params, err := mime.ParseMediaType(form.text("contentType"))
	if err != nil {
		return "", ""
	}
	raw, err := base64.StdEncoding.DecodeString(form.text("data"))
	if err != nil || len(raw) == 0 {
		return "", ""
	}
	if media == "text/plain" && (params["charset"] == "" || strings.EqualFold(params["charset"], "utf-8")) {
		if !utf8.Valid(raw) || strings.ContainsAny(string(raw), "\x00\x0b\x1c") {
			return "", ""
		}
		return "TX", hl7v2.Escape(string(raw), enc)
	}
	var prefix string
	switch media {
	case "application/pdf":
		prefix = "^AP^PDF^Base64^"
	case "application/octet-stream":
		prefix = "^AP^Octet-stream^Base64^"
	default:
		return "", ""
	}
	// HL7 v2.5.1 limits the entire ED value, including component separators.
	const maxEDLength = 65536
	if len(prefix)+base64.StdEncoding.EncodedLen(len(raw)) > maxEDLength {
		form.report.dropped(form.path+".data", "encoded attachment exceeds the HL7 ED length limit")
		form.remove("data")
		return "", ""
	}
	return "ED", prefix + base64.StdEncoding.EncodeToString(raw)
}
