package dicom

import (
	"errors"
	"testing"
)

func TestNativeCodecsRegistered(t *testing.T) {
	// The pure-Go pipeline always has the native (uncompressed) codecs available,
	// regardless of build tag.
	for _, ts := range []TransferSyntax{
		ImplicitVRLittleEndian,
		ExplicitVRLittleEndian,
		ExplicitVRBigEndian,
		DeflatedExplicitVRLittleEndian,
	} {
		if _, ok := lookupCodec(ts); !ok {
			t.Errorf("no codec registered for %s (%s)", ts.Name(), ts)
		}
	}
}

func TestRegisteredCodecs(t *testing.T) {
	got := RegisteredCodecs()
	if len(got) != len(defaultCodecs.byTS) {
		t.Fatalf("RegisteredCodecs returned %d codecs, want %d", len(got), len(defaultCodecs.byTS))
	}
	for i, capability := range got {
		ts := capability.TransferSyntax
		if i > 0 && got[i-1].TransferSyntax >= ts {
			t.Errorf("transfer syntax UIDs are not strictly ordered: %s, %s", got[i-1].TransferSyntax, ts)
		}
		codec, ok := lookupCodec(ts)
		if !ok {
			t.Errorf("reported codec for unregistered transfer syntax %s", ts)
			continue
		}
		if want := codec.CanEncode(); capability.CanEncode != want {
			t.Errorf("CanEncode for %s = %t, want %t", ts, capability.CanEncode, want)
		}
	}
}

func TestCodecUnavailableErrorWrapsSentinelAndNamesSyntax(t *testing.T) {
	const jpeg2000Lossless TransferSyntax = "1.2.840.10008.1.2.4.90"
	err := newCodecUnavailable(jpeg2000Lossless)

	if !errors.Is(err, ErrCodecUnavailable) {
		t.Errorf("error %v does not match ErrCodecUnavailable sentinel", err)
	}
	if !contains(err.Error(), string(jpeg2000Lossless)) {
		t.Errorf("error %q should name the transfer syntax %s", err.Error(), jpeg2000Lossless)
	}
}

func TestEncodeUnsupportedErrorWrapsSentinelAndNamesSyntax(t *testing.T) {
	const jpegBaseline TransferSyntax = "1.2.840.10008.1.2.4.50"
	err := newEncodeUnsupported(jpegBaseline)

	if !errors.Is(err, ErrEncodeUnsupported) {
		t.Errorf("error %v does not match ErrEncodeUnsupported sentinel", err)
	}
	if !contains(err.Error(), string(jpegBaseline)) {
		t.Errorf("error %q should name the transfer syntax %s", err.Error(), jpegBaseline)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
