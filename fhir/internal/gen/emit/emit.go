// Package emit is the generator's emitter stage. It turns the planner's
// emitter-ready PlannedTypes into byte-stable, gofmt-clean Go source through
// text/template followed by a go/format pass, so the committed generated files are
// reproduced byte-for-byte on every run. The emitter makes no Go-shape decision —
// every name, type, and tag is already fixed by the planner; the emitter only
// renders. The output carries the standard "DO NOT EDIT" banner so the
// generated-never-hand-edited property is signalled in the file itself.
package emit

import (
	"bytes"
	"embed"
	"fmt"
	"go/format"
	"sort"
	"strings"
	"text/template"

	"github.com/codeninja55/go-radx/fhir/internal/gen/plan"
)

//go:embed templates/*.tmpl
var templatesFS embed.FS

// File is the input to a single emitted Go file: the target package, the imports the
// rendered types require, and the planned types to render in the file. The emitter
// renders the types in the given order, so the caller fixes the order (canonical,
// stable) before calling Emit.
type File struct {
	// Package is the Go package clause of the emitted file (for example "r5").
	Package string

	// Types are the planned types rendered into the file, in the order given.
	Types []plan.PlannedType
}

// Emit renders a File to formatted Go source. It executes the datatype template, runs
// the result through go/format (so the output is gofmt-stable and any template
// whitespace slop is normalised), and returns the formatted bytes. A template or
// format error is returned with the rendered source attached so a failure is
// diagnosable. The returned bytes are deterministic for a given File: the same plan
// always yields the same source, which is what makes regeneration byte-for-byte
// reproducible.
func Emit(f File) ([]byte, error) {
	tmpl, err := template.New("datatype.go.tmpl").ParseFS(templatesFS, "templates/datatype.go.tmpl")
	if err != nil {
		return nil, fmt.Errorf("emit: parse template: %w", err)
	}

	data := struct {
		Package string
		Imports []string
		Types   []plan.PlannedType
	}{
		Package: f.Package,
		Imports: requiredImports(f.Types),
		Types:   f.Types,
	}

	var raw bytes.Buffer
	if err := tmpl.Execute(&raw, data); err != nil {
		return nil, fmt.Errorf("emit: execute template: %w", err)
	}

	formatted, err := format.Source(raw.Bytes())
	if err != nil {
		return nil, fmt.Errorf("emit: gofmt the rendered source: %w\n--- rendered ---\n%s", err, raw.String())
	}
	return formatted, nil
}

// Registry is the input to the per-release registry file: the target package and the
// resources whose factories the generated init() registers. The emitter renders the
// resources in the order given, so the caller fixes a stable (canonical) order before
// calling EmitRegistry.
type Registry struct {
	// Package is the Go package clause of the emitted registry file (for example "r5").
	Package string

	// Resources are the release's resources, each contributing one factory
	// registration. Only the Go name is needed; the resourceType constant the
	// registration references is the generated <GoName>ResourceType.
	Resources []RegistryEntry
}

// RegistryEntry names one resource for the registry: its Go type name, from which the
// generated <GoName>ResourceType constant and the &<GoName>{} factory are derived.
type RegistryEntry struct {
	GoName string
}

// Primitives is the input to the per-release primitive-wrapper file: the target
// package and the wrapper descriptors to render. The wrappers box a primitive value so
// it can satisfy a choice group's sealed value interface, which a built-in scalar
// cannot. The caller fixes a stable (sorted) order before calling EmitPrimitives.
type Primitives struct {
	// Package is the Go package clause of the emitted file (for example "r5").
	Package string

	// Wrappers are the release primitive wrapper descriptors, in stable order.
	Wrappers []plan.PrimitiveWrapper
}

// EmitPrimitives renders a release's primitive wrapper types to formatted Go source.
// Each wrapper is a distinct named type per FHIR primitive code so a choice Value()
// type switch can recover which branch was set; the decimal wrapper delegates its JSON
// round-trip to fhir.Decimal so the lexical form is preserved. Like Emit, the output is
// deterministic for a given Primitives, keeping regeneration byte-for-byte reproducible.
func EmitPrimitives(p Primitives) ([]byte, error) {
	tmpl, err := template.New("primitives.go.tmpl").ParseFS(templatesFS, "templates/primitives.go.tmpl")
	if err != nil {
		return nil, fmt.Errorf("emit: parse primitives template: %w", err)
	}

	data := struct {
		Package  string
		Imports  []string
		Wrappers []plan.PrimitiveWrapper
	}{
		Package:  p.Package,
		Imports:  primitiveImports(p.Wrappers),
		Wrappers: p.Wrappers,
	}

	var raw bytes.Buffer
	if err := tmpl.Execute(&raw, data); err != nil {
		return nil, fmt.Errorf("emit: execute primitives template: %w", err)
	}

	formatted, err := format.Source(raw.Bytes())
	if err != nil {
		return nil, fmt.Errorf("emit: gofmt the rendered primitives: %w\n--- rendered ---\n%s", err, raw.String())
	}
	return formatted, nil
}

