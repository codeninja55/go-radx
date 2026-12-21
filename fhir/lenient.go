package fhir

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
)

// RawResource preserves an unrecognised contained object. Its contents have not
// been interpreted or validated against a resource definition.
type RawResource struct {
	raw          json.RawMessage
	resourceType string
}

// ResourceType returns the supplied discriminator, or the empty string if absent.
func (r *RawResource) ResourceType() string { return r.resourceType }

// RawJSON returns a copy of the original object, including internal whitespace.
func (r *RawResource) RawJSON() json.RawMessage { return bytes.Clone(r.raw) }

// MarshalJSON emits the retained object. encoding/json may compact it or escape strings.
func (r *RawResource) MarshalJSON() ([]byte, error) { return r.RawJSON(), nil }

// The registry builds this graph once at registration. Only closed codes and
// fields leading to nested objects need special handling. Generated JSON hooks
// still own primitives, their extension siblings, and custom scalar codecs.
type objectPlan struct {
	fields []objectField
}

type objectField struct {
	name  string
	index []int
	valid func(string) bool
	child *objectPlan
}

func (reg *Registry) planObject(t reflect.Type) *objectPlan {
	if existing := reg.objects[t]; existing != nil {
		return existing
	}
	plan := &objectPlan{}
	reg.objects[t] = plan // recursive types can refer back to this plan
	for _, field := range reflect.VisibleFields(t) {
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "" || name == "-" || !field.IsExported() {
			continue
		}
		typ := field.Type
		if typ.Kind() != reflect.Pointer && typ.Kind() != reflect.Slice {
			continue
		}
		elem := typ.Elem()
		f := objectField{name: name, index: field.Index, valid: reg.bindings[elem]}
		switch {
		case elem == reflect.TypeFor[Resource](), f.valid != nil:
		case elem.Kind() == reflect.Struct && elem.PkgPath() == t.PkgPath() && !elem.ConvertibleTo(reflect.TypeFor[Decimal]()):
			f.child = reg.planObject(elem)
		default:
			continue
		}
		plan.fields = append(plan.fields, f)
	}
	return plan
}

func (reg *Registry) objectFor(r Resource) *objectPlan {
	reg.factoryMu.RLock()
	defer reg.factoryMu.RUnlock()
	t := reflect.TypeOf(r)
	if t.Kind() != reflect.Pointer {
		return nil
	}
	return reg.objects[t.Elem()]
}

func (reg *Registry) decodeResource(data []byte, r Resource, mode DecodeMode) error {
	if mode != DecodeLenient {
		return json.Unmarshal(data, r)
	}
	plan := reg.objectFor(r)
	if plan == nil {
		return ErrResourceTypeMismatch
	}
	return reg.decodeObject(data, reflect.ValueOf(r).Elem(), plan)
}

func (reg *Registry) decodeObject(data []byte, dst reflect.Value, plan *objectPlan) error {
	obj, err := SplitRawObject(data)
	if err != nil {
		return err
	}
	// Take nested fields before re-encoding anything. A contained object inside
	// a Bundle must retain the original bytes even across multiple ancestors.
	for _, field := range plan.fields {
		raw, ok := TakeRawField(obj, field.name)
		if !ok {
			continue
		}
		if err := reg.decodeField(raw, dst.FieldByIndex(field.index), field); err != nil {
			return fmt.Errorf("%s: %w", field.name, err)
		}
	}
	// Backbones such as Subscription.filterBy use resourceType as data.
	if _, resource := dst.Addr().Interface().(Resource); resource {
		delete(obj, "resourceType")
	}
	if len(obj) == 0 {
		return nil
	}
	residual, err := RemarshalObject(obj)
	if err != nil {
		return err
	}
	return json.Unmarshal(residual, dst.Addr().Interface())
}

func (reg *Registry) decodeField(raw []byte, dst reflect.Value, field objectField) error {
	if dst.Kind() == reflect.Pointer {
		if bytes.Equal(raw, nullToken) && (field.child != nil || field.valid != nil) {
			return nil
		}
		dst.Set(reflect.New(dst.Type().Elem()))
		return reg.decodeElement(raw, dst.Elem(), field)
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return err
	}
	if items == nil {
		return nil
	}
	dst.Set(reflect.MakeSlice(dst.Type(), len(items), len(items)))
	for i, item := range items {
		if err := reg.decodeElement(item, dst.Index(i), field); err != nil {
			return fmt.Errorf("element %d: %w", i, err)
		}
	}
	return nil
}

func (reg *Registry) decodeElement(raw []byte, dst reflect.Value, field objectField) error {
	switch {
	case field.valid != nil:
		// A code slice cannot distinguish a null item from an empty string.
		if bytes.Equal(raw, nullToken) {
			return fmt.Errorf("fhir: %w: expected a code string", ErrUnknownCode)
		}
		value, _, err := DecodeCode(raw, field.valid, dst.Type().Name(), DecodeLenient)
		if err != nil {
			return err
		}
		dst.SetString(value)
	case field.child != nil:
		return reg.decodeObject(raw, dst, field.child)
	default:
		resource, err := reg.unmarshalResource(raw, DecodeLenient, field.name == "contained")
		if err != nil {
			return err
		}
		dst.Set(reflect.ValueOf(resource))
	}
	return nil
}
