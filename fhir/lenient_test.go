package fhir_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/codeninja55/go-radx/fhir"
	"github.com/codeninja55/go-radx/fhir/r4"
	"github.com/codeninja55/go-radx/fhir/r5"
)

func TestDecodeModes(t *testing.T) {
	for _, release := range []struct {
		name     string
		strict   func([]byte) (fhir.Resource, error)
		decode   func([]byte, fhir.DecodeMode) (fhir.Resource, error)
		validate func(fhir.Resource) *fhir.OperationOutcome
	}{
		{"R4", r4.UnmarshalResource, r4.UnmarshalResourceWithMode, r4.Validate},
		{"R5", r5.UnmarshalResource, r5.UnmarshalResourceWithMode, r5.Validate},
	} {
		for _, tc := range []struct {
			input, path, rejected string
			strictError           error
		}{
			{`{"resourceType":"Patient","gender":"F"}`, "Patient.gender", "F", fhir.ErrUnknownCode},
			{`{"resourceType":"Patient","gender":""}`, "Patient.gender", "", fhir.ErrUnknownCode},
			{`{"resourceType":"Patient","identifier":[{"use":"USUAL"}]}`, "Patient.identifier[0].use", "USUAL", fhir.ErrUnknownCode},
			{`{"resourceType":"ServiceRequest","status":"Active"}`, "ServiceRequest.status", "Active", fhir.ErrUnknownCode},
			{`{"resourceType":"DiagnosticReport","status":"signed"}`, "DiagnosticReport.status", "signed", fhir.ErrUnknownCode},
			{`{"resourceType":"Patient","contained":[{"resourceType":"VendorResource","extra":[42,null]}]}`, "Patient.contained[0]", "VendorResource", fhir.ErrUnknownResourceType},
			{`{"resourceType":"Patient","contained":[{"value":"private"}]}`, "Patient.contained[0]", "private", fhir.ErrUnknownResourceType},
			{`{"resourceType":"Patient","contact":[{},{"gender":"private"}]}`, "Patient.contact[1].gender", "private", fhir.ErrUnknownCode},
			{`{"resourceType":"AllergyIntolerance","category":["food","private"]}`, "AllergyIntolerance.category[1]", "private", fhir.ErrUnknownCode},
			{`{"resourceType":"AllergyIntolerance","category":["food",""]}`, "AllergyIntolerance.category[1]", "", fhir.ErrUnknownCode},
			{`{"resourceType":"Bundle","type":"private","total":1,"entry":[{"search":{}}]}`, "Bundle.type", "private", fhir.ErrUnknownCode},
		} {
			t.Run(release.name+"/"+tc.path+"/"+tc.rejected, func(t *testing.T) {
				t.Parallel()
				data := []byte(tc.input)
				if _, err := release.strict(data); !errors.Is(err, tc.strictError) {
					t.Fatalf("default decode error = %v", err)
				} else {
					checkRedacted(t, err.Error(), tc.rejected)
				}
				got, err := release.decode(data, fhir.DecodeLenient)
				if err != nil {
					t.Fatal(err)
				}
				checkRoundTrip(t, got, tc.input)
				checkIssue(t, release.validate(got), tc.path, tc.rejected)
			})
		}
		t.Run(release.name+"/invalid", func(t *testing.T) {
			for _, input := range []string{
				`{"resourceType":"VendorResource"}`,
				`{"resourceType":"Bundle","entry":[{"resource":{"resourceType":"VendorResource"}}]}`,
				`{"resourceType":"Patient","contained":[null]}`,
				`{"resourceType":"Patient","contained":[{"resourceType":5}]}`,
				`{"resourceType":"Patient","contained":[{"resourceType":"Patient","active":"yes"}]}`,
				`{"resourceType":"Patient","gender":true}`,
				`{"resourceType":"AllergyIntolerance","category":["food",null]}`,
				`{"resourceType":"Patient","contained":[`,
			} {
				if got, err := release.decode([]byte(input), fhir.DecodeLenient); err == nil || got != nil {
					t.Fatalf("accepted malformed or unsupported input %s", input)
				}
			}
		})
	}
}

func checkRedacted(t *testing.T, text, rejected string) {
	t.Helper()
	if rejected != "" && strings.Contains(text, rejected) {
		t.Errorf("rejected value in diagnostic: %s", text)
	}
}

func checkIssue(t *testing.T, outcome *fhir.OperationOutcome, path, rejected string) {
	t.Helper()
	count := 0
	for _, issue := range outcome.Issue {
		checkRedacted(t, issue.Diagnostics+issue.Expression, rejected)
		if issue.Expression == path && issue.Severity == fhir.SeverityError {
			count++
		}
	}
	if count != 1 {
		t.Errorf("expected one issue at %s, got %+v", path, outcome.Issue)
	}
}

func checkRoundTrip(t *testing.T, resource fhir.Resource, input string) {
	t.Helper()
	raw, err := json.Marshal(resource)
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(input), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("marshal = %s, want %s", raw, input)
	}
}

func TestLenientSubscriptionFilter(t *testing.T) {
	const input = `{"resourceType":"Subscription","filterBy":[{"resourceType":"Observation","filterParameter":"status","value":"final","comparator":"private"}]}`
	sub, err := r5.UnmarshalWithMode[*r5.Subscription]([]byte(input), fhir.DecodeLenient)
	if err != nil {
		t.Fatal(err)
	}
	checkRoundTrip(t, sub, input)
	checkIssue(t, r5.Validate(sub), "Subscription.filterBy[0].comparator", "private")
}

