package convert

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/codeninja55/go-radx/fhir/r4"
	"github.com/codeninja55/go-radx/fhir/r5"
	"github.com/codeninja55/go-radx/hl7v2"
)

const orderIdentifierTypeSystem = "http://terminology.hl7.org/CodeSystem/v2-0203"

// WithORUHeader supplies message metadata for DiagnosticReportToORUR4 and
// DiagnosticReportToORUR5. The converter sets ORU^R01^ORU_R01 and uses HL7
// version 2.5.1 if VersionID is empty.
func WithORUHeader(header hl7v2.MSH) Option {
	return func(c *config) { c.messageHeader = header }
}

// WithORUPatientClass supplies PV1-2 when the caller knows the HL7 patient class.
// A logical encounter reference on its own does not supply this required field.
func WithORUPatientClass(class string) Option {
	return func(c *config) { c.patientClass = class }
}

// DiagnosticReportToORUR5 builds one ORU^R01 result group from the R5 report and
// its related resources. Supply the report's resolved Observations in result
// order, and use WithORUHeader to supply message metadata.
func DiagnosticReportToORUR5(dr *r5.DiagnosticReport, observations []*r5.Observation, patient *r5.Patient, request *r5.ServiceRequest, opts ...Option) (*hl7v2.Message, *Report, error) {
	if dr == nil {
		return nil, nil, fmt.Errorf("%w: DiagnosticReport is nil", ErrMalformedSource)
	}
	return diagnosticReportToORU(dr, observations, patient, request, observationToOBX, opts)
}

// DiagnosticReportToORUR4 builds one ORU^R01 result group from the R4 report and
// its related resources. It uses the same mapping as DiagnosticReportToORUR5.
func DiagnosticReportToORUR4(dr *r4.DiagnosticReport, observations []*r4.Observation, patient *r4.Patient, request *r4.ServiceRequest, opts ...Option) (*hl7v2.Message, *Report, error) {
	if dr == nil {
		return nil, nil, fmt.Errorf("%w: DiagnosticReport is nil", ErrMalformedSource)
	}
	return diagnosticReportToORU(dr, observations, patient, request, observationToOBXR4, opts)
}

func diagnosticReportToORU[O any](dr any, observations []*O, patient, request any, toOBX func(*O, *Report) (hl7v2.OBX, bool), opts []Option) (*hl7v2.Message, *Report, error) {
	cfg := newConfig(opts...)
	report := &Report{}
	result := newORUSource(dr, "DiagnosticReport", report)
	pat := newORUSource(patient, "Patient", report)
	order := newORUSource(request, "ServiceRequest", report)

	enc := hl7v2.DefaultEncoding()
	msg := hl7v2.NewMessage(enc)
	header := cfg.messageHeader
	header.MessageType = hl7v2.MessageType{Code: "ORU", TriggerEvent: "R01", Structure: "ORU_R01"}
	if header.VersionID == "" {
		header.VersionID = "2.5.1"
	}
	msg.SetMSH(header)
	pid := oruPatient(pat)
	if len(pid.AllPatientIDs) != 0 {
		msg.AppendSegment(pid.Segment(enc))
	}
	visit := order.object("encounter")
	if len(visit.fields) == 0 {
		visit = result.object("encounter")
	}
	if len(pid.AllPatientIDs) != 0 && cfg.patientClass != "" {
		msg.AppendSegment(visitSegment(visit, cfg.patientClass, enc))
	}
	visit.reportRemaining()

	obrCode := oruCode(result.object("code"))
	if obrCode.Code == "" && obrCode.Text == "" {
		return nil, report, fmt.Errorf("%w: DiagnosticReport.code has no value for OBR-4", ErrMissingIdentifier)
	}
	consumeORUSubject(result.object("subject"), pid)
	consumeORUSubject(order.object("subject"), pid)
	orc := oruOrder(order)
	msg.AppendSegment(orc.Segment(enc))
	obr := hl7v2.OBR{
		SetID:               "1",
		PlacerOrderNumber:   orc.PlacerOrderNumber,
		FillerOrderNumber:   orc.FillerOrderNumber,
		UniversalServiceID:  obrCode,
		ObservationDateTime: result.dateTime("effectiveDateTime"),
	}
	msg.AppendSegment(obr.Segment(enc))
	if err := setORUResultFields(msg, result, order, obrCode); err != nil {
		return nil, report, err
	}

	refs := result.items("result")
	resolveORUResults(refs, observations, toOBX, msg, report)
	result.reportRemaining()
	pat.reportRemaining()
	order.reportRemaining()
	rep, err := cfg.finalize(report)
	return msg, rep, err
}

