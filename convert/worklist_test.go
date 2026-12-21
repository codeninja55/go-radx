package convert

import (
	"context"
	"errors"
	"iter"
	"strings"
	"testing"
	"time"

	"github.com/codeninja55/go-radx/dicom"
	"github.com/codeninja55/go-radx/dimse"
	"github.com/codeninja55/go-radx/fhir/r4"
	"github.com/codeninja55/go-radx/fhir/r5"
	"github.com/codeninja55/go-radx/hl7v2"
)

type worklistSCP []*dicom.DataSet

func (items worklistSCP) Find(ctx context.Context, _ *dicom.DataSet, _ dimse.QueryLevel, _ dimse.OpInfo) iter.Seq2[dimse.Status, *dicom.DataSet] {
	return func(yield func(dimse.Status, *dicom.DataSet) bool) {
		for _, item := range items {
			if ctx.Err() != nil || !yield(dimse.StatusWorklistPending, item) {
				return
			}
		}
	}
}

func scheduledStep(suffix string) WorklistStep {
	return WorklistStep{
		AccessionNumber:          "ACC-" + suffix,
		StudyInstanceUID:         dicom.UID("2.25.12345" + suffix),
		RequestedProcedureID:     "RP-" + suffix,
		ScheduledProcedureStepID: "SPS-" + suffix,
		StationAETitle:           "SCANNER" + suffix,
		Modality:                 "CT",
		Start:                    time.Date(2026, 12, 1, 9, 30, 0, 0, time.FixedZone("AEST", 10*3600)),
	}
}

