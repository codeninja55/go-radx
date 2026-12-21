package convert

import (
	"errors"
	"fmt"

	"github.com/codeninja55/go-radx/fhir/r4"
	"github.com/codeninja55/go-radx/fhir/r5"
	"github.com/codeninja55/go-radx/hl7v2"
)

// DiagnosticReportResult holds one OBR in source order. Group starts at one.
// On failure only Group, Report and Err are populated.
type DiagnosticReportResult[D, O any] struct {
	Group            int
	DiagnosticReport *D
	Observations     []*O
	Report           *Report
	Err              error
}

// ServiceRequestResult holds one ORC/OBR pair in source order. Group starts at
// one. A missing OBR occupies a failed slot. Check Err before using ServiceRequest.
type ServiceRequestResult[S any] struct {
	Group          int
	ServiceRequest *S
	Report         *Report
	Err            error
}

// ORUToDiagnosticReportsR4 maps all ORU^R01 groups. The returned error joins
// group errors, including strict losses. A message error returns no groups.
func ORUToDiagnosticReportsR4(msg *hl7v2.Message, opts ...Option) ([]DiagnosticReportResult[r4.DiagnosticReport, r4.Observation], error) {
	return diagnosticReports(msg, newConfig(opts...), mapDiagnosticReportR4)
}

// ORUToDiagnosticReportsR5 is the R5 equivalent of ORUToDiagnosticReportsR4.
func ORUToDiagnosticReportsR5(msg *hl7v2.Message, opts ...Option) ([]DiagnosticReportResult[r5.DiagnosticReport, r5.Observation], error) {
	return diagnosticReports(msg, newConfig(opts...), mapDiagnosticReportR5)
}

// ORMToServiceRequestsR4 maps all ORM^O01 or OMG^O19 pairs. The returned error
// joins group errors, including strict losses. A message error returns no groups.
func ORMToServiceRequestsR4(msg *hl7v2.Message, opts ...Option) ([]ServiceRequestResult[r4.ServiceRequest], error) {
	cfg := newConfig(opts...)
	return serviceRequests(msg, cfg, cfg.subjectR4 != nil, mapServiceRequestR4)
}

// ORMToServiceRequestsR5 is the R5 equivalent of ORMToServiceRequestsR4.
func ORMToServiceRequestsR5(msg *hl7v2.Message, opts ...Option) ([]ServiceRequestResult[r5.ServiceRequest], error) {
	cfg := newConfig(opts...)
	return serviceRequests(msg, cfg, cfg.subjectR5 != nil, mapServiceRequestR5)
}

// Keep the source delimiters and charset. Each view exposes only one order to
// message-based accessors. The typed lenses alone skip malformed boundaries.
func groupViews(msg *hl7v2.Message, results bool) ([]hl7v2.Message, error) {
	if msg == nil || len(msg.Segments) == 0 || msg.Segments[0].ID() != "MSH" {
		return nil, fmt.Errorf("%w: missing MSH", ErrMalformedSource)
	}
	h, ok := msg.MSH()
	if !ok || (results && (h.MessageType.Code != "ORU" || h.MessageType.TriggerEvent != "R01")) || (!results && !supportedOrderTrigger(h.MessageType)) {
		return nil, fmt.Errorf("%w: unsupported MSH-9", ErrUnsupportedSource)
	}
	var views []hl7v2.Message
	var pid, pv1, orc *hl7v2.Segment
	start := func(obr *hl7v2.Segment) {
		view := *msg
		view.Segments = []hl7v2.Segment{msg.Segments[0]}
		for _, seg := range []*hl7v2.Segment{pid, pv1, orc, obr} {
			if seg != nil {
				view.Segments = append(view.Segments, *seg)
			}
		}
		views = append(views, view)
	}
	// An ORM ORC can have several OBRs. Keep an empty order visible when
	// the next boundary arrives before its first request.
	pending := false
	inResult := false
	for i := 1; i < len(msg.Segments); i++ {
		seg := &msg.Segments[i]
		switch seg.ID() {
		case "MSH":
			return nil, fmt.Errorf("%w: repeated MSH", ErrMalformedSource)
		case "PID", "PV1", "ORC":
			if pending {
				start(nil)
			}
			pending, inResult = false, false
			switch seg.ID() {
			case "PID":
				pid, pv1, orc = seg, nil, nil
			case "PV1":
				pv1, orc = seg, nil
			case "ORC":
				orc = seg
				pending = !results
			}
		case "OBR":
			if !results && orc == nil {
				return nil, fmt.Errorf("%w: OBR without ORC", ErrMalformedSource)
			}
			start(seg)
			pending, inResult = false, results
			if results {
				orc = nil
			}
		case "OBX":
			if !results {
				continue
			}
			if !inResult {
				return nil, fmt.Errorf("%w: OBX without OBR", ErrMalformedSource)
			}
			current := &views[len(views)-1]
			current.Segments = append(current.Segments, *seg)
		}
	}
	if pending {
		start(nil)
	}
	if len(views) == 0 {
		return nil, fmt.Errorf("%w: no order groups", ErrMalformedSource)
	}
	return views, nil
}

func malformed(field string) error {
	return fmt.Errorf("%w: missing or invalid %s", ErrMalformedSource, field)
}