func visitSegment(visit oruSource, class string, enc hl7v2.EncodingCharacters) hl7v2.Segment {
	visitID := oruCX(visit.object("identifier"))
	if visitID.ID != "" && visit.text("type") == encounterReferenceType {
		visit.remove("type")
	}
	visitID.ID = hl7v2.Escape(visitID.ID, enc)
	visitID.AssigningAuthority.NamespaceID = hl7v2.Escape(visitID.AssigningAuthority.NamespaceID, enc)
	return hl7v2.PV1{
		SetID: "1", PatientClass: hl7v2.Escape(class, enc), VisitNumber: visitID,
	}.Segment(enc)
}

func oruPatient(src oruSource) hl7v2.PID {
	candidate := src
	candidate.fields = maps.Clone(src.fields)
	candidate.report = &Report{}
	pid := mapORUPatient(candidate)
	if len(pid.AllPatientIDs) == 0 || pid.PatientName == (hl7v2.XPN{}) {
		return hl7v2.PID{}
	}
	return mapORUPatient(src)
}

func mapORUPatient(src oruSource) hl7v2.PID {
	pid := hl7v2.PID{SetID: "1", BirthDate: src.dateTime("birthDate")}
	for _, id := range src.items("identifier") {
		if cx := oruCX(id); cx.ID != "" {
			pid.AllPatientIDs = append(pid.AllPatientIDs, cx)
		}
	}
	pid.Sex = src.translate("gender", oruGender)
	for i, name := range src.items("name") {
		if i == 0 {
			pid.PatientName = hl7v2.XPN{
				Family: name.take("family"), Given: name.takeItem("given", 0), Middle: name.takeItem("given", 1),
				Prefix: name.takeItem("prefix", 0), Suffix: name.takeItem("suffix", 0),
			}
		}
		name.reportRemaining()
	}
	for i, addr := range src.items("address") {
		if i == 0 {
			pid.Address = hl7v2.XAD{
				Street: addr.takeItem("line", 0), OtherDesignation: addr.takeItem("line", 1),
				City: addr.take("city"), State: addr.take("state"), Zip: addr.take("postalCode"), Country: addr.take("country"),
			}
		}
		addr.reportRemaining()
	}
	return pid
}

func oruCX(id oruSource) hl7v2.CX {
	defer id.reportRemaining()
	value := id.take("value")
	if value == "" {
		return hl7v2.CX{}
	}
	return hl7v2.CX{ID: value, AssigningAuthority: hl7v2.HD{NamespaceID: id.take("system")}}
}

func oruGender(gender string) string {
	switch gender {
	case "male":
		return "M"
	case "female":
		return "F"
	case "other":
		return "O"
	case "unknown":
		return "U"
	default:
		return ""
	}
}

func oruOrder(src oruSource) hl7v2.ORC {
	orc := hl7v2.ORC{
		OrderControl: "RE",
		OrderStatus:  src.translate("status", oruOrderStatus),
		DateTime:     src.dateTime("authoredOn"),
	}
	for _, id := range src.items("identifier") {
		role := id.object("type")
		codings := role.items("coding")
		for _, coding := range codings {
			if coding.text("system") != orderIdentifierTypeSystem || id.text("value") == "" {
				continue
			}
			switch {
			case coding.text("code") == "PLAC" && orc.PlacerOrderNumber == "":
				orc.PlacerOrderNumber = id.take("value")
			case coding.text("code") == "FILL" && orc.FillerOrderNumber == "":
				orc.FillerOrderNumber = id.take("value")
			default:
				continue
			}
			coding.remove("code", "system")
		}
		for _, coding := range codings {
			coding.reportRemaining()
		}
		role.reportRemaining()
		id.reportRemaining()
	}
	return orc
}