// primitiveImports returns the deduplicated, sorted import paths the wrapper file
// needs: the root fhir package when a wrapper delegates to fhir.Decimal, and
// encoding/json plus strconv when the integer64 wrapper renders its quoted JSON string
// form. A file with neither needs no imports.
func primitiveImports(wrappers []plan.PrimitiveWrapper) []string {
	set := map[string]bool{}
	for _, w := range wrappers {
		switch w.Kind {
		case plan.WrapperDecimal:
			set["github.com/codeninja55/go-radx/fhir"] = true
		case plan.WrapperInt64String:
			set["encoding/json"] = true
			set["strconv"] = true
		}
	}
	out := make([]string, 0, len(set))
	for imp := range set {
		out = append(out, imp)
	}
	sort.Strings(out)
	return out
}

// Enums is the input to the per-release required-binding enum file: the target
// package and the planned enums to render, both the enumerable closed enums and the
// documented not-inlined boundaries. The caller fixes a stable (sorted) order before
// calling EmitEnums so the file is byte-stable.
type Enums struct {
	// Package is the Go package clause of the emitted enum file (for example "r5").
	Package string

	// Enums are the release's required-binding enums, in stable order.
	Enums []plan.PlannedEnum
}

// EmitEnums renders a release's required-binding enums to formatted Go source. Each
// enumerable binding becomes a closed defined string type with a const set, a
// set-membership validator, a strict-by-default ParseXxx, and a strict UnmarshalJSON
// that rejects out-of-set codes with fhir.ErrUnknownCode (FHIR-013); each
// non-enumerable binding becomes a documented not-inlined plain string type, never a
// silently-empty closed enum. The output is deterministic for a given Enums, keeping
// regeneration byte-for-byte reproducible.
func EmitEnums(e Enums) ([]byte, error) {
	tmpl, err := template.New("enum.go.tmpl").ParseFS(templatesFS, "templates/enum.go.tmpl")
	if err != nil {
		return nil, fmt.Errorf("emit: parse enum template: %w", err)
	}

	data := struct {
		Package string
		Imports []string
		Enums   []plan.PlannedEnum
	}{
		Package: e.Package,
		Imports: enumImports(e.Enums),
		Enums:   e.Enums,
	}

	var raw bytes.Buffer
	if err := tmpl.Execute(&raw, data); err != nil {
		return nil, fmt.Errorf("emit: execute enum template: %w", err)
	}

	formatted, err := format.Source(raw.Bytes())
	if err != nil {
		return nil, fmt.Errorf("emit: gofmt the rendered enums: %w\n--- rendered ---\n%s", err, raw.String())
	}
	return formatted, nil
}

// enumImports returns the import paths the enum file needs: the root fhir package
// (fhir.ParseCode, fhir.DecodeCode, fhir.ErrUnknownCode) whenever any enumerable enum
// is present, since a not-inlined-only file is plain string aliases needing no import.
func enumImports(enums []plan.PlannedEnum) []string {
	for _, e := range enums {
		if !e.NotInlined {
			return []string{"github.com/codeninja55/go-radx/fhir", "reflect"}
		}
	}
	return nil
}

// EmitRegistry renders a release's resourceType→factory registry file to formatted Go
// source. The generated init() registers each resource's factory with the root fhir
// package, so fhir.UnmarshalResource can dispatch by resourceType. Like Emit, the
// output is deterministic for a given Registry, which keeps regeneration
// byte-for-byte reproducible.
func EmitRegistry(r Registry) ([]byte, error) {
	tmpl, err := template.New("registry.go.tmpl").ParseFS(templatesFS, "templates/registry.go.tmpl")
	if err != nil {
		return nil, fmt.Errorf("emit: parse registry template: %w", err)
	}

	var raw bytes.Buffer
	if err := tmpl.Execute(&raw, r); err != nil {
		return nil, fmt.Errorf("emit: execute registry template: %w", err)
	}

	formatted, err := format.Source(raw.Bytes())
	if err != nil {
		return nil, fmt.Errorf("emit: gofmt the rendered registry: %w\n--- rendered ---\n%s", err, raw.String())
	}
	return formatted, nil
}

// Descriptors is the input to the per-release validation-descriptor file: the target
// package and the resource validation descriptors to render. The emitter renders them
// in the order given, so the caller fixes a stable (canonical) order before calling
// EmitDescriptors.
type Descriptors struct {
	// Package is the Go package clause of the emitted file (for example "r5").
	Package string

	// Descriptors are the release's per-resource validation descriptors, in stable
	// order.
	Descriptors []plan.ValidationDescriptor
}

// NeedsStrconv reports whether any descriptor renders an indexed path — a repeating
// backbone walk or a repeating primitive lexical check — so the template imports
// strconv only when the rendered file uses it (an unused import would fail gofmt's
// compile of the golden fixtures, which carry no repeating walks).
func (d Descriptors) NeedsStrconv() bool {
	for _, vd := range d.Descriptors {
		if descriptorNeedsStrconv(vd) {
			return true
		}
	}
	return false
}

