package r4

import (
	"encoding/json"
	"strings"
	"testing"
)

// A resource marshalled by value carries "resourceType" exactly as one marshalled by
// pointer does. Without it a receiver cannot tell what the document is.
func TestMarshalByValueCarriesResourceType(t *testing.T) {
	var patient Patient
	patient.ID = new("p-1")
	byValue, err := json.Marshal(patient)
	if err != nil {
		t.Fatalf("json.Marshal(value): %v", err)
	}
	byPointer, err := json.Marshal(&patient)
	if err != nil {
		t.Fatalf("json.Marshal(pointer): %v", err)
	}
	if string(byValue) != string(byPointer) {
		t.Errorf("marshal by value = %s, by pointer = %s", byValue, byPointer)
	}
	if !strings.HasPrefix(string(byValue), `{"resourceType":"Patient"`) {
		t.Errorf("marshal by value = %s, want \"resourceType\":\"Patient\" as the first key", byValue)
	}
}

// OperationOutcome has no primitive "_field" siblings, so it takes the other
// generated marshal path.
func TestMarshalByValueWithoutPrimitiveSiblings(t *testing.T) {
	out, err := json.Marshal(OperationOutcome{})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if !strings.HasPrefix(string(out), `{"resourceType":"OperationOutcome"`) {
		t.Errorf("marshal by value = %s, want \"resourceType\":\"OperationOutcome\" as the first key", out)
	}
}

// The same holds for a resource held by value where encoding/json cannot take its
// address: a map value, an interface value, and an array held in an interface. A slice
// element is addressable, so the slice case passed before the value receiver existed;
// it stays as a guard.
func TestMarshalByValueInsideContainers(t *testing.T) {
	var patient Patient
	patient.ID = new("p-1")
	for name, v := range map[string]any{
		"map":                map[string]Patient{"k": patient},
		"slice":              []Patient{patient},
		"interface":          struct{ R any }{R: patient},
		"array in interface": [1]Patient{patient},
	} {
		out, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !strings.Contains(string(out), `"resourceType":"Patient"`) {
			t.Errorf("%s: %s has no resourceType", name, out)
		}
	}
}

// json.Marshal writes null for a nil resource pointer without calling MarshalJSON. This
// passed before the value receiver existed; it stays as a guard. A direct call to
// MarshalJSON on a nil pointer panics, as it does for any value-receiver method.
func TestMarshalNilResourcePointerIsNull(t *testing.T) {
	var patient *Patient
	out, err := json.Marshal(patient)
	if err != nil || string(out) != "null" {
		t.Errorf("json.Marshal(nil *Patient) = %s, %v; want null", out, err)
	}
}
