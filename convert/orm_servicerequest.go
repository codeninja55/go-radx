package convert

import (
	"fmt"

	"github.com/codeninja55/go-radx/fhir/r5"
	"github.com/codeninja55/go-radx/hl7v2"
)

// ORMToServiceRequestR5 converts an HL7 v2 order message (ORM^O01 or OMG^O19) to
// a FHIR R5 ServiceRequest. One hl7v2.OrderGroup (the common ORC with its OBR
// requests) becomes one ServiceRequest. A message carrying multiple order groups
// is rejected with ErrUnsupportedSource: the single-order-per-call limit is the
// documented v1 boundary, and the converter fails closed rather than guess which
// order to map (docs/reference/convert.md "ORMToServiceRequest"). Split the
// message into its OrderGroups upstream and call once per group.
//
// intent has no HL7 source and is defaulted to "order", recorded in
// Report.Defaulted. The subject carries the PID-3 patient identity logically
// (Reference.identifier), or the WithSubjectR5 reference when supplied — never a
// fabricated Reference.reference URL (the identity rule).
func ORMToServiceRequestR5(msg *hl7v2.Message, opts ...Option) (*r5.ServiceRequest, *Report, error) {
	cfg := newConfig(opts...)
	report := &Report{}

	if msg == nil {
		return nil, nil, fmt.Errorf("%w: message is nil", ErrMalformedSource)
	}

	orm, ok := hl7v2.AsORM(msg)
	if !ok {
		return nil, nil, fmt.Errorf("%w: MSH-9.1 is not ORM or OMG", ErrUnsupportedSource)
	}
	// AsORM accepts any ORM/OMG trigger; v1 supports only ORM^O01 and OMG^O19. A
	// different trigger structure maps order data differently, so reject it fail-
	// closed rather than guess (docs/reference/convert.md scope).
	if h, hasMSH := msg.MSH(); hasMSH && !supportedOrderTrigger(h.MessageType) {
		return nil, nil, fmt.Errorf("%w: order trigger %s^%s is not ORM^O01 or OMG^O19",
			ErrUnsupportedSource, h.MessageType.Code, h.MessageType.TriggerEvent)
	}

	groups := collectOrderGroups(orm)
	switch {
	case len(groups) == 0:
		return nil, nil, fmt.Errorf("%w: message carries no order group", ErrMalformedSource)
	case len(groups) > 1:
		// Fail closed: v1 maps one order per call. Mapping the first and dropping
		// the rest would silently lose orders, so reject the whole message.
		return nil, nil, fmt.Errorf("%w: message carries %d order groups, v1 maps one per call",
			ErrUnsupportedSource, len(groups))
	}

	return mapServiceRequestR5(msg, groups[0], cfg, report, false)
}

func mapServiceRequestR5(msg *hl7v2.Message, group hl7v2.OrderGroup, cfg config, report *Report, plural bool) (*r5.ServiceRequest, *Report, error) {
	sr := &r5.ServiceRequest{}

	if plural {
		sr.Identifier = groupIdentifiersR5(msg)
	} else {
		appendIdentifier(&sr.Identifier, group.Common.PlacerOrderNumber, "PLAC")
		appendIdentifier(&sr.Identifier, group.Common.FillerOrderNumber, "FILL")
	}

	status := orderStatus(group.Common)
	if status == r5.RequestStatusUnknown {
		if plural {
			report.defaulted("ServiceRequest.status", "unknown", "missing or unmapped ORC-1 and ORC-5")
		} else {
			status = r5.RequestStatusActive
		}
	}
	sr.Status = &status

	// intent is required by FHIR and has no HL7 source; default it and record the
	// default so the mapping decision is auditable.
	intent := r5.RequestIntentOrder
	sr.Intent = &intent
	report.defaulted("ServiceRequest.intent", "order", "ORM has no intent field; defaulted per convert.md")

	if len(group.Requests) > 0 {
		obr := group.Requests[0]
		if code := serviceCode(obr.UniversalServiceID); code != nil {
			sr.Code = &r5.CodeableReference{Concept: code}
		}
		for i := range group.Requests[1:] {
			// Name the structural locus only; the ordered-procedure code is
			// clinical data and must not appear in a Report (PRD §9.1 no-PHI).
			report.dropped(
				fmt.Sprintf("OBR-4 UniversalServiceID (request %d)", i+2),
				"v1 ServiceRequest carries a single code; extra OBR requests are not mapped",
			)
		}
	}

	if authored := hl7DateTimeToFHIR(group.Common.DateTime, report, "ServiceRequest.authoredOn"); authored != "" {
		sr.AuthoredOn = &authored
	}

	if priority, ok := orderPriority(msg, report); ok {
		sr.Priority = &priority
	}

	if subject := patientSubjectR5(cfg, msg, report, "ServiceRequest.subject"); subject != nil {
		sr.Subject = subject
	}

	if encounter := encounterReferenceR5(msg); encounter != nil {
		sr.Encounter = encounter
	}

	if requester := requesterReferenceR5(msg); requester != nil {
		sr.Requester = requester
	}

	sr.Reason = append(sr.Reason, reasonForStudy(msg)...)

	if occ := orderOccurrence(msg, report, plural); occ != "" {
		sr.SetOccurrenceDateTime(r5.FHIRDateTime(occ))
	}

	rep, err := cfg.finalize(report)
	return sr, rep, err
}