func oruOrderStatus(status string) string {
	switch status {
	case "active":
		return "IP"
	case "on-hold":
		return "HD"
	case "completed":
		return "CM"
	case "revoked":
		return "CA"
	default:
		return ""
	}
}

func setORUResultFields(msg *hl7v2.Message, result, order oruSource, obrCode hl7v2.CWE) error {
	status := result.translate("status", func(value string) string {
		switch value {
		case "final":
			return "F"
		case "preliminary":
			return "P"
		case "corrected":
			return "C"
		case "cancelled":
			return "X"
		default:
			return ""
		}
	})
	priority := order.translate("priority", func(value string) string {
		switch value {
		case "stat":
			return "S"
		case "asap":
			return "A"
		case "routine":
			return "R"
		default:
			return ""
		}
	})
	code := order.object("code")
	if _, r5 := code.fields["concept"]; r5 {
		concept := code.object("concept")
		consumeORUCode(concept, obrCode)
		code.reportRemaining()
	} else {
		consumeORUCode(code, obrCode)
	}
	requester := order.object("requester")
	identifier := requester.object("identifier")
	providerID := identifier.take("value")
	identifier.reportRemaining()
	if providerID != "" && requester.text("type") == requesterReferenceType {
		requester.remove("type")
	}
	requester.reportRemaining()
	fields := []struct{ key, value string }{
		{"OBR-6", order.dateTime("occurrenceDateTime").String()},
		{"OBR-22", result.dateTime("issued").String()},
		{"OBR-25", status},
		{"OBR-27-1-6", priority},
		{"ORC-12", providerID},
	}
	for _, field := range fields {
		if field.value != "" {
			if err := msg.Set(field.key, field.value); err != nil {
				return err
			}
		}
	}
	return nil
}

func consumeORUCode(src oruSource, cwe hl7v2.CWE) {
	codings := src.items("coding")
	if len(codings) != 0 {
		coding := codings[0]
		if coding.text("code") == cwe.Code && coding.text("system") == cwe.CodingSystem && coding.text("display") == cwe.Text {
			coding.remove("code", "system", "display")
		}
	}
	if src.text("text") == cwe.Text {
		src.remove("text")
	}
	for _, coding := range codings {
		coding.reportRemaining()
	}
	src.reportRemaining()
}

func oruCode(src oruSource) hl7v2.CWE {
	codings := src.items("coding")
	var cwe hl7v2.CWE
	if len(codings) != 0 {
		coding := codings[0]
		cwe = hl7v2.CWE{Code: coding.take("code"), Text: coding.take("display"), CodingSystem: coding.text("system")}
		if cwe.Code != "" || cwe.Text != "" || src.text("text") != "" {
			coding.remove("system")
		}
	}
	if cwe.Text == "" {
		cwe.Text = src.take("text")
	} else if src.text("text") == cwe.Text {
		src.remove("text")
	}
	for _, coding := range codings {
		coding.reportRemaining()
	}
	src.reportRemaining()
	return cwe
}

func consumeORUSubject(subject oruSource, pid hl7v2.PID) (conflict bool) {
	id := subject.object("identifier")
	system, value := id.text("system"), id.text("value")
	for _, cx := range pid.AllPatientIDs {
		if system != cx.AssigningAuthority.NamespaceID || value == "" {
			continue
		}
		if value != cx.ID {
			conflict = system != ""
			continue
		}
		conflict = false
		id.remove("value", "system")
		if subject.text("type") == patientReferenceType {
			subject.remove("type")
		}
		break
	}
	id.reportRemaining()
	subject.reportRemaining()
	return conflict
}