func TestORMToWorklistCFind(t *testing.T) {
	msg := groupMessage(t, "ORM^O01",
		"PID|||PAT-1||Test^One||19800229|F\r"+
			"PV1||I|Ward^3^A|||||^Ref\\T\\T^Doc|||||||||||V1\rORC|NW|COMMON|FILL-1||||^^^^^S|||||^Ord\\F\\X^Doc\rOBR|1|PLAC-1||HEAD^Head CT"+strings.Repeat("|", 27)+"^Pain \\T\\ fever\r"+
			"PID|||PAT-2||Test^Two||19910101|M\rORC|NW|PLAC-2|COMMON\rOBR|1||FILL-2|CHEST^Chest MR"+strings.Repeat("|", 12)+"^Fall\\T\\back"+strings.Repeat("|", 11)+"^^^^^A\r")
	steps := []WorklistStep{scheduledStep("1"), scheduledStep("2")}
	steps[0].PerformingPhysicianName.Alphabetic.FamilyName = "Perform"
	steps[0].StationName, steps[0].Location, steps[0].Status = "North", "Room1", "ARRIVED"
	steps[0].ContrastAgent, steps[0].PreMedication = "Contrast", "Medication"
	steps[1].Modality = "MR"
	results, err := ORMToWorklistItems(msg, steps)
	if err != nil || len(results) != 2 {
		t.Fatalf("got %d groups, want two: %v", len(results), err)
	}
	var items worklistSCP
	for i, result := range results {
		if result.Group != i+1 || result.Item == nil || result.Report == nil || result.Err != nil {
			t.Fatalf("unexpected result for group %d: %v", i+1, result.Err)
		}
		items = append(items, result.Item)
	}
	contexts := dimse.BasicWorklistContexts()
	addr := startDIMSESCP(t, contexts, items)
	scu, err := dimse.NewAE("MWL-SCU")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	assoc, err := scu.Associate(ctx, addr, "SKEL-SCP", contexts)
	if err != nil {
		t.Fatal(err)
	}
	defer assoc.Release(ctx)

	var matches, successes int
	for status, ds := range assoc.FindWorklist(ctx, dimse.NewWorklistQuery()) {
		if status.IsSuccess() && ds == nil {
			successes++
			continue
		}
		if !status.IsPending() || ds == nil || matches >= len(steps) {
			t.Fatalf("unexpected worklist response: %s", status)
		}
		suffix := []string{"1", "2"}[matches]
		checkWorklistValue(t, ds, dicom.TagPatientID, "PAT-"+suffix)
		checkWorklistValue(t, ds, dicom.TagPatientBirthDate, []string{"19800229", "19910101"}[matches])
		checkWorklistValue(t, ds, dicom.TagPatientSex, []string{"F", "M"}[matches])
		checkWorklistValue(t, ds, dicom.TagRequestingPhysician, []string{"Ord|X^Doc", "Fall&back"}[matches])
		checkWorklistValue(t, ds, dicom.TagRequestedProcedurePriority, []string{"STAT", "HIGH"}[matches])
		if matches == 0 {
			checkWorklistValue(t, ds, dicom.TagReferringPhysicianName, "Ref&T^Doc")
			checkWorklistValue(t, ds, dicom.TagAdmissionID, "V1")
			checkWorklistValue(t, ds, dicom.TagCurrentPatientLocation, "Ward^3^A")
			checkWorklistValue(t, ds, dicom.TagReasonForTheRequestedProcedure, "Pain & fever")
		} else {
			checkEmptyKeys(t, ds, dicom.TagAdmissionID, dicom.TagCurrentPatientLocation, dicom.TagReferringPhysicianName)
		}
		checkWorklistValue(t, ds, dicom.TagPatientName, []string{"Test^One", "Test^Two"}[matches])
		checkWorklistValue(t, ds, dicom.TagPlacerOrderNumberImagingServiceRequest, "PLAC-"+suffix)
		checkWorklistValue(t, ds, dicom.TagFillerOrderNumberImagingServiceRequest, "FILL-"+suffix)
		checkWorklistValue(t, ds, dicom.TagAccessionNumber, "ACC-"+suffix)
		checkWorklistValue(t, ds, dicom.TagRequestedProcedureID, "RP-"+suffix)
		checkWorklistValue(t, ds, dicom.TagStudyInstanceUID, string(steps[matches].StudyInstanceUID))
		checkWorklistValue(t, ds, dicom.TagRequestedProcedureDescription, []string{"Head CT", "Chest MR"}[matches])
		checkWorklistValue(t, ds, dicom.TagTimezoneOffsetFromUTC, "+1000")
		seq, ok := ds.GetSequence(dicom.TagScheduledProcedureStepSequence)
		if !ok || seq.Len() != 1 {
			t.Fatal("expected one scheduled procedure step")
		}
		for step := range seq.Items() {
			if matches == 0 {
				checkWorklistValue(t, step.DataSet, dicom.TagScheduledPerformingPhysicianName, "Perform")
				checkWorklistValue(t, step.DataSet, dicom.TagScheduledStationName, "North")
				checkWorklistValue(t, step.DataSet, dicom.TagScheduledProcedureStepLocation, "Room1")
				checkWorklistValue(t, step.DataSet, dicom.TagScheduledProcedureStepStatus, "ARRIVED")
				checkWorklistValue(t, step.DataSet, dicom.TagRequestedContrastAgent, "Contrast")
				checkWorklistValue(t, step.DataSet, dicom.TagPreMedication, "Medication")
			} else {
				checkEmptyKeys(t, step.DataSet, dicom.TagScheduledPerformingPhysicianName, dicom.TagScheduledStationName, dicom.TagScheduledProcedureStepLocation)
			}
			checkWorklistValue(t, step.DataSet, dicom.TagScheduledProcedureStepID, "SPS-"+suffix)
			checkWorklistValue(t, step.DataSet, dicom.TagScheduledStationAETitle, "SCANNER"+suffix)
			checkWorklistValue(t, step.DataSet, dicom.TagModality, steps[matches].Modality)
			checkWorklistValue(t, step.DataSet, dicom.TagScheduledProcedureStepStartDate, "20261201")
			checkWorklistValue(t, step.DataSet, dicom.TagScheduledProcedureStepStartTime, "093000")
		}
		matches++
	}
	if err := assoc.LastError(); err != nil || matches != 2 || successes != 1 {
		t.Fatalf("got %d matches, %d successes: %v", matches, successes, err)
	}
}

func checkWorklistValue(t *testing.T, ds *dicom.DataSet, tag dicom.Tag, want string) {
	t.Helper()
	if values, ok := ds.GetStrings(tag); !ok || len(values) != 1 || values[0] != want {
		t.Errorf("%s = %q, want only %q", tag, values, want)
	}
}

