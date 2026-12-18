package hl7v2

// TXA carries document metadata for an MDM notification.
type TXA struct {
	SetID             string // TXA-1
	DocumentType      string // TXA-2
	Presentation      string // TXA-3
	ActivityDateTime  DTM    // TXA-4
	TranscriptionTime DTM    // TXA-7
	DocumentNumber    string // TXA-12.1
	NamespaceID       string // TXA-12.2
	CompletionStatus  string // TXA-17
}

// Segment renders the document number and its namespace as an EI composite.
func (t TXA) Segment(enc EncodingCharacters) Segment {
	fields := newFields("TXA", 17)
	fields[1] = escapedLeaf(t.SetID, enc)
	fields[2] = escapedLeaf(t.DocumentType, enc)
	fields[3] = escapedLeaf(t.Presentation, enc)
	fields[4] = escapedLeaf(t.ActivityDateTime.String(), enc)
	fields[7] = escapedLeaf(t.TranscriptionTime.String(), enc)
	fields[12] = escapedRepetitionField(componentsToRepetition([][]string{{t.DocumentNumber}, {t.NamespaceID}}), enc)
	fields[17] = escapedLeaf(t.CompletionStatus, enc)
	return Segment{Fields: fields, term: "\r"}
}
