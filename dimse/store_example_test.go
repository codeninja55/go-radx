package dimse_test

import (
	"context"
	"log"
	"time"

	"github.com/codeninja55/go-radx/dicom"
	"github.com/codeninja55/go-radx/dimse"
)

func ExampleAssociation_Store_compressed() {
	file, err := dicom.ReadFile("CT-compressed.dcm")
	if err != nil {
		log.Print(err)
		return
	}
	sopClass, ok := file.DataSet.GetString(dicom.TagSOPClassUID)
	if !ok || sopClass == "" {
		log.Print("data set has no SOP Class UID (0008,0016)")
		return
	}
	syntax := file.Meta.TransferSyntaxUID
	contexts, err := dimse.AddDedicatedContexts(dimse.StorageContexts(), dimse.StorageSyntax{
		SOPClass:       dicom.SOPClassUID(sopClass),
		TransferSyntax: syntax,
	})
	if err != nil {
		log.Print(err)
		return
	}

	ae, err := dimse.NewAE("RADX-SCU")
	if err != nil {
		log.Print(err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	assoc, err := ae.Associate(ctx, "127.0.0.1:11112", "PACS", contexts)
	if err != nil {
		log.Print(err)
		return
	}
	defer func() {
		if err := assoc.Release(ctx); err != nil {
			log.Print(err)
		}
	}()

	status, err := assoc.Store(ctx, file.DataSet, dimse.WithStoreTransferSyntax(syntax))
	if err != nil {
		log.Print(err)
		return
	}
	log.Print(status)
}