func TestServiceRequestToWorklist(t *testing.T) {
	msg := groupMessage(t, "OMG^O19", "PID|||P1^^^HOSP||Test^One\r"+
		"PV1||I|Ward^3^A|||||^Refer^Doc|||||||||||V1\rORC|NW|PLAC|FILL||||^^^^^R|||||^Order^Doc\rOBR|1|||36643-5^Chest XR^LN"+strings.Repeat("|", 27)+"^Pain\r")
	sr4, _, err := ORMToServiceRequestR4(msg, WithStrictLoss())
	if err != nil {
		t.Fatal(err)
	}
	sr5, _, err := ORMToServiceRequestR5(msg, WithStrictLoss())
	if err != nil {
		t.Fatal(err)
	}
	patient := WorklistPatient{Name: dicom.PersonName{Alphabetic: dicom.NameComponents{FamilyName: "Test", GivenName: "One"}}, BirthDate: "19991231", Sex: "F"}
	step := scheduledStep("1")
	ds4, _, err := ServiceRequestToWorklistR4(sr4, patient, step, WithStrictLoss())
	if err != nil {
		t.Fatal(err)
	}
	sr5.Identifier[0], sr5.Identifier[1] = sr5.Identifier[1], sr5.Identifier[0]
	ds5, _, err := ServiceRequestToWorklistR5(sr5, patient, step, WithStrictLoss())
	if err != nil {
		t.Fatal(err)
	}
	for _, ds := range []*dicom.DataSet{ds4, ds5} {
		checkWorklistValue(t, ds, dicom.TagPatientID, "P1")
		checkWorklistValue(t, ds, dicom.TagPatientBirthDate, "19991231")
		checkWorklistValue(t, ds, dicom.TagPatientSex, "F")
		checkWorklistValue(t, ds, dicom.TagRequestedProcedurePriority, "ROUTINE")
		checkWorklistValue(t, ds, dicom.TagAdmissionID, "V1")
		checkWorklistValue(t, ds, dicom.TagRequestingPhysician, "Order^Doc")
		checkWorklistValue(t, ds, dicom.TagReasonForTheRequestedProcedure, "Pain")
		checkWorklistValue(t, ds, dicom.TagIssuerOfPatientID, "HOSP")
		checkWorklistValue(t, ds, dicom.TagPlacerOrderNumberImagingServiceRequest, "PLAC")
		checkWorklistValue(t, ds, dicom.TagFillerOrderNumberImagingServiceRequest, "FILL")
		seq, ok := ds.GetSequence(dicom.TagRequestedProcedureCodeSequence)
		if !ok || seq.Len() != 1 {
			t.Fatal("missing requested procedure code")
		}
		for item := range seq.Items() {
			checkWorklistValue(t, item.DataSet, dicom.TagCodeValue, "36643-5")
			checkWorklistValue(t, item.DataSet, dicom.TagCodingSchemeDesignator, "LN")
			checkWorklistValue(t, item.DataSet, dicom.TagCodeMeaning, "Chest XR")
		}
	}
	invalid := patient
	invalid.Sex = "X"
	if ds, _, err := ServiceRequestToWorklistR5(sr5, invalid, step); ds != nil || !errors.Is(err, ErrMalformedSource) {
		t.Fatal("invalid sex accepted")
	}
	invalid = patient
	invalid.BirthDate = "20010229"
	if ds, _, err := ServiceRequestToWorklistR4(sr4, invalid, step); ds != nil || !errors.Is(err, ErrMalformedSource) {
		t.Fatal("invalid DA accepted")
	}
	other := *sr4
	other.Requester = &r4.Reference{Type: new("Organization"), Display: new("Clinic")}
	other.Encounter = &r4.Reference{Type: new("Location"), Identifier: &r4.Identifier{Value: new("Ward")}}
	unmatched, losses, err := ServiceRequestToWorklistR4(&other, patient, step)
	if err != nil || len(losses.Dropped) != 4 {
		t.Fatalf("incorrect reference losses: %v %v", losses, err)
	}
	checkEmptyKeys(t, unmatched, dicom.TagRequestingPhysician, dicom.TagAdmissionID)
	other.Encounter = sr4.Encounter
	other.Requester = &r4.Reference{Display: new("Clinic")}
	unmatched, losses, err = ServiceRequestToWorklistR4(&other, patient, step)
	if err != nil || len(losses.Dropped) != 1 {
		t.Fatalf("expected display loss: %v %v", losses, err)
	}
	checkEmptyKeys(t, unmatched, dicom.TagRequestingPhysician)
	if _, _, err := ServiceRequestToWorklistR4(&other, patient, step, WithStrictLoss()); err == nil {
		t.Fatal("expected strict requester loss")
	}
	other.Requester = &r4.Reference{Reference: new("Practitioner/1"), Display: new("Order^Doc")}
	matched, _, err := ServiceRequestToWorklistR4(&other, patient, step)
	if err != nil {
		t.Fatal(err)
	}
	checkWorklistValue(t, matched, dicom.TagRequestingPhysician, "Order^Doc")
	sr4.Requester.Display = new("Order^Doc^^^")
	normalized, _, err := ServiceRequestToWorklistR4(sr4, patient, step, WithStrictLoss())
	if err != nil {
		t.Fatal(err)
	}
	checkWorklistValue(t, normalized, dicom.TagRequestingPhysician, "Order^Doc")
	sr4.Requester.Display = new("PRIVATE^A^B^C^D^E")
	if ds, _, err := ServiceRequestToWorklistR4(sr4, patient, step); ds != nil || !errors.Is(err, ErrMalformedSource) || strings.Contains(err.Error(), "PRIVATE") {
		t.Fatal("expected redacted PN error")
	}
	sr5.Identifier = append(sr5.Identifier, r5.Identifier{Value: new("PRIVATE")})
	ds, report, err := ServiceRequestToWorklistR5(sr5, patient, step, WithStrictLoss())
	if _, ok := errors.AsType[*LossError](err); !ok || ds != nil || len(report.Dropped) == 0 || strings.Contains(err.Error(), "PRIVATE") {
		t.Fatalf("expected a redacted loss error, got %v", err)
	}
	sr5.DoNotPerform = new(true)
	if ds, _, err := ServiceRequestToWorklistR5(sr5, patient, step); ds != nil || !errors.Is(err, ErrUnsupportedSource) {
		t.Fatalf("expected a prohibited order to fail, got %v", err)
	}
}

