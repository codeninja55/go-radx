package dicom

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"runtime"
	"testing"
)

// hookCodec decodes as RLE Lossless under a private transfer syntax and reports each decode.
type hookCodec struct {
	onDecode func(frame int) []byte
	calls    int
}

const hookTransferSyntax TransferSyntax = "1.2.826.0.1.3680043.10.1561.1"

func (c *hookCodec) TransferSyntax() TransferSyntax { return hookTransferSyntax }
func (c *hookCodec) CanEncode() bool                { return false }
func (c *hookCodec) Encode([]byte, PixelGeometry) ([]byte, error) {
	return nil, newEncodeUnsupported(hookTransferSyntax)
}

func (c *hookCodec) Decode(frame []byte, geom PixelGeometry) ([]byte, error) {
	c.calls++
	if replaced := c.onDecode(c.calls); replaced != nil {
		return replaced, nil
	}
	return rleCodec{}.Decode(frame, geom)
}

// hookedPixelData compresses two native frames with RLE and routes their decode through codec.
func hookedPixelData(t *testing.T, codec *hookCodec) *PixelData {
	t.Helper()
	compressed, err := Transcode(twoFrameNativePixelData(t), RLELossless)
	if err != nil {
		t.Fatal(err)
	}
	compressed.Geometry.TransferSyntax = hookTransferSyntax
	RegisterCodec(codec)
	t.Cleanup(func() { delete(defaultCodecs.byTS, hookTransferSyntax) })
	return compressed
}

func TestDecompressPixelDataMatchesTranscode(t *testing.T) {
	native := twoFrameNativePixelData(t)
	compressed, err := Transcode(native, RLELossless)
	if err != nil {
		t.Fatal(err)
	}
	want, err := Transcode(compressed, ExplicitVRLittleEndian)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecompressPixelData(t.Context(), compressed, ExplicitVRLittleEndian, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got.Geometry != want.Geometry || !bytes.Equal(got.native, want.native) || got.frameLen != want.frameLen {
		t.Error("decompressed pixel data differs from the result of Transcode")
	}
}

func TestDecompressPixelDataDecodesEachFrameOnce(t *testing.T) {
	codec := &hookCodec{onDecode: func(int) []byte { return nil }}
	if _, err := DecompressPixelData(t.Context(), hookedPixelData(t, codec), ExplicitVRLittleEndian, 0); err != nil {
		t.Fatal(err)
	}
	if codec.calls != 2 {
		t.Errorf("decode calls = %d, want one for each of the two frames", codec.calls)
	}
}

func TestDecompressPixelDataStopsBetweenFrames(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	codec := &hookCodec{onDecode: func(int) []byte { cancel(); return nil }}
	_, err := DecompressPixelData(ctx, hookedPixelData(t, codec), ExplicitVRLittleEndian, 0)
	if !errors.Is(err, context.Canceled) || codec.calls != 1 {
		t.Errorf("error = %v after %d decode calls, want context.Canceled after one", err, codec.calls)
	}
}

func TestDecompressPixelDataChecksEachFrame(t *testing.T) {
	frameLength := twoFrameNativePixelData(t).Geometry.FrameLength()
	for _, tt := range []struct {
		name   string
		second int
	}{
		{"second frame too long", frameLength + 1},
		{"second frame too short", frameLength - 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			codec := &hookCodec{onDecode: func(frame int) []byte {
				if frame == 2 {
					return make([]byte, tt.second)
				}
				return nil
			}}
			_, err := DecompressPixelData(t.Context(), hookedPixelData(t, codec), ExplicitVRLittleEndian, 0)
			if !errors.Is(err, ErrDecodedFrameMismatch) {
				t.Errorf("error = %v, want ErrDecodedFrameMismatch", err)
			}
		})
	}
}

func TestDecompressPixelDataLimit(t *testing.T) {
	frameLength := int64(twoFrameNativePixelData(t).Geometry.FrameLength())
	for _, tt := range []struct {
		name  string
		limit int64
		fits  bool
	}{
		{"one frame is over the limit", frameLength - 1, false},
		{"two frames are over the limit", 2*frameLength - 1, false},
		{"two frames fit", 2 * frameLength, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			codec := &hookCodec{onDecode: func(int) []byte { return nil }}
			_, err := DecompressPixelData(t.Context(), hookedPixelData(t, codec), ExplicitVRLittleEndian, tt.limit)
			if tt.fits {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if _, ok := errors.AsType[*LimitExceededError](err); !ok || codec.calls != 0 {
				t.Errorf("error = %v after %d decode calls, want *LimitExceededError before any decode", err, codec.calls)
			}
		})
	}
}

