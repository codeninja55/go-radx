package convert

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/codeninja55/go-radx/dicom"
	"github.com/codeninja55/go-radx/hl7v2"
)

// WorklistStep supplies the scheduling data for one order. Start is the
// confirmed local start time, including its UTC offset. An empty AccessionNumber
// uses the ServiceRequest ACSN identifier when available.
type WorklistStep struct {
	AccessionNumber          string
	StudyInstanceUID         dicom.UID
	RequestedProcedureID     string
	ScheduledProcedureStepID string
	StationAETitle           string
	Modality                 string
	Start                    time.Time
}

// WorklistResult holds an item or error. Group is the one-based ORC/OBR index.
type WorklistResult struct {
	Group  int
	Item   *dicom.DataSet
	Report *Report
	Err    error
}

// ORMToWorklistItems maps each ORM^O01 or OMG^O19 order to a Modality Worklist
// item. Supply one step per group in message order, including failed groups.
// The returned error joins group failures. A structural error returns no items.
func ORMToWorklistItems(msg *hl7v2.Message, steps []WorklistStep, opts ...Option) ([]WorklistResult, error) {
	views, err := groupViews(msg, false)
	if err != nil {
		return nil, err
	}
	if len(steps) != len(views) {
		return nil, malformed("worklist step count for order groups")
	}
	cfg := newConfig(opts...)
	results := make([]WorklistResult, len(views))
	var failures []error
	for i, step := range steps {
		result := &results[i]
		result.Group, result.Report = i+1, &Report{}
		result.Item, err = ormWorklistItem(&views[i], step, cfg, result.Report)
		if err != nil {
			result.Err = fmt.Errorf("order group %d: %w", result.Group, err)
			failures = append(failures, result.Err)
		}
	}
	return results, errors.Join(failures...)
}

func ormWorklistItem(msg *hl7v2.Message, step WorklistStep, cfg config, report *Report) (*dicom.DataSet, error) {
	common, request, err := parseGroup(msg)
	if err != nil {
		return nil, err
	}
	if orderStatus(common) != "active" || (common.OrderStatus != "" && common.OrderStatus != "SC") {
		return nil, fmt.Errorf("%w: worklist requires an active order", ErrUnsupportedSource)
	}
	pid, _ := msg.PID()
	name := pid.PatientName
	order := worklistOrder{
		patientID: pid.PatientID.ID,
		issuer:    assigningAuthoritySystem(pid.PatientID.AssigningAuthority),
		name: dicom.PersonName{Alphabetic: dicom.NameComponents{
			FamilyName: name.Family, GivenName: name.Given, MiddleName: name.Middle, Prefix: name.Prefix, Suffix: name.Suffix,
		}},
		ids:       orderIDs(msg),
		procedure: request.UniversalServiceID,
	}
	pn := &order.name.Alphabetic
	for _, field := range []*string{&order.patientID, &order.issuer, &pn.FamilyName, &pn.GivenName, &pn.MiddleName,
		&pn.Prefix, &pn.Suffix, &order.procedure.Code, &order.procedure.Text, &order.procedure.CodingSystem} {
		decoded, ok := msg.UnescapeText(*field)
		if !ok {
			return nil, malformed("worklist text encoding")
		}
		*field = decoded
	}
	for i := range order.ids {
		value, ok := msg.UnescapeText(order.ids[i].value)
		if !ok {
			return nil, malformed("order identifier encoding")
		}
		order.ids[i].value = value
	}
	if len(pid.AllPatientIDs) > 1 {
		report.dropped("PID-3", "only the first patient identifier maps to PatientID")
	}
	if order.procedure.AltCode != "" || order.procedure.AltText != "" || order.procedure.AltCodingSystem != "" {
		report.dropped("OBR-4", "only the primary procedure coding maps to the worklist")
	}
	return order.item(step, cfg, report)
}

type worklistOrder struct {
	patientID string
	issuer    string
	name      dicom.PersonName
	ids       []orderID
	procedure hl7v2.CWE
}

func (order worklistOrder) item(step WorklistStep, cfg config, report *Report) (*dicom.DataSet, error) {
	ds := dicom.NewDataSet()
	ds.SetString(dicom.TagSpecificCharacterSet, "ISO_IR 192")
	if order.patientID == "" || len(order.ids) == 0 {
		return nil, fmt.Errorf("%w: worklist requires patient and order identifiers", ErrMissingIdentifier)
	}
	ds.SetString(dicom.TagPatientID, order.patientID)
	name := order.name.String()
	if parsed, err := dicom.ParsePersonName(name); err != nil || parsed != order.name {
		return nil, malformed("PatientName")
	}
	ds.SetString(dicom.TagPatientName, name)
	if order.issuer != "" {
		ds.SetString(dicom.TagIssuerOfPatientID, order.issuer)
	}
	for _, id := range order.ids {
		var tag dicom.Tag
		switch id.role {
		case "PLAC":
			tag = dicom.TagPlacerOrderNumberImagingServiceRequest
		case "FILL":
			tag = dicom.TagFillerOrderNumberImagingServiceRequest
		case "ACSN":
			if step.AccessionNumber != "" && step.AccessionNumber != id.value {
				return nil, malformed("conflicting accession numbers")
			}
			tag = dicom.TagAccessionNumber
		default:
			return nil, malformed("order identifier role")
		}
		if _, exists := ds.Get(tag); exists {
			return nil, malformed("duplicate order identifier role")
		}
		ds.SetString(tag, id.value)
		if id.system != "" {
			report.dropped("Order identifier system", "the order number carries no assigning authority")
		}
	}
	description := firstNonEmpty(order.procedure.Text, order.procedure.Code)
	ds.SetString(dicom.TagRequestedProcedureDescription, description)
	writeWorklistCode(ds, order.procedure, report)
	if err := writeWorklistStep(ds, step, description); err != nil {
		return nil, err
	}
	if _, err := cfg.finalize(report); err != nil {
		return nil, err
	}
	return ds, nil
}

