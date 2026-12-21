package convert

import (
	"fmt"
	"path"
	"strings"

	"github.com/codeninja55/go-radx/dicom"
	"github.com/codeninja55/go-radx/fhir/r4"
	"github.com/codeninja55/go-radx/fhir/r5"
	"github.com/codeninja55/go-radx/hl7v2"
)

// ServiceRequestToWorklistR4 maps an active R4 order to a DICOM Modality
// Worklist item. Supply the resolved patient name and confirmed schedule.
func ServiceRequestToWorklistR4(request *r4.ServiceRequest, name dicom.PersonName, step WorklistStep, opts ...Option) (*dicom.DataSet, *Report, error) {
	if request == nil {
		return nil, nil, malformed("ServiceRequest")
	}
	return serviceRequestToWorklist(request, name, step, newConfig(opts...))
}

// ServiceRequestToWorklistR5 is the R5 counterpart of ServiceRequestToWorklistR4.
func ServiceRequestToWorklistR5(request *r5.ServiceRequest, name dicom.PersonName, step WorklistStep, opts ...Option) (*dicom.DataSet, *Report, error) {
	if request == nil {
		return nil, nil, malformed("ServiceRequest")
	}
	return serviceRequestToWorklist(request, name, step, newConfig(opts...))
}

const noWorklistMapping = "no DICOM worklist mapping for this value"

func serviceRequestToWorklist(request any, name dicom.PersonName, step WorklistStep, cfg config) (*dicom.DataSet, *Report, error) {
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
	if !worklistPatient(subject.take("type"), subject.text("reference")) {
		return nil, report, fmt.Errorf("%w: worklist requires a patient subject", ErrUnsupportedSource)
	}
	patient := subject.object("identifier")
	order := worklistOrder{patientID: patient.take("value"), issuer: patient.take("system"), name: name}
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
	if _, r5Request := request.(*r5.ServiceRequest); r5Request {
		concept := code.object("concept")
		code.reportUnmapped(noWorklistMapping)
		code = concept
	}
	order.procedure = worklistProcedure(code)
	src.reportUnmapped(noWorklistMapping)
	ds, err := order.item(step, cfg, report)
	return ds, report, err
}

func worklistPatient(kind, reference string) bool {
	if kind != "" && kind != patientReferenceType {
		return false
	}
	// A literal FHIR reference can identify a non-patient even when type is absent.
	resource, _, _ := strings.Cut(reference, "/_history/")
	if !strings.Contains(resource, "/") {
		return reference == "" || kind == patientReferenceType
	}
	return path.Base(path.Dir(resource)) == patientReferenceType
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
