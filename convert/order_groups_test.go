package convert

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/codeninja55/go-radx/hl7v2"
)

func groupMessage(t *testing.T, kind, segments string) *hl7v2.Message {
	t.Helper()
	msg, err := hl7v2.Parse([]byte("MSH|^~\\&|LAB|TEST|RAD|TEST|20261001||" + kind + "|ZZZSECRET|P|2.5\r" + segments))
	if err != nil {
		t.Fatal(err)
	}
	return msg
}

func checkGroupError(t *testing.T, err, local error, report *Report, field string) {
	t.Helper()
	if err == nil || local == nil || !errors.Is(err, local) || !strings.Contains(local.Error(), "group 2") ||
		!strings.Contains(local.Error(), field) {
		t.Fatalf("expected group 2 %s error, got %v / %v", field, err, local)
	}
	if strings.Contains(fmt.Sprintf("%v %v %+v", err, local, report), "ZZZSECRET") {
		t.Fatal("raw source data in diagnostics")
	}
}

func TestORUGroups(t *testing.T) {
	first := "PID|||PAT-A\rPV1|1|O" + strings.Repeat("|", 17) + "VISIT-A\rORC|NW||FILL-A\rOBR|1|PLAC-A^LAB||AAA" + strings.Repeat("|", 21) + "P\rOBX|1|ST|CODE-A||VALUE-A||||||P\r"
	last := "PID|||PAT-B\rOBR|1|PLAC-B|FILL-B|BBB\rOBX|1|ST|CODE-B||VALUE-B\r"
	for _, tc := range []struct {
		name, middle, field string
		strict              bool
	}{
		{"single", "", "", false},
		{"multiple", "", "", false},
		{"bad timestamp", "OBR|2|ZZZSECRET||BAD|||ZZZSECRET\rOBX|1|ST|BAD||ZZZSECRET\r", "OBR-7", false},
		{"missing code", "OBR|2|ZZZSECRET\rOBX|1|ST|BAD||ZZZSECRET\r", "OBR-4", false},
		{"strict loss", "OBR|2|||BAD\rOBX|1|NM|BAD||ZZZSECRET\r", "OBX-5", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, count := first, 1
			if tc.name != "single" {
				body += tc.middle + last
				count++
			}
			if tc.middle != "" {
				count++
			}
			msg := groupMessage(t, "ORU^R01", body)
			var opts []Option
			if tc.strict {
				opts = append(opts, WithStrictLoss())
			}
			a, err4 := ORUToDiagnosticReportsR4(msg, opts...)
			b, err5 := ORUToDiagnosticReportsR5(msg, opts...)
			if len(a) != count || len(b) != count {
				t.Fatalf("want %d groups, got %d / %d: %v / %v", count, len(a), len(b), err4, err5)
			}
			if tc.middle != "" {
				checkGroupError(t, err4, a[1].Err, a[1].Report, tc.field)
				checkGroupError(t, err5, b[1].Err, b[1].Report, tc.field)
				if a[1].DiagnosticReport != nil || b[1].DiagnosticReport != nil || len(a[1].Observations)+len(b[1].Observations) != 0 {
					t.Fatal("failed group emitted resources")
				}
				for _, err := range []error{err4, err5} {
					if _, ok := errors.AsType[*LossError](err); ok != tc.strict || errors.Is(err, ErrMalformedSource) == tc.strict {
						t.Fatalf("wrong error type: %v", err)
					}
				}
			} else if err4 != nil || err5 != nil {
				t.Fatalf("%v / %v", err4, err5)
			}
			seen := map[string]bool{}
			for i := range a {
				if i == 1 && tc.middle != "" {
					continue
				}
				if a[i].Group != i+1 || b[i].Group != i+1 || a[i].Err != nil || b[i].Err != nil || len(a[i].Observations) != 1 || len(b[i].Observations) != 1 {
					t.Fatalf("bad result group %d", i+1)
				}
				dr4, dr5 := a[i].DiagnosticReport, b[i].DiagnosticReport
				o4, o5 := a[i].Observations[0], b[i].Observations[0]
				id := *o4.ID
				if id == "" || seen[id] || *o5.ID != id || len(dr4.Result) != 1 || len(dr5.Result) != 1 || *dr4.Result[0].Reference != "urn:uuid:"+id || *dr5.Result[0].Reference != "urn:uuid:"+id {
					t.Fatal("invalid or reused result link")
				}
				seen[id] = true
				suffix, status := "A", "preliminary"
				if i > 0 {
					suffix, status = "B", "unknown"
				}
				if string(*dr4.Status) != status || string(*dr5.Status) != status || string(*o4.Status) != status || string(*o5.Status) != status {
					t.Fatal("incorrect result statuses")
				}
				if i == 0 && (*dr4.Identifier[0].System != "LAB" || *dr5.Identifier[0].System != "LAB") {
					t.Fatal("missing placer namespace")
				}
				if *o4.Subject.Identifier.Value != "PAT-"+suffix || *o5.Subject.Identifier.Value != "PAT-"+suffix {
					t.Fatal("observation subject mismatch")
				}
				if i == 0 {
					if *o4.Encounter.Identifier.Value != "VISIT-A" || *o5.Encounter.Identifier.Value != "VISIT-A" {
						t.Fatal("missing visit")
					}
				} else if dr4.Encounter != nil || dr5.Encounter != nil || o4.Encounter != nil || o5.Encounter != nil {
					t.Fatal("visit crossed PID boundary")
				}
				for _, result := range []any{a[i], b[i]} {
					checkGroupData(t, result, suffix, []string{"PLAC-", "FILL-", "PAT-", "CODE-", "VALUE-"})
				}
			}
		})
	}
}