func writeWorklistCode(ds *dicom.DataSet, procedure hl7v2.CWE, report *Report) {
	scheme := schemeDesignatorFor(procedure.CodingSystem)
	switch procedure.CodingSystem {
	case "LN", "SCT", "DCM":
		scheme = procedure.CodingSystem
	}
	if scheme == "" || procedure.Code == "" || procedure.Text == "" {
		if procedure.CodingSystem != "" || procedure.Code != "" && procedure.Text != "" {
			report.dropped("RequestedProcedureCodeSequence", "no complete DICOM code triplet")
		}
		return
	}
	code := dicom.NewDataSet()
	code.SetString(dicom.TagCodeValue, procedure.Code)
	code.SetString(dicom.TagCodingSchemeDesignator, scheme)
	code.SetString(dicom.TagCodeMeaning, procedure.Text)
	if validateWorklistText(code) != nil {
		report.dropped("RequestedProcedureCodeSequence", "invalid DICOM code triplet")
		return
	}
	ds.Set(dicom.Element{Tag: dicom.TagRequestedProcedureCodeSequence, VR: dicom.VRSQ, Value: dicom.NewSequenceValue(dicom.NewSequence(code))})
}

func writeWorklistStep(ds *dicom.DataSet, step WorklistStep, description string) error {
	if step.RequestedProcedureID == "" || step.ScheduledProcedureStepID == "" || step.StudyInstanceUID == "" {
		return fmt.Errorf("%w: missing procedure, step or study identifier", ErrMissingIdentifier)
	}
	if !step.StudyInstanceUID.IsValid() {
		return malformed("StudyInstanceUID")
	}
	if step.Start.IsZero() || step.Start.Year() < 1 || step.Start.Year() > 9999 {
		return malformed("scheduled start")
	}
	_, offset := step.Start.Zone()
	if offset%60 != 0 || offset < -12*3600 || offset > 14*3600 || step.Start.Nanosecond()%1000 != 0 {
		return malformed("scheduled start offset or precision")
	}
	ds.SetString(dicom.TagStudyInstanceUID, string(step.StudyInstanceUID))
	if _, exists := ds.Get(dicom.TagAccessionNumber); !exists {
		ds.SetString(dicom.TagAccessionNumber, step.AccessionNumber)
	}
	ds.SetString(dicom.TagRequestedProcedureID, step.RequestedProcedureID)
	ds.SetString(dicom.TagTimezoneOffsetFromUTC, step.Start.Format("-0700"))
	sps := dicom.NewDataSet()
	sps.SetString(dicom.TagScheduledProcedureStepID, step.ScheduledProcedureStepID)
	sps.SetString(dicom.TagScheduledProcedureStepDescription, description)
	sps.SetString(dicom.TagScheduledStationAETitle, step.StationAETitle)
	sps.SetString(dicom.TagModality, step.Modality)
	sps.SetString(dicom.TagScheduledProcedureStepStartDate, step.Start.Format("20060102"))
	sps.SetString(dicom.TagScheduledProcedureStepStartTime, step.Start.Format("150405.999999"))
	if err := validateWorklistText(ds); err != nil {
		return err
	}
	if err := validateWorklistText(sps); err != nil {
		return err
	}
	ds.Set(dicom.Element{Tag: dicom.TagScheduledProcedureStepSequence, VR: dicom.VRSQ, Value: dicom.NewSequenceValue(dicom.NewSequence(sps))})
	return nil
}

// An embedded value delimiter or a padded identifier would change the
// identity seen by the scanner after encoding and decoding.
func validateWorklistText(ds *dicom.DataSet) error {
	for e := range ds.All() {
		if e.VR == dicom.VRSQ {
			continue
		}
		value, _ := ds.GetString(e.Tag)
		if e.Tag == dicom.TagAccessionNumber && value == "" {
			continue
		}
		limit := 64
		switch e.VR {
		case dicom.VRSH, dicom.VRAE, dicom.VRCS:
			limit = 16
		}
		if value == "" || strings.TrimSpace(value) != value || !utf8.ValidString(value) ||
			utf8.RuneCountInString(value) > limit || strings.Contains(value, "\\") || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return malformed(e.Tag.String())
		}
		for _, char := range value {
			if e.VR == dicom.VRAE && char > 126 {
				return malformed("ScheduledStationAETitle")
			}
			if e.VR == dicom.VRCS && !strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_ ", char) {
				return malformed(e.Tag.String())
			}
		}
	}
	return nil
}