func TestWorklistGroupFailures(t *testing.T) {
	msg := groupMessage(t, "ORM^O01", "PID|||PAT||Sample\rORC|NW|P1\rOBR|1|||CT\rORC|CA|P2\rOBR|2|||MR\rORC|NW|P3\rOBR|3|||US\r")
	steps := []WorklistStep{scheduledStep("1"), scheduledStep("2"), scheduledStep("3")}
	if items, err := ORMToWorklistItems(msg, steps[:2]); items != nil || !errors.Is(err, ErrMalformedSource) {
		t.Fatalf("mismatched step count: %v", err)
	}
	steps[0].AccessionNumber = "PRIVATE\\OTHER"
	items, err := ORMToWorklistItems(msg, steps)
	if !errors.Is(err, ErrMalformedSource) || !errors.Is(err, ErrUnsupportedSource) || strings.Contains(err.Error(), "PRIVATE") || len(items) != 3 {
		t.Fatalf("expected two redacted group failures: %v", err)
	}
	if items[0].Item != nil || items[1].Item != nil || items[2].Err != nil || items[2].Item == nil {
		t.Fatal("failed orders must keep their own slots")
	}
	checkWorklistValue(t, items[2].Item, dicom.TagPlacerOrderNumberImagingServiceRequest, "P3")
	checkWorklistValue(t, items[2].Item, dicom.TagRequestedProcedureID, "RP-3")
}