func checkGroupData(t *testing.T, result any, suffix string, fields []string) {
	t.Helper()
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	other := "A"
	if suffix == "A" {
		other = "B"
	}
	for _, field := range fields {
		if !strings.Contains(string(data), field+suffix) || strings.Contains(string(data), field+other) || strings.Contains(string(data), "ZZZSECRET") {
			t.Errorf("wrong group for %s%s", field, suffix)
		}
	}
}

func TestOrderPairsAndMissingValues(t *testing.T) {
	msg := groupMessage(t, "OMG^O19", "PID|||PAT\rORC|ZZZSECRET|COMMON\rOBR|1|FIRST^NS||XR\rOBR|2|||CT\r")
	a, err4 := ORMToServiceRequestsR4(msg)
	b, err5 := ORMToServiceRequestsR5(msg)
	if len(a) != 2 || len(b) != 2 || err4 != nil || err5 != nil {
		t.Fatalf("expected two pairs: %v / %v", err4, err5)
	}
	for i, id := range []string{"FIRST", "COMMON"} {
		x, y := a[i].ServiceRequest, b[i].ServiceRequest
		if len(x.Identifier) != 1 || len(y.Identifier) != 1 || *x.Identifier[0].Value != id || *y.Identifier[0].Value != id ||
			*x.Status != "unknown" || *y.Status != "unknown" || *x.Intent != "order" || *y.Intent != "order" || x.Priority != nil || y.Priority != nil {
			t.Fatalf("bad pair %d", i+1)
		}
		if len(a[i].Report.Defaulted) != 2 || len(b[i].Report.Defaulted) != 2 || strings.Contains(fmt.Sprint(a[i].Report, b[i].Report), "ZZZSECRET") {
			t.Fatal("incorrect default diagnostics")
		}
	}
	if _, _, err := ORMToServiceRequestR4(msg, WithStrictLoss()); err == nil {
		t.Fatal("single R4 request did not report extra OBR")
	}
	if _, _, err := ORMToServiceRequestR5(msg, WithStrictLoss()); err == nil {
		t.Fatal("single R5 request did not report extra OBR")
	}

	msg = groupMessage(t, "ORM^O01", "ORC|NW\rOBR|1|||XR\r")
	a, err4 = ORMToServiceRequestsR4(msg)
	b, err5 = ORMToServiceRequestsR5(msg)
	if !errors.Is(err4, ErrMalformedSource) || !errors.Is(err5, ErrMalformedSource) || a[0].ServiceRequest != nil || b[0].ServiceRequest != nil {
		t.Fatal("missing required subject")
	}
}

func TestGroupBoundaries(t *testing.T) {
	for _, msg := range []*hl7v2.Message{nil, groupMessage(t, "ORU^R01", "OBX|1|ST|ZZZSECRET\rOBR|1|||A\r"), groupMessage(t, "ORU^ZZZSECRET", "OBR|1|||A\r"), groupMessage(t, "ORM^O01", "OBR|1|||A\rORC|NW\rOBR|2|||B\r")} {
		a, e1 := ORUToDiagnosticReportsR4(msg)
		b, e2 := ORUToDiagnosticReportsR5(msg)
		c, e3 := ORMToServiceRequestsR4(msg)
		d, e4 := ORMToServiceRequestsR5(msg)
		if a != nil || b != nil || c != nil || d != nil {
			t.Fatal("ambiguous or unsupported message produced results")
		}
		for _, err := range []error{e1, e2, e3, e4} {
			if err == nil || strings.Contains(err.Error(), "ZZZSECRET") {
				t.Fatalf("bad message error: %v", err)
			}
		}
	}
}