func parseGroup(msg *hl7v2.Message) (hl7v2.ORC, hl7v2.OBR, error) {
	var common hl7v2.ORC
	var order hl7v2.OBR
	if seg, ok := msg.Segment("PID"); ok {
		if _, err := hl7v2.ParsePID(seg); err != nil {
			return common, order, malformed("PID-7")
		}
	}
	if seg, ok := msg.Segment("ORC"); ok {
		var err error
		common, err = hl7v2.ParseORC(seg)
		if err != nil {
			return common, order, malformed("ORC-9")
		}
	}
	seg, ok := msg.Segment("OBR")
	if !ok {
		return common, order, malformed("OBR")
	}
	order, err := hl7v2.ParseOBR(seg)
	if err != nil {
		return common, order, malformed("OBR-7")
	}
	return common, order, nil
}

func diagnosticReports[D, O any](msg *hl7v2.Message, cfg config,
	mapGroup func(*hl7v2.Message, hl7v2.ResultGroup, config, *Report, int) (*D, []*O, *Report, error),
) ([]DiagnosticReportResult[D, O], error) {
	views, err := groupViews(msg, true)
	if err != nil {
		return nil, err
	}
	out := make([]DiagnosticReportResult[D, O], len(views))
	var failures []error
	for i := range views {
		view := &views[i]
		r := &out[i]
		r.Group, r.Report = i+1, &Report{}
		_, order, err := parseGroup(view)
		if err == nil {
			group := hl7v2.ResultGroup{Order: order, Observations: view.AllOBX()}
			r.DiagnosticReport, r.Observations, _, err = mapGroup(view, group, cfg, r.Report, r.Group)
		}
		if err != nil {
			r.DiagnosticReport, r.Observations = nil, nil
			r.Err = fmt.Errorf("ORU group %d: %w", r.Group, err)
			failures = append(failures, r.Err)
		}
	}
	return out, errors.Join(failures...)
}

func serviceRequests[S any](msg *hl7v2.Message, cfg config, hasSubject bool,
	mapGroup func(*hl7v2.Message, hl7v2.OrderGroup, config, *Report, bool) (*S, *Report, error),
) ([]ServiceRequestResult[S], error) {
	views, err := groupViews(msg, false)
	if err != nil {
		return nil, err
	}
	out := make([]ServiceRequestResult[S], len(views))
	var failures []error
	for i := range views {
		view := &views[i]
		r := &out[i]
		r.Group, r.Report = i+1, &Report{}
		common, order, err := parseGroup(view)
		if err == nil && !hasSubject {
			if pid, ok := view.PID(); !ok || pid.PatientID.ID == "" {
				err = malformed("PID-3 for ServiceRequest.subject")
			}
		}
		if err == nil {
			group := hl7v2.OrderGroup{Common: common, Requests: []hl7v2.OBR{order}}
			r.ServiceRequest, _, err = mapGroup(view, group, cfg, r.Report, true)
		}
		if err != nil {
			r.ServiceRequest = nil
			r.Err = fmt.Errorf("order group %d: %w", r.Group, err)
			failures = append(failures, r.Err)
		}
	}
	return out, errors.Join(failures...)
}

type orderID struct{ value, system, role string }

// Read the first repetition and subcomponent before charset-aware unescaping.
func rawOrderComponent(msg *hl7v2.Message, segment string, field, component int) string {
	seg, ok := msg.Segment(segment)
	if !ok || field >= len(seg.Fields) || len(seg.Fields[field].Repetitions) == 0 {
		return ""
	}
	parts := seg.Fields[field].Repetitions[0].Components
	if component > len(parts) || len(parts[component-1].Subcomponents) == 0 {
		return ""
	}
	return parts[component-1].Subcomponents[0]
}

func orderIDs(msg *hl7v2.Message) []orderID {
	// Match Message.Get's permissive escape handling for FHIR conversions.
	ids, _ := decodedOrderIDs(msg, func(raw string) (string, bool) {
		value, _ := hl7v2.Unescape(raw, msg.Enc)
		return value, true
	})
	return ids
}

// Prefer the OBR's pair-specific EI. Fall back to the common order only
// when the OBR lacks a value, never mixing EI components.
func decodedOrderIDs(msg *hl7v2.Message, decode func(string) (string, bool)) ([]orderID, error) {
	var ids []orderID
	for i, role := range []string{"PLAC", "FILL"} {
		for _, segment := range []string{"OBR", "ORC"} {
			value, ok := decode(rawOrderComponent(msg, segment, i+2, 1))
			if !ok {
				return nil, malformed("order identifier encoding")
			}
			if value == "" {
				continue
			}
			// Only FHIR emits the authority. MWL uses its presence to report loss.
			authority := func(n int) string {
				text, _ := hl7v2.Unescape(rawOrderComponent(msg, segment, i+2, n), msg.Enc)
				return text
			}
			system := firstNonEmpty(authority(3), authority(2))
			ids = append(ids, orderID{value, system, role})
			break
		}
	}
	return ids, nil
}

func resultStatus(code, target string, report *Report) string {
	switch code {
	case "F":
		return "final"
	case "P":
		return "preliminary"
	case "C":
		return "corrected"
	case "X":
		return "cancelled"
	case "W":
		if target == "Observation.status" {
			return "entered-in-error"
		}
	}
	report.defaulted(target, "unknown", "missing or unmapped result status")
	return "unknown"
}
