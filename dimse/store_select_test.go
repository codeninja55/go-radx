package dimse

import (
	"testing"

	"github.com/codeninja55/go-radx/dicom"
)

func TestStorageContextSelection(t *testing.T) {
	const sopClass dicom.SOPClassUID = "1.2.840.10008.5.1.4.1.1.4"
	const otherClass dicom.SOPClassUID = "1.2.840.10008.5.1.4.1.1.2"
	const (
		j2k = dicom.JPEG2000Lossless
		jls = dicom.JPEGLSLossless
		evr = dicom.ExplicitVRLittleEndian
		ivr = dicom.ImplicitVRLittleEndian
	)
	tests := []struct {
		name     string
		declared dicom.TransferSyntax
		pixels   bool
		syntaxes []dicom.TransferSyntax
		wantID   uint8
		wantTS   dicom.TransferSyntax
		wantOK   bool
	}{
		{"JPEG 2000 exact match", j2k, true, []dicom.TransferSyntax{evr, j2k, j2k}, 5, j2k, true},
		{"JPEG-LS exact match", jls, true, []dicom.TransferSyntax{j2k, jls}, 5, jls, true},
		{"different compressed syntax", j2k, true, []dicom.TransferSyntax{jls, evr}, 0, "", false},
		{"only encapsulated context for native pixels", "", true, []dicom.TransferSyntax{j2k}, 0, "", false},
		{"first uncompressed context", "", true, []dicom.TransferSyntax{j2k, evr, ivr}, 5, evr, true},
		{"implicit accepted for explicit declaration", evr, true, []dicom.TransferSyntax{ivr}, 3, ivr, true},
		{"uncompressed over exact without pixels", j2k, false, []dicom.TransferSyntax{j2k, evr}, 5, evr, true},
		{"only exact context without pixels", j2k, false, []dicom.TransferSyntax{j2k}, 0, "", false},
		{"uncompressed fallback without pixels", j2k, false, []dicom.TransferSyntax{evr}, 3, evr, true},
		{"no exact or fallback without pixels", j2k, false, []dicom.TransferSyntax{jls}, 0, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			candidates := []storageContext{{id: 1, sopClass: otherClass, syntax: j2k}}
			for i, syntax := range tt.syntaxes {
				candidates = append(candidates, storageContext{id: 3 + 2*uint8(i), sopClass: sopClass, syntax: syntax})
			}
			id, syntax, ok := selectStorageContext(sopClass, tt.declared, tt.pixels, candidates)
			if id != tt.wantID || syntax != tt.wantTS || ok != tt.wantOK {
				t.Errorf("selected context = (%d, %q, %t), want (%d, %q, %t)",
					id, syntax, ok, tt.wantID, tt.wantTS, tt.wantOK)
			}
		})
	}
}