func TestResultGroupRows(t *testing.T) {
	msg := groupMessage(t, "ORU^R01", "OBR|1|||A\rOBX|1|ST|X||ONE\rOBX|2|ST|Y||TWO\rOBR|2|||B\rOBX|1|ST|X||THREE\r")
	a, err4 := ORUToDiagnosticReportsR4(msg)
	b, err5 := ORUToDiagnosticReportsR5(msg)
	if err4 != nil || err5 != nil || len(a) != 2 || len(b) != 2 {
		t.Fatalf("%v / %v", err4, err5)
	}
	for i, n := range []int{2, 1} {
		x, y := a[i].DiagnosticReport, b[i].DiagnosticReport
		if len(x.Result) != n || len(y.Result) != n || len(a[i].Observations) != n || len(b[i].Observations) != n || x.Subject != nil || y.Subject != nil || len(x.Identifier)+len(y.Identifier) != 0 {
			t.Fatal("leaked rows or fabricated identity")
		}
		for j := range n {
			if *x.Result[j].Reference != "urn:uuid:"+*a[i].Observations[j].ID || *y.Result[j].Reference != "urn:uuid:"+*b[i].Observations[j].ID {
				t.Fatal("row linked to the wrong observation")
			}
		}
	}
	if _, _, _, err := ORUToDiagnosticReportR4(msg, WithStrictLoss()); err == nil {
		t.Fatal("single R4 report did not report extra OBR")
	}
	if _, _, _, err := ORUToDiagnosticReportR5(msg, WithStrictLoss()); err == nil {
		t.Fatal("single R5 report did not report extra OBR")
	}
}

func TestORMGroups(t *testing.T) {
	first := "PID|||PAT-A\rPV1|1|O" + strings.Repeat("|", 17) + "VISIT-A\rORC|NW|PLAC-A|FILL-A||||^^^^^S|||||PROV-A\rOBR|1|||CODE-A||20261101" + strings.Repeat("|", 25) + "WHY-A\r"
	last := "PID|||PAT-B\rORC|CA|PLAC-B|FILL-B\rOBR|1|||CODE-B\r"
	for _, tc := range []struct{ name, middle, field string }{
		{"single", "", ""},
		{"multiple", "", ""},
		{"bad order", "ORC|NW|ZZZSECRET|||||||ZZZSECRET\rOBR|1|||ZZZSECRET\r", "ORC-9"},
		{"bad patient", "PID|||ZZZSECRET||||ZZZSECRET\rORC|NW\rOBR|1|||ZZZSECRET\r", "PID-7"},
		{"bad request", "ORC|NW|ZZZSECRET\rOBR|1|||ZZZSECRET|||ZZZSECRET\r", "OBR-7"},
		{"no request", "ORC|NW|ZZZSECRET\r", "OBR"},
		{"strict loss", "ORC|NW|ZZZSECRET|||||^^^^^ZZZSECRET\rOBR|1|||ZZZSECRET\r", "ORC-7"},
		{"bad occurrence", "ORC|NW\rOBR|1|||TEST||ZZZSECRET\r", "OBR-6"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, count := first, 1
			if tc.name != "single" {
				body += tc.middle + last
				count++
			}
			if tc.middle != "" {
				count++
			}
			msg := groupMessage(t, "ORM^O01", body)
			a, err4 := ORMToServiceRequestsR4(msg, WithStrictLoss())
			b, err5 := ORMToServiceRequestsR5(msg, WithStrictLoss())
			if len(a) != count || len(b) != count {
				t.Fatalf("want %d groups, got %d / %d: %v / %v", count, len(a), len(b), err4, err5)
			}
			if tc.middle != "" {
				checkGroupError(t, err4, a[1].Err, a[1].Report, tc.field)
				checkGroupError(t, err5, b[1].Err, b[1].Report, tc.field)
				if a[1].ServiceRequest != nil || b[1].ServiceRequest != nil {
					t.Fatal("failed group emitted a request")
				}
			} else if err4 != nil || err5 != nil {
				t.Fatalf("%v / %v", err4, err5)
			}
			for i := range a {
				if i == 1 && tc.middle != "" {
					continue
				}
				if a[i].Group != i+1 || b[i].Group != i+1 || a[i].Err != nil || b[i].Err != nil {
					t.Fatalf("bad request group %d", i+1)
				}
				sr4, sr5 := a[i].ServiceRequest, b[i].ServiceRequest
				suffix := "A"
				if i == 0 {
					for _, result := range []any{sr4, sr5} {
						checkGroupData(t, result, suffix, []string{"VISIT-", "PROV-", "WHY-"})
					}
					if *sr4.Priority != "stat" || *sr5.Priority != "stat" || len(sr4.ReasonCode) != 1 || len(sr5.Reason) != 1 {
						t.Fatal("missing first order fields")
					}
				} else {
					suffix = "B"
					if sr4.Priority != nil || sr5.Priority != nil || sr4.Encounter != nil || sr5.Encounter != nil || sr4.Requester != nil || sr5.Requester != nil || len(sr4.ReasonCode)+len(sr5.Reason) != 0 || *sr4.Status != "revoked" || *sr5.Status != "revoked" {
						t.Fatal("order context leaked")
					}
				}
				for _, result := range []any{sr4, sr5} {
					checkGroupData(t, result, suffix, []string{"PLAC-", "FILL-", "PAT-", "CODE-"})
				}
			}
		})
	}
}
