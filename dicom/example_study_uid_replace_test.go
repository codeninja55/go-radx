package dicom_test

import (
	"fmt"
	"time"

	"github.com/codeninja55/go-radx/dicom"
)

func ExampleDataSet_ReplaceStudyInstanceUID() {
	ds := dicom.NewDataSet()
	ds.SetString(dicom.TagStudyInstanceUID, "1.2.826.0.1.3680043.8.498.1")

	// A nested study reference that holds the same value.
	request := dicom.NewDataSet()
	request.SetString(dicom.TagStudyInstanceUID, "1.2.826.0.1.3680043.8.498.1")
	ds.Set(dicom.Element{
		Tag:   dicom.TagRequestAttributesSequence,
		VR:    dicom.VRSQ,
		Value: dicom.NewSequenceValue(dicom.NewSequence(request)),
	})

	previous, err := ds.ReplaceStudyInstanceUID("2.25.329800735698586629295641978511506172918")
	if err != nil {
		fmt.Println(err)
		return
	}
	err = ds.AppendOriginalAttributes(dicom.OriginalAttributes{
		ModifiedAt:      time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC),
		ModifyingSystem: "MY_GATEWAY",
		Reason:          dicom.ReasonCoerce,
		Previous:        previous,
	})
	if err != nil {
		fmt.Println(err)
		return
	}

	top, _ := ds.GetString(dicom.TagStudyInstanceUID)
	recorded, _ := previous.GetString(dicom.TagStudyInstanceUID)
	fmt.Println("top level:", top)
	fmt.Println("nested:   ", nestedStudyUID(ds))
	fmt.Println("recorded: ", recorded)
	// Output:
	// top level: 2.25.329800735698586629295641978511506172918
	// nested:    1.2.826.0.1.3680043.8.498.1
	// recorded:  1.2.826.0.1.3680043.8.498.1
}

func nestedStudyUID(ds *dicom.DataSet) string {
	seq, _ := ds.GetSequence(dicom.TagRequestAttributesSequence)
	for item := range seq.Items() {
		uid, _ := item.DataSet.GetString(dicom.TagStudyInstanceUID)
		return uid
	}
	return ""
}