func TestWorklistIdentifiers(t *testing.T) {
	msg := groupMessage(t, "ORM^O01", "PID|||PAT||Test\rORC|NW|PLAC\rOBR|1|||XR^Chest XR^LN\r")
	request, _, err := ORMToServiceRequestR5(msg)
	if err != nil {
		t.Fatal(err)
	}
	patient := WorklistPatient{Name: dicom.PersonName{Alphabetic: dicom.NameComponents{FamilyName: "Test"}}}
	step := scheduledStep("1")
	step.AccessionNumber = ""
	appendIdentifier(&request.Identifier, "AC-123", "ACSN")
	ds, _, err := ServiceRequestToWorklistR5(request, patient, step)
	if err != nil {
		t.Fatal(err)
	}
	checkWorklistValue(t, ds, dicom.TagAccessionNumber, "AC-123")
	step.AccessionNumber = "OTHER"
	if ds, _, err := ServiceRequestToWorklistR5(request, patient, step); ds != nil || !errors.Is(err, ErrMalformedSource) {
		t.Fatalf("conflicting accession numbers: %v", err)
	}
	step.AccessionNumber = ""
	appendIdentifier(&request.Identifier, "OTHER", "PLAC")
	if ds, _, err := ServiceRequestToWorklistR5(request, patient, step); ds != nil || !errors.Is(err, ErrMalformedSource) {
		t.Fatalf("ambiguous placer: %v", err)
	}
	request.Identifier = request.Identifier[:1]
	request.Subject.Type = nil
	request.Subject.Reference = new("Group/123")
	if ds, _, err := ServiceRequestToWorklistR5(request, patient, step); ds != nil || !errors.Is(err, ErrUnsupportedSource) {
		t.Fatalf("a group identifier cannot supply a PatientID: %v", err)
	}
	request.Subject.Reference = new("https://example.org/fhir/Patient/123/_history/2")
	ds, _, err = ServiceRequestToWorklistR5(request, patient, step)
	if err != nil {
		t.Fatal(err)
	}
	checkWorklistValue(t, ds, dicom.TagPatientID, "PAT")
	request.Subject.Type = new("Patient")
	for _, link := range []string{"https://example.org/people/123", "https://example.org/id", "urn:uuid:7ab02240-d13c-4b42-bb7f-425685b26834"} {
		request.Subject.Reference = &link
		ds, _, err = ServiceRequestToWorklistR5(request, patient, step)
		if err != nil {
			t.Fatal(err)
		}
		checkWorklistValue(t, ds, dicom.TagPatientID, "PAT")
	}
	for _, link := range []string{"Group/123", "https://example.org/fhir/Group/123/_history/2", "https://example.org/Group/123?x=1", "https://example.org/_history/base/Group/123", "https://example.org/_history/base/Group/123/_history/2"} {
		request.Subject.Reference = &link
		if _, _, err := ServiceRequestToWorklistR5(request, patient, step); !errors.Is(err, ErrUnsupportedSource) {
			t.Error("conflicting group accepted")
		}
	}
	request.Subject = &r5.Reference{Reference: new("Patient/123")}
	if ds, _, err := ServiceRequestToWorklistR5(request, patient, step); ds != nil || !errors.Is(err, ErrMissingIdentifier) {
		t.Fatalf("a reference URL cannot supply a PatientID: %v", err)
	}
}

func TestWorklistOrderPairs(t *testing.T) {
	msg := groupMessage(t, "ORM^O01", "PID|||PAT||Test\rORC|NW|COMMON\r"+
		"OBR|1|PLAC1||CT^Head^LOCAL\rOBR|2|PLAC2||MR^Head\\F\\neck^DCM\r")
	steps := []WorklistStep{scheduledStep("1"), scheduledStep("2")}
	results, err := ORMToWorklistItems(msg, steps, WithStrictLoss())
	if _, ok := errors.AsType[*LossError](err); !ok || len(results) != 2 || results[0].Item != nil || results[1].Item == nil {
		t.Fatalf("expected only the local coding to fail: %v", err)
	}
	checkWorklistValue(t, results[1].Item, dicom.TagPlacerOrderNumberImagingServiceRequest, "PLAC2")
	checkWorklistValue(t, results[1].Item, dicom.TagRequestedProcedureDescription, "Head|neck")
}

func TestInvalidWorklistStep(t *testing.T) {
	msg := groupMessage(t, "ORM^O01", "PID|||PAT||Test\rORC|NW|PLAC\rOBR|1|||XR\r")
	for _, tc := range []struct {
		name   string
		change func(*WorklistStep)
		want   error
	}{
		{"status", func(s *WorklistStep) { s.Status = "arrived" }, ErrMalformedSource},
		{"location", func(s *WorklistStep) { s.Location = strings.Repeat("x", 17) }, ErrMalformedSource},
		{"contrast", func(s *WorklistStep) { s.ContrastAgent = strings.Repeat("x", 65) }, ErrMalformedSource},
		{"physician", func(s *WorklistStep) { s.PerformingPhysicianName.Alphabetic.FamilyName = "A^B" }, ErrMalformedSource},
		{"missing ID", func(s *WorklistStep) { s.RequestedProcedureID = "" }, ErrMissingIdentifier},
		{"invalid UID", func(s *WorklistStep) { s.StudyInstanceUID = "01.2" }, ErrMalformedSource},
		{"missing time", func(s *WorklistStep) { s.Start = time.Time{} }, ErrMalformedSource},
		{"submicrosecond time", func(s *WorklistStep) { s.Start = s.Start.Add(1) }, ErrMalformedSource},
		{"station", func(s *WorklistStep) { s.StationAETitle = "ÉQUIPE" }, ErrMalformedSource},
		{"modality", func(s *WorklistStep) { s.Modality = "ct" }, ErrMalformedSource},
		{"oversized ID", func(s *WorklistStep) { s.ScheduledProcedureStepID = strings.Repeat("a", 17) }, ErrMalformedSource},
	} {
		t.Run(tc.name, func(t *testing.T) {
			step := scheduledStep("1")
			tc.change(&step)
			items, err := ORMToWorklistItems(msg, []WorklistStep{step})
			if !errors.Is(err, tc.want) || len(items) != 1 || items[0].Item != nil {
				t.Fatalf("expected a failed group: %v", err)
			}
		})
	}
}

