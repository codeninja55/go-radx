package dimse

import (
	"testing"

	"github.com/codeninja55/go-radx/dicom"
)

func TestAssociationNoAcceptedContextErrorText(t *testing.T) {
	const (
		sopClass   dicom.SOPClassUID = "1.2.840.10008.5.1.4.1.1.4"
		syntax                       = dicom.JPEG2000Lossless
		prefix                       = "dimse: association no accepted presentation context"
		sopText                      = "SOP Class " + string(sopClass)
		syntaxText                   = "transfer syntax " + string(syntax)
	)
	tests := []struct {
		name     string
		sopClass dicom.SOPClassUID
		syntax   dicom.TransferSyntax
		want     string
	}{
		{"both fields", sopClass, syntax, prefix + ": " + sopText + ", " + syntaxText},
		{"SOP Class only", sopClass, "", prefix + ": " + sopText},
		{"transfer syntax only", "", syntax, prefix + ": " + syntaxText},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := &AssociationError{
				Kind:           AssociationNoAcceptedContext,
				SOPClassUID:    tt.sopClass,
				TransferSyntax: tt.syntax,
			}
			if got := err.Error(); got != tt.want {
				t.Errorf("Error() = %q, want %q", got, tt.want)
			}
		})
	}
}