// descriptorNeedsStrconv reports whether one descriptor's closures or helpers render
// an indexed (strconv.Itoa) path.
func descriptorNeedsStrconv(vd plan.ValidationDescriptor) bool {
	if callsNeedStrconv(vd.RequiredCalls) || callsNeedStrconv(vd.LexicalCalls) || checksNeedStrconv(vd.Primitives) {
		return true
	}
	for _, binding := range vd.Bindings {
		if binding.Repeats {
			return true
		}
	}
	for _, h := range vd.Helpers {
		if callsNeedStrconv(h.RequiredCalls) || callsNeedStrconv(h.LexicalCalls) || checksNeedStrconv(h.Primitives) {
			return true
		}
	}
	return false
}

func callsNeedStrconv(calls []plan.BackboneCall) bool {
	for _, c := range calls {
		if c.Repeats {
			return true
		}
	}
	return false
}

func checksNeedStrconv(checks []plan.PrimitiveCheck) bool {
	for _, c := range checks {
		if c.Repeats {
			return true
		}
	}
	return false
}

// EmitDescriptors renders a release's per-resource validation descriptors to formatted
// Go source. The generated init() registers one fhir.ValidationDescriptor per resource
// with the root engine, each carrying typed closures over the concrete resource for
// required-element presence (top-level and inside backbone elements, via the emitted
// walk helpers), choice-group mutual exclusion, required-binding code validity, and
// date/time-family primitive lexical validity, so fhir.Validate consumes generated
// metadata rather than reflecting at call time. Like Emit, the output is deterministic
// for a given Descriptors, keeping regeneration byte-for-byte reproducible.
func EmitDescriptors(d Descriptors) ([]byte, error) {
	tmpl, err := template.New("descriptor.go.tmpl").ParseFS(templatesFS, "templates/descriptor.go.tmpl")
	if err != nil {
		return nil, fmt.Errorf("emit: parse descriptor template: %w", err)
	}

	var raw bytes.Buffer
	if err := tmpl.Execute(&raw, d); err != nil {
		return nil, fmt.Errorf("emit: execute descriptor template: %w", err)
	}

	formatted, err := format.Source(raw.Bytes())
	if err != nil {
		return nil, fmt.Errorf("emit: gofmt the rendered descriptors: %w\n--- rendered ---\n%s", err, raw.String())
	}
	return formatted, nil
}

// requiredImports computes the deduplicated, sorted import paths the planned types
// reference. It recognises the dependencies the generated code in this stage can
// carry: the root fhir import (fhir.Decimal, fhir.PrimitiveElement, and the
// "_field" sibling helpers) and encoding/json (a resource's always-resourceType
// MarshalJSON and the "_field" sibling marshal/unmarshal methods all call into
// encoding/json). Sorting keeps the import block stable across runs.
func requiredImports(types []plan.PlannedType) []string {
	const fhirImport = "github.com/codeninja55/go-radx/fhir"
	const jsonImport = "encoding/json"
	set := map[string]bool{}
	for _, t := range types {
		if t.IsResource() {
			set[jsonImport] = true
		}
		if hasPrimitiveSibling(t) {
			set[jsonImport] = true
			set[fhirImport] = true
		}
		if needsCustomUnmarshal(t) {
			set[jsonImport] = true
			set[fhirImport] = true
		}
		for _, f := range allFields(t) {
			if usesFHIR(f.GoType) {
				set[fhirImport] = true
			}
			if f.IsPrimitiveSibling() {
				set[fhirImport] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for imp := range set {
		out = append(out, imp)
	}
	sort.Strings(out)
	return out
}

// hasPrimitiveSibling reports whether a planned type or any of its backbones owns a
// primitive "_field" sibling, so the import set includes the dependencies the
// generated sibling marshal/unmarshal methods need.
func hasPrimitiveSibling(t plan.PlannedType) bool {
	if t.HasPrimitiveSibling() {
		return true
	}
	for _, bb := range t.Backbones {
		if bb.HasPrimitiveSibling() {
			return true
		}
	}
	return false
}

// needsCustomUnmarshal reports whether a planned type or any of its backbones requires
// a generated UnmarshalJSON, so the import set includes encoding/json (the residual
// struct decode) and the root fhir package (the SplitRawObject/TakeRawField helpers and
// the UnmarshalResource dispatch) the generated method calls.
func needsCustomUnmarshal(t plan.PlannedType) bool {
	if t.NeedsCustomUnmarshal() {
		return true
	}
	for _, bb := range t.Backbones {
		if bb.NeedsCustomUnmarshal() {
			return true
		}
	}
	return false
}

// allFields flattens a planned type's top-level fields and its backbones' fields, so
// import detection sees every field a file will write.
func allFields(t plan.PlannedType) []plan.Field {
	fields := append([]plan.Field(nil), t.Fields...)
	for _, bb := range t.Backbones {
		fields = append(fields, bb.Fields...)
	}
	return fields
}

// usesFHIR reports whether a Go field type references the root fhir package — the
// shared fhir.Decimal, fhir.PrimitiveElement, or the fhir.Resource interface a
// generated field can carry — so the import set includes the root package when any
// such type appears.
func usesFHIR(goType string) bool {
	return strings.Contains(goType, "fhir.")
}