func resolveORUResults[O any](refs []oruSource, observations []*O, toOBX func(*O, *Report) (hl7v2.OBX, bool), msg *hl7v2.Message, report *Report) {
	setID := 0
	mapped := make(map[string]bool, len(observations))
	for i, observation := range observations {
		path := fmt.Sprintf("Observation[%d]", i)
		if observation == nil {
			report.dropped(path, "nil Observation was not emitted")
			continue
		}
		src := newORUSource(observation, path, report)
		obx, ok := toOBX(observation, &Report{})
		if !ok {
			src.reportRemaining()
			if len(src.fields) == 0 {
				report.dropped(path, "Observation has no value for OBX-3")
			}
			continue
		}
		if id := src.text("id"); id != "" {
			mapped["Observation/"+id] = true
			mapped["urn:uuid:"+id] = true
		}
		setID++
		obx.SetID = strconv.Itoa(setID)
		msg.AppendSegment(oruObservationSegment(src, obx, msg.Enc))
		src.reportRemaining()
	}
	for _, ref := range refs {
		if mapped[ref.text("reference")] {
			ref.remove("reference")
			if ref.text("type") == "Observation" {
				ref.remove("type")
			}
		}
		ref.reportRemaining()
	}
}

func oruObservationSegment(src oruSource, obx hl7v2.OBX, enc hl7v2.EncodingCharacters) hl7v2.Segment {
	obx.ObservationID = escapedORUCWE(oruCode(src.object("code")), enc)
	value := ""
	switch obx.ValueType {
	case "CWE":
		cwe := oruCode(src.object("valueCodeableConcept"))
		value = renderInlineCWE(escapedORUCWE(cwe, enc))
	case "NM":
		q := src.object("valueQuantity")
		if q.text("comparator") == "" {
			q.remove("value", "unit", "code", "system")
			value = obx.Value[0]
			obx.Units = escapedORUCWE(obx.Units, enc)
		} else {
			obx.Units = hl7v2.CWE{}
		}
		q.reportRemaining()
	case "ST":
		value = hl7v2.Escape(src.take("valueString"), enc)
	case "TS":
		value = src.dateTime("valueDateTime").String()
	case "TM":
		value = obx.Value[0]
		if _, err := hl7v2.ParseDTM("19700101" + value); err == nil {
			src.remove("valueTime")
		} else {
			value = ""
		}
	}
	obx.Value = nil
	if value != "" {
		obx.Value = []string{value}
	} else {
		obx.ValueType = ""
	}
	obx.ResultStatus = src.translate("status", oruObservationStatus)
	obx.AbnormalFlags = oruFlags(src, enc)
	obx.ReferenceRange = oruRange(src, obx.ReferenceRange, enc)
	return obx.Segment(enc)
}

func escapedORUCWE(cwe hl7v2.CWE, enc hl7v2.EncodingCharacters) hl7v2.CWE {
	cwe.Code = hl7v2.Escape(cwe.Code, enc)
	cwe.Text = hl7v2.Escape(cwe.Text, enc)
	cwe.CodingSystem = hl7v2.Escape(cwe.CodingSystem, enc)
	return cwe
}

func oruObservationStatus(status string) string {
	switch status {
	case "preliminary":
		return "P"
	case "final":
		return "F"
	case "corrected":
		return "C"
	case "cancelled":
		return "X"
	case "entered-in-error":
		return "W"
	default:
		return ""
	}
}

func oruFlags(src oruSource, enc hl7v2.EncodingCharacters) []string {
	var flags []string
	for _, interpretation := range src.items("interpretation") {
		for _, coding := range interpretation.items("coding") {
			if coding.text("system") == observationInterpretationSystem && coding.text("code") != "" {
				flags = append(flags, hl7v2.Escape(coding.take("code"), enc))
				coding.remove("system")
			}
			coding.reportRemaining()
		}
		interpretation.reportRemaining()
	}
	return flags
}

