package pdftext

import "testing"

// The engine drops a character that it cannot decode, so a PDF fixture cannot make
// it return a control character or U+FFFD. These cases test the function that
// guards the page text against an engine that does.
func TestCleanText(t *testing.T) {
	tests := []struct {
		name  string
		in    string
		want  string
		count int
	}{
		{"plain text", "Findings: none.\n\tIndented.", "Findings: none.\n\tIndented.", 0},
		{"control character", "Find\x03ings", "Findings", 1},
		{"U+FFFD from the engine", "Find�ings", "Find�ings", 1},
		{"CR LF and a lone CR", "one\r\ntwo\rthree", "one\ntwo\nthree", 0},
		{"form feed and a C1 control", "a\fb\u0085c", "abc", 2},
		{"bytes that are not UTF-8", "a\xffb", "a�b", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, count := cleanText(tt.in)
			if got != tt.want || count != tt.count {
				t.Errorf("cleanText(%q) = %q, %d, want %q, %d", tt.in, got, count, tt.want, tt.count)
			}
		})
	}
}