func TestNestedLenientBundle(t *testing.T) {
	const opaque = `{ "resourceType": "VendorResource", "label": "<x>", "value": 1.2300 }`
	const input = `{"resourceType":"Bundle","type":"collection","entry":[{"resource":{
		"resourceType":"Patient","contained":[{"resourceType":"Patient","gender":"private"},` + opaque + `],
		"identifier":[{"use":"USUAL","_use":{"id":"sibling"}}]
	}}]}`
	for _, reg := range []*fhir.Registry{r4.Registry, r5.Registry} {
		data := []byte(input)
		resource, err := reg.UnmarshalResourceWithMode(data, fhir.DecodeLenient)
		if err != nil {
			t.Fatal(err)
		}
		clear(data)
		var contained []fhir.Resource
		switch b := resource.(type) {
		case *r4.Bundle:
			contained = (*b.Entry[0].Resource).(*r4.Patient).Contained
		case *r5.Bundle:
			contained = (*b.Entry[0].Resource).(*r5.Patient).Contained
		}
		if !reg.Contains(contained[0]) {
			t.Fatal("known contained resource lost its release")
		}
		raw := contained[1].(*fhir.RawResource)
		clear(raw.RawJSON())
		if string(raw.RawJSON()) != opaque || raw.ResourceType() != "VendorResource" {
			t.Fatal("original object was not retained")
		}
		checkRoundTrip(t, resource, input)
		outcome := reg.Validate(resource)
		checkIssue(t, outcome, "Bundle.entry[0].resource.contained[0].gender", "private")
		checkIssue(t, outcome, "Bundle.entry[0].resource.contained[1]", "VendorResource")
		checkIssue(t, outcome, "Bundle.entry[0].resource.identifier[0].use", "USUAL")
	}
}

func TestDecodeModeRegistry(t *testing.T) {
	data := []byte(`{"resourceType":"Patient","gender":"female"}`)
	for _, mode := range []fhir.DecodeMode{fhir.DecodeStrict, fhir.DecodeLenient} {
		if p, err := r4.UnmarshalWithMode[*r5.Patient](data, mode); err == nil || p != nil {
			t.Errorf("R4 accepted an R5 target in mode %v", mode)
		}
		if p, err := r5.UnmarshalWithMode[*r4.Patient](data, mode); err == nil || p != nil {
			t.Errorf("R5 accepted an R4 target in mode %v", mode)
		}
		if p, err := fhir.UnmarshalWithMode[*r5.Patient](nil, data, mode); err == nil || p != nil {
			t.Errorf("accepted a nil registry in mode %v", mode)
		}
		if p, err := r5.UnmarshalWithMode[*r5.Patient](data, mode); err != nil || p == nil {
			t.Errorf("R5 rejected an R5 target in mode %v: %v", mode, err)
		}
	}
}

func TestCheckedDecodeMode(t *testing.T) {
	data := []byte(`{"resourceType":"Patient","gender":"","identifier":[{"use":"USUAL"}]}`)
	p4, err := r4.UnmarshalWithMode[*r4.Patient](data, fhir.DecodeLenient)
	if err != nil || p4.Gender == nil || *p4.Gender != "" {
		t.Fatalf("R4 empty code: %v", err)
	}
	p5, err := r5.UnmarshalWithMode[*r5.Patient](data, fhir.DecodeLenient)
	if err != nil || p5.Gender == nil || *p5.Gender != "" {
		t.Fatalf("R5 empty code: %v", err)
	}
	p5.Gender = new(r5.AdministrativeGenderFemale)
	p5.Identifier[0].Use = new(r5.IdentifierUseUsual)
	p5.Contained = []fhir.Resource{p5}
	if issues := r5.Validate(p5); issues.HasErrors() {
		t.Errorf("stale findings: %+v", issues)
	}
	if _, err := r5.UnmarshalWithMode[*r5.Observation](data, fhir.DecodeLenient); !errors.Is(err, fhir.ErrResourceTypeMismatch) {
		t.Fatalf("type mismatch: %v", err)
	}
	if _, err := r4.ParseAdministrativeGender(""); !errors.Is(err, fhir.ErrUnknownCode) {
		t.Fatal(err)
	}
	if _, err := r5.ParseAdministrativeGender(""); !errors.Is(err, fhir.ErrUnknownCode) {
		t.Fatal(err)
	}
	for _, p := range []fhir.Resource{&r4.Patient{}, &r5.Patient{}} {
		if err := json.Unmarshal(data, p); !errors.Is(err, fhir.ErrUnknownCode) {
			t.Fatalf("direct decode: %v", err)
		}
	}
}

func TestConcurrentDecodeModes(t *testing.T) {
	for _, reg := range []*fhir.Registry{r4.Registry, r5.Registry} {
		for _, mode := range []fhir.DecodeMode{fhir.DecodeStrict, fhir.DecodeLenient} {
			t.Run("concurrent", func(t *testing.T) {
				t.Parallel()
				data := []byte(`{"resourceType":"Patient","gender":"F"}`)
				for range 100 {
					_, err := reg.UnmarshalResourceWithMode(data, mode)
					if mode == fhir.DecodeStrict && !errors.Is(err, fhir.ErrUnknownCode) || mode == fhir.DecodeLenient && err != nil {
						t.Fatalf("mode %d: %v", mode, err)
					}
				}
			})
		}
	}
}
