package r4

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/codeninja55/go-radx/fhir"
)

func TestUnmarshalResourceNestedR4Bundle(t *testing.T) {
	const payload = `{
		"type":"collection",
		"entry":[
			{"fullUrl":"https://example.org/Patient/p1","resource":{"resourceType":"Patient","id":"p1","active":false}},
			{"fullUrl":"https://example.org/ServiceRequest/s1","resource":{
				"resourceType":"ServiceRequest","id":"s1","status":"active","intent":"order",
				"subject":{"reference":"Patient/p1"},
				"code":{"text":"Test procedure"},"reasonCode":[{"text":"Test reason"}],
				"contained":[{"resourceType":"Organization","id":"lab","name":"Test lab"}],
				"requester":{"reference":"#lab"}
			}}
		],
		"resourceType":"Bundle"
	}`
	resource, err := UnmarshalResource([]byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	bundle, ok := resource.(*Bundle)
	if !ok || len(bundle.Entry) != 2 || bundle.Entry[0].Resource == nil || bundle.Entry[1].Resource == nil {
		t.Fatalf("expected R4 Bundle with two resources, got %T", resource)
	}
	if _, ok := (*bundle.Entry[0].Resource).(*Patient); !ok {
		t.Fatalf("first entry = %T, want *Patient", *bundle.Entry[0].Resource)
	}
	request, ok := (*bundle.Entry[1].Resource).(*ServiceRequest)
	if !ok || len(request.Contained) != 1 {
		t.Fatal("expected R4 ServiceRequest with one contained resource")
	}
	if _, ok := request.Contained[0].(*Organization); !ok {
		t.Fatalf("contained resource = %T, want *Organization", request.Contained[0])
	}
	encoded, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(payload), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("bundle changed on round trip: %s", encoded)
	}
}

func TestUnmarshalResourceSliceR4Dispatch(t *testing.T) {
	const patient = `{"resourceType":"Patient"}`
	for _, tc := range []struct{ name, middle string }{
		{"missing type", `{"id":"test"}`},
		{"empty type", `{"resourceType":""}`},
		{"R5 only", `{"resourceType":"SubscriptionTopic"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := []byte("[" + patient + "," + tc.middle + "," + patient + "]")
			got, err := UnmarshalResourceSlice(data)
			if !errors.Is(err, fhir.ErrUnknownResourceType) || got != nil {
				t.Fatalf("got %d resources and %v, want nil and ErrUnknownResourceType", len(got), err)
			}
		})
	}
}
