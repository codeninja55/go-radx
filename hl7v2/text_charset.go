package hl7v2

import (
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/ianaindex"
)

const undecodableHexText = "hex escape bytes cannot be decoded in the message character set"

// UnescapeText decodes HL7 text escapes, interpreting hex bytes with WithCharset
// or the primary character set in MSH-18. With neither, it accepts UTF-8 bytes.
// BIG-5 and GB 18030-2000 require WithCharset because legacy mappings vary.
// The bool is false if any hex bytes could not be decoded and were left escaped.
func (m *Message) UnescapeText(value string) (string, bool) {
	charset := m.charset
	var name string
	var needsDecoder bool
	if charset == nil {
		if msh, ok := m.Segment("MSH"); ok {
			name = strings.ToUpper(strings.TrimSpace(msh.field(18).raw()))
			needsDecoder = name == "BIG-5" || name == "GB 18030-2000"
			if !needsDecoder {
				charset = declaredTextCharset(name)
			}
		}
	}
	text, notes := unescape(value, m.Enc, escapeConfig{}, func(raw string) (string, bool) {
		if charset != nil {
			decoded, err := charset.NewDecoder().Bytes([]byte(raw))
			// Some decoders replace invalid input without reporting an error.
			return string(decoded), err == nil && utf8.Valid(decoded) && !strings.ContainsRune(string(decoded), utf8.RuneError)
		}
		if needsDecoder {
			return "", false
		}
		if name == "" || name == "UNICODE UTF-8" || name == "UTF-8" {
			return raw, utf8.ValidString(raw)
		}
		for i := range len(raw) {
			if raw[i] >= utf8.RuneSelf {
				return "", false
			}
		}
		return raw, true
	})
	for _, note := range notes {
		if note.Reason == undecodableHexText {
			return text, false
		}
	}
	return text, true
}

func declaredTextCharset(name string) encoding.Encoding {
	switch name {
	case "", "ASCII", "US-ASCII", "UNICODE UTF-8", "UTF-8":
		return nil
	}
	if suffix, ok := strings.CutPrefix(name, "8859/"); ok {
		name = "ISO-8859-" + suffix
	}
	charset, _ := ianaindex.MIME.Encoding(name)
	return charset
}
