package dicom

import "encoding/binary"

// EncapsulatedLengthState tells if the bytes of an EncapsulatedDocument are exactly
// the original document.
type EncapsulatedLengthState int

const (
	// EncapsulatedLengthMatches means Encapsulated Document Length (0042,0015)
	// verifies, so the bytes are exactly the document.
	EncapsulatedLengthMatches EncapsulatedLengthState = iota + 1
	// EncapsulatedLengthAbsent means Encapsulated Document Length is absent or has
	// no value. The bytes are the value as stored, and the last byte can be a pad
	// byte.
	EncapsulatedLengthAbsent
	// EncapsulatedLengthDisagrees means Encapsulated Document Length is present and
	// does not verify. The bytes are the value as stored.
	EncapsulatedLengthDisagrees
)

func (s EncapsulatedLengthState) String() string {
	switch s {
	case EncapsulatedLengthMatches:
		return "matches"
	case EncapsulatedLengthAbsent:
		return "absent"
	case EncapsulatedLengthDisagrees:
		return "disagrees"
	default:
		return "unknown"
	}
}

// EncapsulatedDocument is the document of an Encapsulated Document instance, for
// example an Encapsulated PDF.
type EncapsulatedDocument struct {
	// Bytes is a copy of the document. A change to it does not change the data set.
	Bytes []byte
	// MIMEType is the value of MIME Type of Encapsulated Document (0042,0012), or
	// empty when the data set has none. It is not checked against Bytes.
	MIMEType string
	// Length tells if Bytes is exactly the document.
	Length EncapsulatedLengthState
}

// EncapsulatedDocument returns the document in Encapsulated Document (0042,0011).
//
// The value has VR OB, so a writer pads a document of odd length with one NULL byte
// (PS3.5 6.2). Encapsulated Document Length (0042,0015) gives the length of the
// document, but it is Type 3 (PS3.3 C.24.2). The method removes the pad byte only
// when that element proves it: the stored length is even, the element equals the
// stored length less one, and the last stored byte is NULL. In every other case the
// bytes are the value as stored, and the Length field tells the caller why.
//
// The method returns a *ValueError when Encapsulated Document is absent, when its
// value cannot be loaded, and when its value is not a byte value. A value of
// undefined length is read as a sequence, so it is not a byte value. The method
// copies the document once and does not change the data set.
func (ds *DataSet) EncapsulatedDocument() (*EncapsulatedDocument, error) {
	e, ok := ds.Get(TagEncapsulatedDocument)
	if !ok {
		return nil, encapsulatedDocumentError("element is absent", nil)
	}
	value := e.Value
	if deferred, isDeferred := value.(*DeferredValue); isDeferred {
		loaded, err := deferred.Load()
		if err != nil {
			return nil, encapsulatedDocumentError("value cannot be loaded", err)
		}
		value = loaded
	}
	byteValue, ok := value.(*Bytes)
	if !ok {
		return nil, encapsulatedDocumentError("value is not a byte value", nil)
	}

	doc := &EncapsulatedDocument{Bytes: byteValue.Bytes()}
	doc.MIMEType, _ = ds.GetString(TagMIMETypeOfEncapsulatedDocument)
	stored := len(doc.Bytes)
	length, state := ds.encapsulatedDocumentLength()
	doc.Length = state
	if state != EncapsulatedLengthMatches {
		return doc, nil
	}
	switch {
	case length == int64(stored):
	case stored > 0 && stored%2 == 0 && length == int64(stored)-1 && doc.Bytes[stored-1] == 0x00:
		doc.Bytes = doc.Bytes[:stored-1]
	default:
		doc.Length = EncapsulatedLengthDisagrees
	}
	return doc, nil
}

// encapsulatedDocumentLength reads Encapsulated Document Length. The state is
// "matches" when the element holds one integer, which the caller then verifies
// against the stored length. GetInt is not used: it returns the first of several
// values and reads a failed load as absent.
func (ds *DataSet) encapsulatedDocumentLength() (int64, EncapsulatedLengthState) {
	e, ok := ds.Get(TagEncapsulatedDocumentLength)
	if !ok || e.Value == nil {
		return 0, EncapsulatedLengthAbsent
	}
	value := e.Value
	if deferred, isDeferred := value.(*DeferredValue); isDeferred {
		loaded, err := deferred.Load()
		if err != nil {
			return 0, EncapsulatedLengthDisagrees
		}
		value = loaded
	}
	if value.EncodedLen(binary.LittleEndian) == 0 {
		return 0, EncapsulatedLengthAbsent
	}
	ints, ok := value.(*Ints)
	if !ok {
		return 0, EncapsulatedLengthDisagrees
	}
	vals := ints.Ints()
	if len(vals) != 1 {
		return 0, EncapsulatedLengthDisagrees
	}
	return vals[0], EncapsulatedLengthMatches
}

func encapsulatedDocumentError(msg string, cause error) error {
	return &ValueError{Tag: TagEncapsulatedDocument, VR: VROB, Msg: msg, Err: cause}
}