// supportedOrderTrigger reports whether the message type is one of the v1-scoped
// order triggers: ORM^O01 or OMG^O19.
func supportedOrderTrigger(mt hl7v2.MessageType) bool {
	switch {
	case mt.Code == "ORM" && mt.TriggerEvent == "O01":
		return true
	case mt.Code == "OMG" && mt.TriggerEvent == "O19":
		return true
	default:
		return false
	}
}

// collectOrderGroups materialises the message's order groups so the count can be
// checked before mapping (the iterator is consumed once).
func collectOrderGroups(orm hl7v2.ORM) []hl7v2.OrderGroup {
	var groups []hl7v2.OrderGroup
	for g := range orm.Orders() {
		groups = append(groups, g)
	}
	return groups
}

// orderStatus maps ORC-1 Order Control / ORC-5 Order Status to a FHIR
// ServiceRequest.status. ORC-1 is the authoritative control code; ORC-5 is a
// secondary signal. The single-result API defaults an unknown pair to active.
func orderStatus(orc hl7v2.ORC) r5.RequestStatus {
	switch orc.OrderControl {
	case "NW", "XO":
		return r5.RequestStatusActive
	case "CA":
		return r5.RequestStatusRevoked
	case "CM":
		return r5.RequestStatusCompleted
	}
	switch orc.OrderStatus {
	case "CM":
		return r5.RequestStatusCompleted
	case "CA":
		return r5.RequestStatusRevoked
	}
	return r5.RequestStatusUnknown
}

func groupIdentifiersR5(msg *hl7v2.Message) []r5.Identifier {
	var ids []r5.Identifier
	for _, id := range orderIDs(msg) {
		appendIdentifier(&ids, id.value, id.role)
		if id.system != "" {
			ids[len(ids)-1].System = &id.system
		}
	}
	return ids
}

// serviceCode maps an OBR-4 CWE to a FHIR CodeableConcept, or nil when the code
// is empty. The Coding is carried across verbatim — go-radx does not translate
// between code systems.
func serviceCode(cwe hl7v2.CWE) *r5.CodeableConcept {
	if cwe.Code == "" && cwe.Text == "" {
		return nil
	}
	coding := r5.Coding{}
	if cwe.Code != "" {
		code := cwe.Code
		coding.Code = &code
	}
	if cwe.Text != "" {
		display := cwe.Text
		coding.Display = &display
	}
	if cwe.CodingSystem != "" {
		system := cwe.CodingSystem
		coding.System = &system
	}
	cc := &r5.CodeableConcept{Coding: []r5.Coding{coding}}
	if cwe.Text != "" {
		text := cwe.Text
		cc.Text = &text
	}
	return cc
}

// appendIdentifier appends a FHIR Identifier built from an HL7 EI order number,
// skipping an empty value. The order number carries no assigning-authority
// namespace in the typed ORC view, so the identifier carries its value and role.
func appendIdentifier(ids *[]r5.Identifier, value, role string) {
	if value == "" {
		return
	}
	v := value
	system := orderIdentifierTypeSystem
	*ids = append(*ids, r5.Identifier{Value: &v, Type: &r5.CodeableConcept{
		Coding: []r5.Coding{{System: &system, Code: &role}},
	}})
}

// orderPriority maps the HL7 v2 Quantity/Timing priority (ORC-7 component 6,
// falling back to OBR-27 component 6) to a FHIR RequestPriority. The HL7 Table
// 0027 codes map S→stat, A→asap, R/P→routine; an unrecognised code is dropped and
// recorded by locus only (never the raw value), because ServiceRequest.priority
// has a required binding and an out-of-set code would fail validation. ok is false
// when no priority is present or the code is unmapped.
func orderPriority(msg *hl7v2.Message, report *Report) (r5.RequestPriority, bool) {
	code := firstNonEmpty(getField(msg, "ORC-7-1-6"), getField(msg, "OBR-27-1-6"))
	if code == "" {
		return "", false
	}
	switch code {
	case "S":
		return r5.RequestPriorityStat, true
	case "A":
		return r5.RequestPriorityAsap, true
	case "R", "P":
		return r5.RequestPriorityRoutine, true
	default:
		report.dropped("ORC-7 / OBR-27 priority",
			"the Quantity/Timing priority code is not in HL7 Table 0027; ServiceRequest.priority needs a bound code, so it was dropped")
		return "", false
	}
}