func checkEmptyKeys(t *testing.T, ds *dicom.DataSet, tags ...dicom.Tag) {
	t.Helper()
	for _, tag := range tags {
		_, ok := ds.Get(tag)
		v, _ := ds.GetString(tag)
		if !ok || v != "" {
			t.Errorf("expected empty %s", tag)
		}
	}
}

func TestWorklistDemographicLoss(t *testing.T) {
	for _, tc := range []struct {
		date, sex, wantDate, wantSex string
		losses                       int
	}{
		{"198002", "X", "", "", 3}, {"198002290830", "N", "19800229", "O", 2}, {"", "U", "", "", 1},
	} {
		msg := groupMessage(t, "ORM^O01", "PID|||PAT||Test||"+tc.date+"|"+tc.sex+"\rORC|NW|P|||||^^^^^Z\rOBR|1|||CT\r")
		steps := []WorklistStep{scheduledStep("1")}
		items, err := ORMToWorklistItems(msg, steps)
		if err != nil || len(items[0].Report.Dropped) != tc.losses {
			t.Fatalf("unexpected loss: %v %v", err, items)
		}
		ds := items[0].Item
		checkEmptyKeys(t, ds, dicom.TagRequestedProcedurePriority, dicom.TagRequestingPhysician)
		checkWorklistValue(t, ds, dicom.TagPatientBirthDate, tc.wantDate)
		checkWorklistValue(t, ds, dicom.TagPatientSex, tc.wantSex)
		items, err = ORMToWorklistItems(msg, steps, WithStrictLoss())
		if _, ok := errors.AsType[*LossError](err); !ok || items[0].Item != nil {
			t.Fatalf("expected strict loss: %v", err)
		}
	}
}

func TestWorklistPatient(t *testing.T) {
	p4 := &r4.Patient{Name: []r4.HumanName{{Family: new("Test"), Given: []string{"One", "Two"}}}, BirthDate: new("2000-02-29"), Gender: new(r4.AdministrativeGender("male"))}
	p5 := &r5.Patient{Name: []r5.HumanName{{Family: new("Test"), Given: []string{"One", "Two"}}}, BirthDate: new("2000-02-29"), Gender: new(r5.AdministrativeGender("male"))}
	a, _, err := WorklistPatientFromR4(p4, WithStrictLoss())
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := WorklistPatientFromR5(p5, WithStrictLoss())
	if err != nil || a != b || a.Name.String() != "Test^One^Two" || a.BirthDate != "20000229" || a.Sex != "M" {
		t.Fatalf("incorrect demographics: %v", err)
	}
	p4.Name = append(p4.Name, r4.HumanName{Text: new("Alias")})
	_, _, err = WorklistPatientFromR4(p4, WithStrictLoss())
	if _, ok := errors.AsType[*LossError](err); !ok {
		t.Error("extra name not reported")
	}
	p4.Name = p4.Name[:1]
	p4.BirthDate = new("2000-02")
	_, _, err = WorklistPatientFromR4(p4, WithStrictLoss())
	if _, ok := errors.AsType[*LossError](err); !ok {
		t.Fatal("partial date accepted")
	}
	p5.BirthDate = new("2001-02-29")
	if _, _, err := WorklistPatientFromR5(p5); !errors.Is(err, ErrMalformedSource) {
		t.Fatal("invalid date accepted")
	}
}

