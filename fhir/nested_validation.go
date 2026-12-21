package fhir

import (
	"reflect"
	"strconv"
)

const unknownContained = "contained resource has an absent or unregistered resourceType"

// Validate the current field values, so correcting a retained code clears its
// issue. Track only active ancestors: shared objects must be checked at each path.
func (reg *Registry) validateNested(r Resource, path string, outcome *OperationOutcome) {
	plan := reg.objectFor(r)
	if plan == nil {
		return
	}
	walk := bindingWalk{registry: reg, outcome: outcome, active: make(map[any]bool)}
	walk.object(reflect.ValueOf(r).Elem(), plan, path)
}

type bindingWalk struct {
	registry *Registry
	outcome  *OperationOutcome
	active   map[any]bool
}

func (w *bindingWalk) object(v reflect.Value, plan *objectPlan, path string) {
	ptr := v.Addr().Interface()
	if w.active[ptr] {
		return
	}
	root := len(w.active) == 0
	w.active[ptr] = true
	defer delete(w.active, ptr)

	for _, field := range plan.fields {
		if root && field.valid != nil {
			continue // the generated descriptor already checks the root's codes
		}
		value := v.FieldByIndex(field.index)
		if value.IsNil() {
			continue
		}
		fieldPath := path + "." + field.name
		if value.Kind() == reflect.Pointer {
			w.element(value.Elem(), field, fieldPath)
			continue
		}
		for i := range value.Len() {
			w.element(value.Index(i), field, fieldPath+"["+strconv.Itoa(i)+"]")
		}
	}
}

func (w *bindingWalk) element(v reflect.Value, field objectField, path string) {
	switch {
	case field.valid != nil:
		if !field.valid(v.String()) {
			AddIssue(w.outcome, SeverityError, IssueTypeValue, path,
				"code is not in the required "+v.Type().Name()+" value set")
		}
	case field.child != nil:
		w.object(v, field.child, path)
	default:
		r, ok := v.Interface().(Resource)
		if !ok || isNilResource(r) {
			return
		}
		if _, raw := r.(*RawResource); raw {
			AddIssue(w.outcome, SeverityError, IssueTypeStructure, path, unknownContained)
			return
		}
		if plan := w.registry.objectFor(r); plan != nil {
			w.object(reflect.ValueOf(r).Elem(), plan, path)
		}
	}
}
