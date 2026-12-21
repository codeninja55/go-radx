package convert

import (
	"cmp"
	"fmt"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/codeninja55/go-radx/dicom"
	"github.com/codeninja55/go-radx/fhir/r4"
	"github.com/codeninja55/go-radx/fhir/r5"
	"github.com/codeninja55/go-radx/hl7v2"
)

// ServiceRequestToWorklistR4 maps an active R4 order to a DICOM Modality
// Worklist item. Supply the resolved patient demographics and confirmed schedule.
func ServiceRequestToWorklistR4(request *r4.ServiceRequest, demographics WorklistPatient, step WorklistStep, opts ...Option) (*dicom.DataSet, *Report, error) {
	if request == nil {
		return nil, nil, malformed("ServiceRequest")
	}
	return serviceRequestToWorklist(request, demographics, step, newConfig(opts...))
}

// ServiceRequestToWorklistR5 is the R5 counterpart of ServiceRequestToWorklistR4.
func ServiceRequestToWorklistR5(request *r5.ServiceRequest, demographics WorklistPatient, step WorklistStep, opts ...Option) (*dicom.DataSet, *Report, error) {
	if request == nil {
		return nil, nil, malformed("ServiceRequest")
	}
	return serviceRequestToWorklist(request, demographics, step, newConfig(opts...))
}

const noWorklistMapping = "no DICOM worklist mapping for this value"

func serviceRequestToWorklist(request any, demographics WorklistPatient, step WorklistStep, cfg config) (*dicom.DataSet, *Report, error) {
	report := &Report{}
	src := newORUSource(request, "ServiceRequest", report)
	if src.fields == nil {
		return nil, report, malformed("ServiceRequest")
	}
	if src.take("status") != "active" || src.take("intent") != "order" || string(src.fields["doNotPerform"]) == "true" {
		return nil, report, fmt.Errorf("%w: worklist requires an active order to perform", ErrUnsupportedSource)
	}
	src.remove("doNotPerform")
	subject := src.object("subject")
	if !worklistReference(subject.take("type"), subject.text("reference"), patientReferenceType) {
		return nil, report, fmt.Errorf("%w: worklist requires a patient subject", ErrUnsupportedSource)
	}
	patient := subject.object("identifier")
	order := worklistOrder{patientID: patient.take("value"), issuer: patient.take("system"), WorklistPatient: demographics}
	patient.reportUnmapped(noWorklistMapping)
	subject.reportUnmapped(noWorklistMapping)
	for _, id := range src.items("identifier") {
		number, err := worklistIdentifier(id)
		if err != nil {
			return nil, report, err
		}
		if number.value != "" {
			order.ids = append(order.ids, number)
		}
	}
	code := src.object("code")
	_, r5Request := request.(*r5.ServiceRequest)
	if r5Request {
		concept := code.object("concept")
		code.reportUnmapped(noWorklistMapping)
		code = concept
	}
	order.procedure = worklistProcedure(code)
	order.priority = src.translate("priority", worklistPriority)
	encounter := src.object("encounter")
	if worklistReference(encounter.text("type"), encounter.text("reference"), encounterReferenceType) {
		encounter.remove("type")
		visit := encounter.object("identifier")
		order.admission = visit.take("value")
		visit.reportUnmapped(noWorklistMapping)
	}
	encounter.reportUnmapped(noWorklistMapping)
	requester := src.object("requester")
	kind, link := requester.text("type"), requester.text("reference")
	if (kind != "" || link != "") && worklistReference(kind, link, requesterReferenceType) {
		requester.remove("type")
		display := requester.take("display")
		parsed, err := dicom.ParsePersonName(display)
		if err != nil {
			return nil, report, malformed("ServiceRequest.requester.display")
		}
		order.requesting = parsed
	}
	requester.reportUnmapped(noWorklistMapping)
	order.reason = worklistReason(src, r5Request)
	src.reportUnmapped(noWorklistMapping)
	ds, err := order.item(step, cfg, report)
	return ds, report, err
}

func worklistReference(kind, reference, expected string) bool {
	if kind != "" && kind != expected {
		return false
	}
	if reference == "" {
		return true
	}
	link, err := url.Parse(reference)
	if err != nil {
		return false
	}
	resource := strings.TrimSuffix(link.Path, "/")
	// Only a terminal /_history/{version} qualifies the resource.
	if parent := path.Dir(resource); path.Base(parent) == "_history" {
		resource = path.Dir(parent)
	}
	if !strings.Contains(resource, "/") {
		return kind == expected
	}
	target := path.Base(path.Dir(resource))
	if target == expected {
		return true
	}
	// An absolute non-REST link may rely on Reference.type, but never
	// override a contradictory resource type in a FHIR REST path.
	if kind != expected || !link.IsAbs() {
		return false
	}
	_, err4 := r4.ParseResourceType(target)
	_, err5 := r5.ParseResourceType(target)
	return err4 != nil && err5 != nil
}