func TestWorklistReasonLoss(t *testing.T) {
	msg := groupMessage(t, "ORM^O01", "PID|||P1||Test^One\rORC|NW|PLAC|FILL\rOBR|1|||36643-5^Chest^LN\r")
	sr, _, err := ORMToServiceRequestR4(msg)
	if err != nil {
		t.Fatal(err)
	}
	patient := WorklistPatient{}
	patient.Name.Alphabetic.FamilyName = "Test"
	for _, tc := range []struct {
		coding r4.Coding
		want   string
	}{{r4.Coding{Display: new("Pain")}, "Pain"}, {r4.Coding{Code: new("ABC")}, "ABC"}} {
		sr.ReasonCode = []r4.CodeableConcept{{Coding: []r4.Coding{tc.coding}}, {Text: new("Second")}}
		ds, report, err := ServiceRequestToWorklistR4(sr, patient, scheduledStep("1"))
		if err != nil || len(report.Dropped) != 1 {
			t.Fatalf("reason loss: %v %v", err, report)
		}
		checkWorklistValue(t, ds, dicom.TagReasonForTheRequestedProcedure, tc.want)
	}
	sr.ReasonCode = []r4.CodeableConcept{{Coding: []r4.Coding{{Display: new("")}}}}
	_, _, err = ServiceRequestToWorklistR4(sr, patient, scheduledStep("1"), WithStrictLoss())
	if _, ok := errors.AsType[*LossError](err); !ok {
		t.Errorf("empty coding not reported: %v", err)
	}
}

func TestWorklistPatientFallback(t *testing.T) {
	for _, p := range []*r5.Patient{nil, {}, {Name: []r5.HumanName{{}}}} {
		if _, _, err := WorklistPatientFromR5(p); !errors.Is(err, ErrMalformedSource) {
			t.Error("missing name accepted")
		}
	}
	for _, tc := range []struct {
		gender r5.AdministrativeGender
		sex    string
		losses int
	}{{"female", "F", 0}, {"other", "O", 0}, {"unknown", "", 0}, {"unmapped", "", 1}} {
		p := &r5.Patient{Name: []r5.HumanName{{Text: new("Test")}}, Gender: &tc.gender}
		got, report, err := WorklistPatientFromR5(p)
		if err != nil || got.Name.String() != "Test" || got.Sex != tc.sex || len(report.Dropped) != tc.losses {
			t.Errorf("unexpected demographics for %s: %v", tc.gender, err)
		}
		p.Name = append(p.Name, r5.HumanName{Text: new("Alias")})
		_, _, err = WorklistPatientFromR5(p, WithStrictLoss())
		if _, ok := errors.AsType[*LossError](err); !ok {
			t.Error("expected strict loss")
		}
	}
}

func TestWorklistEscapedText(t *testing.T) {
	const header = "MSH|^~\\&|LAB|TEST|RAD|TEST|20261001||ORM^O01|ID|P|2.5||||||8859/1\rPID|||PAT||Test\r"
	msg, err := hl7v2.Parse([]byte(header + "ORC|NW|COMMON|F\\XE9\\|||||||||^Dr\\XE9\\\rOBR|1|P\\XE9\\||CT" + strings.Repeat("|", 27) + "^Caf\\XE9\\\r"))
	if err != nil {
		t.Fatal(err)
	}
	items, err := ORMToWorklistItems(msg, []WorklistStep{scheduledStep("1")})
	if err != nil {
		t.Fatal(err)
	}
	ds := items[0].Item
	checkWorklistValue(t, ds, dicom.TagPlacerOrderNumberImagingServiceRequest, "Pé")
	checkWorklistValue(t, ds, dicom.TagFillerOrderNumberImagingServiceRequest, "Fé")
	checkWorklistValue(t, ds, dicom.TagRequestingPhysician, "Dré")
	checkWorklistValue(t, ds, dicom.TagReasonForTheRequestedProcedure, "Café")
	msg = groupMessage(t, "ORM^O01", "PID|||PAT||Test\rORC|NW|P\\E\\F\\E\\\rOBR|1|||CT\r")
	if _, err = ORMToWorklistItems(msg, []WorklistStep{scheduledStep("1")}); !errors.Is(err, ErrMalformedSource) {
		t.Fatal("literal backslashes must not become a different order number")
	}
}