func oruRange(src oruSource, value string, enc hl7v2.EncodingCharacters) string {
	for i, rr := range src.items("referenceRange") {
		if i == 0 && value != "" {
			if rr.text("text") != "" {
				rr.remove("text")
			} else if len(rr.fields["low"]) == 0 || len(rr.fields["high"]) == 0 {
				value = ""
			} else {
				for _, bound := range []string{"low", "high"} {
					quantity := rr.object(bound)
					quantity.remove("value")
					quantity.reportRemaining()
				}
			}
		}
		rr.reportRemaining()
	}
	return hl7v2.Escape(value, enc)
}

type oruSource struct {
	fields map[string]json.RawMessage
	path   string
	report *Report
}

func newORUSource(value any, path string, report *Report) oruSource {
	src := oruSource{path: path, report: report}
	wire, err := json.Marshal(value)
	if err != nil {
		report.dropped(path, "resource could not be read as FHIR JSON")
		return src
	}
	src.fields = src.readObject(wire)
	src.remove("resourceType")
	return src
}

func (s oruSource) readObject(v json.RawMessage) map[string]json.RawMessage {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(v, &fields); err != nil {
		s.report.dropped(s.path, "element is not a FHIR object")
	}
	return fields
}

func (s oruSource) object(key string) oruSource {
	child := oruSource{path: s.path + "." + key, report: s.report}
	if field, ok := s.fields[key]; ok {
		child.fields = child.readObject(field)
		s.remove(key)
	}
	return child
}

func (s oruSource) items(key string) []oruSource {
	values := s.array(key)
	result := make([]oruSource, len(values))
	for i, v := range values {
		item := oruSource{path: fmt.Sprintf("%s.%s[%d]", s.path, key, i), report: s.report}
		item.fields = item.readObject(v)
		result[i] = item
	}
	s.remove(key)
	return result
}

func (s oruSource) array(key string) []json.RawMessage {
	var items []json.RawMessage
	if field, ok := s.fields[key]; ok {
		if err := json.Unmarshal(field, &items); err != nil {
			s.report.dropped(s.path+"."+key, "element is not a FHIR array")
		}
	}
	return items
}

func (s oruSource) takeItem(key string, i int) string {
	items := s.array(key)
	if i >= len(items) || items[i] == nil {
		return ""
	}
	var value string
	if err := json.Unmarshal(items[i], &value); err != nil {
		return ""
	}
	items[i] = nil
	if updated, err := json.Marshal(items); err == nil {
		s.fields[key] = updated
	}
	return value
}

func (s oruSource) text(key string) string {
	var value string
	if field, ok := s.fields[key]; ok {
		if err := json.Unmarshal(field, &value); err != nil {
			return ""
		}
	}
	return value
}

func (s oruSource) take(key string) string {
	value := s.text(key)
	if value != "" {
		s.remove(key)
	}
	return value
}

func (s oruSource) translate(key string, translate func(string) string) string {
	result := translate(s.text(key))
	if result != "" {
		s.remove(key)
	}
	return result
}

func (s oruSource) dateTime(key string) hl7v2.DTM {
	value := s.text(key)
	if value == "" {
		return hl7v2.DTM{}
	}
	packed, ok := fhirDateTimeToDICOM(value)
	if !ok {
		return hl7v2.DTM{}
	}
	dtm, err := hl7v2.ParseDTM(packed)
	if err != nil {
		return hl7v2.DTM{}
	}
	s.remove(key)
	return dtm
}

func (s oruSource) remove(keys ...string) {
	for _, key := range keys {
		delete(s.fields, key)
	}
}

func (s oruSource) reportRemaining() {
	s.reportUnmapped("no HL7 mapping for this value")
}

func (s oruSource) reportUnmapped(reason string) {
	keys := make([]string, 0, len(s.fields))
	for key := range s.fields {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		path := s.path + "." + key
		var values []json.RawMessage
		if err := json.Unmarshal(s.fields[key], &values); err == nil && values != nil {
			for i, value := range values {
				if string(value) != "null" {
					s.report.dropped(fmt.Sprintf("%s[%d]", path, i), reason)
				}
			}
			continue
		}
		s.report.dropped(path, reason)
	}
}