// encounterReferenceR5 builds the ServiceRequest.encounter Reference from the
// PV1-19 Visit Number, carried as a logical Reference.identifier — never a
// fabricated Reference.reference URL (the identity rule). nil when no PV1 visit
// number is present.
func encounterReferenceR5(msg *hl7v2.Message) *r5.Reference {
	pv1, ok := msg.PV1()
	if !ok || pv1.VisitNumber.ID == "" {
		return nil
	}
	id := cxToIdentifierR5(pv1.VisitNumber)
	refType := encounterReferenceType
	return &r5.Reference{Type: &refType, Identifier: &id}
}

// encounterReferenceType is the FHIR resource type the encounter Reference points
// at.
const encounterReferenceType = "Encounter"

// requesterReferenceType is the FHIR resource type the requester Reference points
// at.
const requesterReferenceType = "Practitioner"

// requesterReferenceR5 builds the ServiceRequest.requester Reference from the
// ORC-12 Ordering Provider (an XCN). The provider's ID component becomes a logical
// Reference.identifier and the family/given name components the display — never a
// fabricated Reference.reference URL (the identity rule). nil when ORC-12 carries
// neither an ID nor a name.
func requesterReferenceR5(msg *hl7v2.Message) *r5.Reference {
	id := getField(msg, "ORC-12-1-1")
	family := getField(msg, "ORC-12-1-2")
	given := getField(msg, "ORC-12-1-3")
	if id == "" && family == "" && given == "" {
		return nil
	}

	refType := requesterReferenceType
	ref := &r5.Reference{Type: &refType}
	if id != "" {
		value := id
		ref.Identifier = &r5.Identifier{Value: &value}
	}
	if display := providerDisplay(family, given); display != "" {
		ref.Display = &display
	}
	return ref
}

// providerDisplay renders an XCN family/given pair as a "family^given" display,
// dropping an empty component, or "" when both are empty.
func providerDisplay(family, given string) string {
	switch {
	case family != "" && given != "":
		return family + "^" + given
	case family != "":
		return family
	default:
		return given
	}
}

// reasonForStudy maps OBR-31 Reason for Study (a CWE) to a ServiceRequest.reason
// CodeableReference concept, carrying the code, optional coding system, and
// display verbatim. An empty OBR-31 yields no reason.
func reasonForStudy(msg *hl7v2.Message) []r5.CodeableReference {
	code := getField(msg, "OBR-31-1-1")
	display := getField(msg, "OBR-31-1-2")
	system := getField(msg, "OBR-31-1-3")
	if code == "" && display == "" {
		return nil
	}
	coding := r5.Coding{}
	if code != "" {
		c := code
		coding.Code = &c
	}
	if display != "" {
		d := display
		coding.Display = &d
	}
	if system != "" {
		s := system
		coding.System = &s
	}
	cc := &r5.CodeableConcept{Coding: []r5.Coding{coding}}
	if display != "" {
		t := display
		cc.Text = &t
	}
	return []r5.CodeableReference{{Concept: cc}}
}

// orderOccurrence maps the requested service date/time (OBR-6, falling back to
// OBR-27 component 4) to a FHIR dateTime for ServiceRequest.occurrenceDateTime,
// preserving source precision and dropping a timezone-less time per
// hl7DateTimeToFHIR. "" when no requested date/time is present or parseable.
func orderOccurrence(msg *hl7v2.Message, report *Report, plural bool) string {
	raw := firstNonEmpty(getField(msg, "OBR-6"), getField(msg, "OBR-27-1-4"))
	if raw == "" {
		return ""
	}
	dtm, err := hl7v2.ParseDTM(raw)
	if err != nil {
		if plural {
			report.dropped("OBR-6 / OBR-27.4", "invalid requested date/time")
		}
		return ""
	}
	return hl7DateTimeToFHIR(dtm, report, "ServiceRequest.occurrenceDateTime")
}

// getField resolves a 1-based HL7 accessor key against the message, returning "" on
// any resolution error (the field model treats an absent position as empty).
func getField(msg *hl7v2.Message, key string) string {
	v, err := msg.Get(key)
	if err != nil {
		return ""
	}
	return v
}

// firstNonEmpty returns the first non-empty argument, or "".
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