func TestWorklistMultibyteName(t *testing.T) {
	msg := groupMessage(t, "ORM^O01", "PID|||PAT||Test\rORC|NW|PLAC\rOBR|1|||XR^Chest XR^LN\r")
	request, _, err := ORMToServiceRequestR5(msg)
	if err != nil {
		t.Fatal(err)
	}
	name := dicom.PersonName{Alphabetic: dicom.NameComponents{FamilyName: "Test"}, Ideographic: dicom.NameComponents{FamilyName: strings.Repeat("山", 64)}}
	ds, _, err := ServiceRequestToWorklistR5(request, WorklistPatient{Name: name}, scheduledStep("1"))
	if err != nil {
		t.Fatal(err)
	}
	checkWorklistValue(t, ds, dicom.TagPatientName, name.String())
	name.Ideographic.GivenName = "A"
	if _, _, err := ServiceRequestToWorklistR5(request, WorklistPatient{Name: name}, scheduledStep("1")); !errors.Is(err, ErrMalformedSource) {
		t.Fatal("overlong name group accepted")
	}
}

func TestWorklistLongReason(t *testing.T) {
	step := scheduledStep("1")
	reason := strings.Repeat("é", 65)
	msg := groupMessage(t, "ORM^O01", "PID|||PAT||Test\rORC|NW|PLAC\rOBR|1|||XR^Chest^LN"+strings.Repeat("|", 27)+"^"+reason+"\r")
	items, err := ORMToWorklistItems(msg, []WorklistStep{step})
	if err != nil || len(items[0].Report.Dropped) != 1 {
		t.Fatalf("expected one omitted reason: %v", err)
	}
	if _, ok := items[0].Item.GetString(dicom.TagReasonForTheRequestedProcedure); ok {
		t.Fatal("reason must not be truncated")
	}
	request, _, err := ORMToServiceRequestR4(msg)
	if err != nil {
		t.Fatal(err)
	}
	patient := WorklistPatient{Name: dicom.PersonName{Alphabetic: dicom.NameComponents{FamilyName: "Test"}}}
	ds, _, err := ServiceRequestToWorklistR4(request, patient, step, WithStrictLoss())
	if _, ok := errors.AsType[*LossError](err); !ok || ds != nil || strings.Contains(err.Error(), reason) {
		t.Fatalf("expected redacted strict loss: %v", err)
	}
	request.ReasonCode = []r4.CodeableConcept{{Text: new(strings.Repeat("é", 64))}}
	ds, _, err = ServiceRequestToWorklistR4(request, patient, step, WithStrictLoss())
	if err != nil {
		t.Fatal(err)
	}
	checkWorklistValue(t, ds, dicom.TagReasonForTheRequestedProcedure, strings.Repeat("é", 64))
}

func TestWorklistEmptyOrderNumber(t *testing.T) {
	msg := groupMessage(t, "ORM^O01", "PID|||PAT||Test\rORC|NW|COMMON^RIS\rOBR|1|\\H\\^BAD|\\N\\^OTHER|CT\r")
	a, err := ORMToServiceRequestsR4(msg)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ORMToServiceRequestsR5(msg)
	if err != nil {
		t.Fatal(err)
	}
	x, y := a[0].ServiceRequest.Identifier, b[0].ServiceRequest.Identifier
	if len(x) != 1 || len(y) != 1 || *x[0].Value != "COMMON" || *y[0].Value != "COMMON" || *x[0].System != "RIS" || *y[0].System != "RIS" {
		t.Fatal("expected only the common placer and its authority")
	}
	items, err := ORMToWorklistItems(msg, []WorklistStep{scheduledStep("1")})
	if err != nil {
		t.Fatal(err)
	}
	checkWorklistValue(t, items[0].Item, dicom.TagPlacerOrderNumberImagingServiceRequest, "COMMON")
}

func TestWorklistUnreadableAuthority(t *testing.T) {
	msg := groupMessage(t, "ORM^O01", "PID|||PAT||Test\rORC|NW|PLAC^\\XFF\\\rOBR|1|||CT\r")
	steps := []WorklistStep{scheduledStep("1")}
	items, err := ORMToWorklistItems(msg, steps)
	if err != nil || len(items[0].Report.Dropped) != 1 {
		t.Fatalf("expected only an authority loss: %v", err)
	}
	checkWorklistValue(t, items[0].Item, dicom.TagPlacerOrderNumberImagingServiceRequest, "PLAC")
	items, err = ORMToWorklistItems(msg, steps, WithStrictLoss())
	if _, ok := errors.AsType[*LossError](err); !ok || items[0].Item != nil {
		t.Fatalf("expected strict authority loss: %v", err)
	}
}
