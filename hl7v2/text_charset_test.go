package hl7v2

import (
	"testing"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
)

func TestHexTextUsesWireByteOrder(t *testing.T) {
	wire, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().Bytes([]byte("MSH|^~\\&|||||||||||2.5.1\r"))
	if err != nil {
		t.Fatal(err)
	}
	for _, policy := range []unicode.BOMPolicy{unicode.UseBOM, unicode.ExpectBOM} {
		container, err := ParseAny(wire, WithCharset(unicode.UTF16(unicode.BigEndian, policy)))
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := container.(*Message).UnescapeText(`\XE900\`); !ok || got != "é" {
			t.Errorf("policy %v: got %q, %t; want é, true", policy, got, ok)
		}
	}
}

func TestMSH18ChineseText(t *testing.T) {
	for label, value := range map[string]string{"GB 18030-2000": `\XD6D0\`, "BIG-5": `\XA4A4\`} {
		msg, err := Parse([]byte("MSH|^~\\&|||||||||||2.5.1|||||" + label + "\r"))
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := msg.UnescapeText(value); ok || got != value {
			t.Errorf("%s: got %q, %t; want %q, false", label, got, ok, value)
		}
	}
}

func TestMSH18TextCharset(t *testing.T) {
	if charset := declaredTextCharset("8859/1"); charset == nil {
		t.Fatal("8859/1 charset did not resolve")
	}
	m, err := Parse([]byte("MSH|^~\\\\&|||||||||||2.5.1|||||8859/1\rOBX|1|ST||||\\XE9\\\r"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := m.Get("MSH-18"); err != nil || got != "8859/1" {
		t.Fatalf("MSH-18 = %q, %v; want 8859/1", got, err)
	}
	got, ok := m.UnescapeText(`\XE9\`)
	if !ok || got != "é" {
		t.Fatalf("UnescapeText = %q, %t; want é, true", got, ok)
	}
}

func TestParseAnyRetainsConfiguredTextCharset(t *testing.T) {
	wire := []byte("MSH|^~\\&|||||||||||2.5.1\rOBX|1|ST|||\\XE9\\\r")
	container, err := ParseAny(wire, WithCharset(charmap.ISO8859_1))
	if err != nil {
		t.Fatal(err)
	}
	msg, ok := container.(*Message)
	if !ok {
		t.Fatalf("ParseAny = %T, want *Message", container)
	}
	if got, ok := msg.UnescapeText(`\XE9\`); !ok || got != "é" {
		t.Fatalf("UnescapeText = %q, %t; want é, true", got, ok)
	}
}
