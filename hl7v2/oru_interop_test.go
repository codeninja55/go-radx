//go:build interop

package hl7v2_test

import (
	"os"
	"testing"
	"time"

	"github.com/codeninja55/go-radx/convert"
	"github.com/codeninja55/go-radx/fhir/r5"
	"github.com/codeninja55/go-radx/hl7v2"
)

func TestInteropMLLPPeerParsesConvertedORU(t *testing.T) {
	const controlID = "COR163-SYNTHETIC"
	input := "MSH|^~\\&|LIS|LAB|EHR|HOSP|||ORU^R01|ORIGINAL|P|2.5.1\r" +
		"OBR|1|||24331-1^Lipid panel^LN\r" +
		"OBX|1|ST|8251-1^Narrative^LN||Synthetic result||||||F\r"
	original, err := hl7v2.Parse([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	dr, observations, _, err := convert.ORUToDiagnosticReportR5(original)
	if err != nil {
		t.Fatal(err)
	}
	id := "SYNTHETIC-PATIENT"
	name := "Synthetic"
	patient := &r5.Patient{Identifier: []r5.Identifier{{Value: &id}}, Name: []r5.HumanName{{Family: &name}}}
	header, _ := original.MSH()
	header.ControlID = controlID
	msg, _, err := convert.DiagnosticReportToORUR5(dr, observations, patient, nil, convert.WithORUHeader(header))
	if err != nil {
		t.Fatal(err)
	}

	client, err := hl7v2.NewClient(os.Getenv("RADX_HL7_MLLP_PEER"), hl7v2.WithClientReadTimeout(10*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ack, err := client.Send(t.Context(), msg)
	if err != nil {
		t.Fatal(err)
	}
	view, ok := hl7v2.AsACK(ack)
	if !ok {
		t.Fatal("python-hl7 did not return an ACK")
	}
	msa, ok := view.MSA()
	if !ok || msa.AckCode != hl7v2.AckAccept || msa.ControlID != controlID {
		t.Fatalf("MSA = %+v, present = %v; want accept for the converted ORU", msa, ok)
	}
}