// An RLE frame names its own segment count. A frame with 15 segments for an 8-bit image of one
// sample decodes to 15 times the frame that the Image Pixel attributes describe, so the limit on
// those attributes does not bound it.
func TestDecompressPixelDataRefusesExtraRLESegments(t *testing.T) {
	const side, segments = 1024, 15
	segment := bytes.Repeat([]byte{0x81, 0x00}, side*side/128)
	frame := make([]byte, rleHeaderLen)
	binary.LittleEndian.PutUint32(frame[0:4], segments)
	for i := range segments {
		binary.LittleEndian.PutUint32(frame[4+4*i:], uint32(rleHeaderLen+i*len(segment)))
		frame = append(frame, segment...)
	}
	var stream []byte
	item := func(tag uint16, value []byte) {
		stream = append(stream, 0xFE, 0xFF, byte(tag), byte(tag>>8))
		stream = binary.LittleEndian.AppendUint32(stream, uint32(len(value)))
		stream = append(stream, value...)
	}
	item(0xE000, nil)
	item(0xE000, frame)
	item(0xE0DD, nil)
	enc, err := parseEncapsulated(stream, 1)
	if err != nil {
		t.Fatal(err)
	}
	src := &PixelData{
		Geometry: PixelGeometry{
			Rows: side, Columns: side, SamplesPerPixel: 1, BitsAllocated: 8, NumberOfFrames: 1,
			TransferSyntax: RLELossless,
		},
		encaps: enc,
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err = DecompressPixelData(t.Context(), src, ExplicitVRLittleEndian, 2*side*side)
	runtime.ReadMemStats(&after)
	if !errors.Is(err, ErrDecodedFrameMismatch) {
		t.Fatalf("error = %v, want ErrDecodedFrameMismatch", err)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 2*side*side {
		t.Errorf("allocated %d bytes, want at most the limit of %d", allocated, 2*side*side)
	}

	// A one-bit image has no valid RLE form, and the decoder would give one byte for each pixel.
	src.Geometry.BitsAllocated = 1
	runtime.ReadMemStats(&before)
	_, err = DecompressPixelData(t.Context(), src, ExplicitVRLittleEndian, 2*side*side)
	runtime.ReadMemStats(&after)
	if allocated := after.TotalAlloc - before.TotalAlloc; !errors.Is(err, ErrDecodedFrameMismatch) || allocated > side*side {
		t.Errorf("one-bit geometry: error = %v with %d bytes allocated, want ErrDecodedFrameMismatch before any decode", err, allocated)
	}
}

// The decoders give little-endian samples, so a big-endian target would hold swapped values.
func TestDecompressPixelDataRefusesABigEndianTarget(t *testing.T) {
	compressed, err := Transcode(twoFrameNativePixelData(t), RLELossless)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecompressPixelData(t.Context(), compressed, ExplicitVRBigEndian, 0); !errors.Is(err, ErrEncodeUnsupported) {
		t.Errorf("error = %v, want ErrEncodeUnsupported", err)
	}
}

// Native frames are packed without padding between them (PS3.5 8.1.1). Each decoded frame ends on a
// byte, so two frames of 9 one-bit pixels cannot be joined.
func TestDecompressPixelDataRefusesFramesThatEndInsideAByte(t *testing.T) {
	codec := &hookCodec{onDecode: func(int) []byte { return make([]byte, 2) }}
	src := hookedPixelData(t, codec)
	src.Geometry.Rows, src.Geometry.Columns, src.Geometry.BitsAllocated = 3, 3, 1
	_, err := DecompressPixelData(t.Context(), src, ExplicitVRLittleEndian, 0)
	if !errors.Is(err, ErrDecodedFrameMismatch) || codec.calls != 0 {
		t.Errorf("error = %v after %d decode calls, want ErrDecodedFrameMismatch before any decode", err, codec.calls)
	}
}

func TestNativeFrameLength(t *testing.T) {
	for _, tt := range []struct {
		name string
		geom PixelGeometry
		want int64
	}{
		{"one-bit, rounded to a byte", PixelGeometry{Rows: 3, Columns: 3, SamplesPerPixel: 1, BitsAllocated: 1}, 2},
		// 2^32 bits: an int of 32 bits holds zero for this frame.
		{"512 MiB", PixelGeometry{Rows: 16384, Columns: 16384, SamplesPerPixel: 1, BitsAllocated: 16}, 512 << 20},
		{"largest fields", PixelGeometry{Rows: 65535, Columns: 65535, SamplesPerPixel: 65535, BitsAllocated: 65535}, 2305702274946531329},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := nativeFrameLength(tt.geom); got != tt.want {
				t.Errorf("nativeFrameLength = %d, want %d", got, tt.want)
			}
		})
	}
}