func worklistIdentifier(id oruSource) (orderID, error) {
	var number orderID
	kind := id.object("type")
	for _, coding := range kind.items("coding") {
		if coding.text("system") == orderIdentifierTypeSystem {
			switch role := coding.text("code"); role {
			case "PLAC", "FILL", "ACSN":
				if number.role != "" && number.role != role {
					return orderID{}, malformed("conflicting ServiceRequest.identifier roles")
				}
				number.role = role
				coding.remove("system", "code")
			}
		}
		coding.reportUnmapped(noWorklistMapping)
	}
	if number.role != "" {
		number.value = id.take("value")
		if number.value == "" {
			return orderID{}, malformed("ServiceRequest.identifier.value")
		}
	}
	kind.reportUnmapped(noWorklistMapping)
	id.reportUnmapped(noWorklistMapping)
	return number, nil
}

func worklistProcedure(concept oruSource) hl7v2.CWE {
	var procedure hl7v2.CWE
	for i, coding := range concept.items("coding") {
		if i == 0 {
			procedure.Code = coding.take("code")
			procedure.CodingSystem = coding.take("system")
			procedure.Text = coding.take("display")
		}
		coding.reportUnmapped(noWorklistMapping)
	}
	if procedure.Text == "" || procedure.Text == concept.text("text") {
		procedure.Text = concept.take("text")
	}
	concept.reportUnmapped(noWorklistMapping)
	return procedure
}

func worklistReason(src oruSource, r5Request bool) string {
	key := "reasonCode"
	if r5Request {
		key = "reason"
	}
	var reason string
	for _, entry := range src.items(key) {
		concept := entry
		if r5Request {
			concept = entry.object("concept")
			entry.reportUnmapped(noWorklistMapping)
		}
		if reason == "" {
			reason = concept.take("text")
			for _, coding := range concept.items("coding") {
				if reason == "" {
					reason = cmp.Or(coding.text("display"), coding.text("code"))
				}
				if reason != "" && coding.text("display") == reason {
					coding.remove("display")
				}
				if reason != "" && coding.text("code") == reason {
					coding.remove("code")
				}
				coding.reportUnmapped(noWorklistMapping)
			}
		}
		concept.reportUnmapped(noWorklistMapping)
	}
	return reason
}

// WorklistPatient supplies resolved demographics. BirthDate is YYYYMMDD and Sex
// is M, F or O. Leave either empty when unknown.
type WorklistPatient struct {
	Name      dicom.PersonName
	BirthDate string
	Sex       string
}

// WorklistPatientFromR4 extracts the first name and demographics from a resolved Patient.
func WorklistPatientFromR4(patient *r4.Patient, opts ...Option) (WorklistPatient, *Report, error) {
	if patient == nil || len(patient.Name) == 0 {
		return WorklistPatient{}, nil, malformed("Patient.name")
	}
	n := patient.Name[0]
	return worklistDemographics(len(patient.Name), n.Family, n.Text, n.Given, n.Prefix, n.Suffix, patient.BirthDate, patient.Gender, newConfig(opts...))
}

// WorklistPatientFromR5 is the R5 counterpart of WorklistPatientFromR4.
func WorklistPatientFromR5(patient *r5.Patient, opts ...Option) (WorklistPatient, *Report, error) {
	if patient == nil || len(patient.Name) == 0 {
		return WorklistPatient{}, nil, malformed("Patient.name")
	}
	n := patient.Name[0]
	return worklistDemographics(len(patient.Name), n.Family, n.Text, n.Given, n.Prefix, n.Suffix, patient.BirthDate, patient.Gender, newConfig(opts...))
}

func worklistDemographics[G ~string](nameCount int, family, text *string, given, prefix, suffix []string, date *string, gender *G, cfg config) (WorklistPatient, *Report, error) {
	report := &Report{}
	if nameCount > 1 {
		report.dropped("Patient.name", "only the first patient name maps to PatientName")
	}
	var patient WorklistPatient
	n := &patient.Name.Alphabetic
	if family != nil {
		n.FamilyName = *family
	}
	if len(given) > 0 {
		n.GivenName = given[0]
		n.MiddleName = strings.Join(given[1:], " ")
	}
	n.Prefix, n.Suffix = strings.Join(prefix, " "), strings.Join(suffix, " ")
	if patient.Name.String() == "" && text != nil {
		n.FamilyName = *text
	}
	if patient.Name.String() == "" {
		return WorklistPatient{}, report, malformed("Patient.name")
	}
	if date != nil {
		layout := "2006-01-02"
		switch len(*date) {
		case 4:
			layout = "2006"
		case 7:
			layout = "2006-01"
		}
		parsed, err := time.Parse(layout, *date)
		if err != nil || parsed.Year() == 0 {
			return WorklistPatient{}, report, malformed("Patient.birthDate")
		}
		if len(*date) == 10 {
			patient.BirthDate = parsed.Format("20060102")
		} else {
			report.dropped("Patient.birthDate", "PatientBirthDate requires day precision")
		}
	}
	if gender != nil {
		switch string(*gender) {
		case "male":
			patient.Sex = "M"
		case "female":
			patient.Sex = "F"
		case "other":
			patient.Sex = "O"
		case "unknown", "":
		default:
			report.dropped("Patient.gender", noWorklistMapping)
		}
	}
	if _, err := cfg.finalize(report); err != nil {
		return WorklistPatient{}, report, err
	}
	return patient, report, nil
}
