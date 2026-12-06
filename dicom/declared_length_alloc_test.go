package dicom

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// declaredLength is the value length these tests declare. It is under the default element limit.
const declaredLength = 200 << 20

// allocationBound is the most a read of one declared-but-absent value may allocate: far below
// declaredLength, generous enough for the reader's own buffers.
const allocationBound = 16 << 20

// declaredPixelHeader is an Explicit VR Little Endian (7FE0,0010) OW header declaring n value bytes,
// with none following.
func declaredPixelHeader(n uint32) []byte {
	h := make([]byte, 12)
	binary.LittleEndian.PutUint16(h[0:], 0x7FE0)
	binary.LittleEndian.PutUint16(h[2:], 0x0010)
	copy(h[4:], "OW")
	binary.LittleEndian.PutUint32(h[8:], n)
	return h
}

// allocatedDuring reports the bytes the process allocated while f ran.
func allocatedDuring(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// streamOnly hides any Len method of the wrapped reader, so the reader cannot know how many bytes
// remain.
type streamOnly struct{ r io.Reader }

func (s streamOnly) Read(p []byte) (int, error) { return s.r.Read(p) }

// part10WithDeclaredPixels is an Explicit VR Little Endian Part 10 object whose main data set ends
// with a Pixel Data header declaring declaredLength bytes that never follow.
func part10WithDeclaredPixels(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := Write(&buf, sampleFile(ExplicitVRLittleEndian)); err != nil {
		t.Fatalf("Write: %v", err)
	}
	return append(buf.Bytes(), declaredPixelHeader(declaredLength)...)
}

func TestDecodeDataSetDeflatedDeclaredLengthBoundsAllocation(t *testing.T) {
	stream := deflate(t, declaredPixelHeader(declaredLength))
	var err error
	n := allocatedDuring(func() {
		_, err = DecodeDataSet(bytes.NewReader(stream), DeflatedExplicitVRLittleEndian)
	})
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("DecodeDataSet error = %v, want io.ErrUnexpectedEOF", err)
	}
	if n > allocationBound {
		t.Fatalf("decoding a value that never arrived allocated %d MiB; allocation must follow the bytes read", n>>20)
	}
}

// TestReadStreamDeclaredLengthBoundsAllocation covers an uncompressed Part 10 object read from a
// plain stream, which reports no remaining size: its main data set declares a value that never
// arrives.
func TestReadStreamDeclaredLengthBoundsAllocation(t *testing.T) {
	data := part10WithDeclaredPixels(t)
	var err error
	n := allocatedDuring(func() {
		_, err = Read(streamOnly{bytes.NewReader(data)})
	})
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("Read error = %v, want io.ErrUnexpectedEOF", err)
	}
	if n > allocationBound {
		t.Fatalf("reading a value that never arrived allocated %d MiB; allocation must follow the bytes read", n>>20)
	}
}

// TestDecodeDataSetStreamDeclaredLengthBoundsAllocation covers a bare uncompressed element stream
// from a plain stream, which reports no remaining size.
func TestDecodeDataSetStreamDeclaredLengthBoundsAllocation(t *testing.T) {
	var err error
	n := allocatedDuring(func() {
		_, err = DecodeDataSet(streamOnly{bytes.NewReader(declaredPixelHeader(declaredLength))}, ExplicitVRLittleEndian)
	})
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("DecodeDataSet error = %v, want io.ErrUnexpectedEOF", err)
	}
	if n > allocationBound {
		t.Fatalf("decoding a value that never arrived allocated %d MiB; allocation must follow the bytes read", n>>20)
	}
}

// TestReadDeflatedStreamDeclaredLengthBoundsAllocation covers a Deflated Part 10 object read from a
// plain stream: its inflated main data set declares a value that never arrives.
func TestReadDeflatedStreamDeclaredLengthBoundsAllocation(t *testing.T) {
	var buf bytes.Buffer
	if err := Write(&buf, sampleFile(DeflatedExplicitVRLittleEndian)); err != nil {
		t.Fatalf("Write: %v", err)
	}
	// Replace the deflated main data set with one that declares a value it never supplies. The
	// file meta group is the uncompressed prefix Write produced for sampleFile's header.
	meta := part10Prefix(t, buf.Bytes())
	data := append(append([]byte{}, meta...), deflate(t, declaredPixelHeader(declaredLength))...)
	var err error
	n := allocatedDuring(func() {
		_, err = Read(streamOnly{bytes.NewReader(data)})
	})
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("Read error = %v, want io.ErrUnexpectedEOF", err)
	}
	if n > allocationBound {
		t.Fatalf("reading a value that never arrived allocated %d MiB; allocation must follow the bytes read", n>>20)
	}
}

// part10Prefix returns the preamble, prefix and file meta group of an encoded Part 10 object.
func part10Prefix(t *testing.T, encoded []byte) []byte {
	t.Helper()
	br := newBoundedReader(bytes.NewReader(encoded), defaultMaxElementLen)
	if _, err := readPreamble(br); err != nil {
		t.Fatalf("readPreamble: %v", err)
	}
	if _, err := readFileMeta(br, nil); err != nil {
		t.Fatalf("readFileMeta: %v", err)
	}
	return encoded[:br.offset()]
}

func TestReadFileDeclaredLengthBoundsAllocation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "declared.dcm")
	if err := os.WriteFile(path, part10WithDeclaredPixels(t), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	var err error
	n := allocatedDuring(func() {
		_, err = ReadFile(path)
	})
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("ReadFile error = %v, want io.ErrUnexpectedEOF", err)
	}
	if n > allocationBound {
		t.Fatalf("reading a value that never arrived allocated %d MiB; allocation must follow the bytes read", n>>20)
	}
}

// largePixelFile is sampleFile with a Pixel Data value of n pseudo-random bytes, large enough that a
// bounded-step read takes many steps.
func largePixelFile(ts TransferSyntax, n int) (*File, []byte) {
	f := sampleFile(ts)
	pixels := make([]byte, n)
	rng := rand.New(rand.NewPCG(1, 2))
	for i := range pixels {
		pixels[i] = byte(rng.Uint32())
	}
	f.DataSet.Set(Element{Tag: TagPixelData, VR: VROB, Value: NewBytes(VROB, pixels)})
	return f, pixels
}

func assertPixels(t *testing.T, ds *DataSet, want []byte) {
	t.Helper()
	e, ok := ds.Get(TagPixelData)
	if !ok {
		t.Fatal("Pixel Data missing after the round trip")
	}
	got, ok := e.Value.(interface{ Bytes() []byte })
	if !ok {
		t.Fatalf("Pixel Data value is %T, want a byte value", e.Value)
	}
	if !bytes.Equal(got.Bytes(), want) {
		t.Fatal("Pixel Data differs after the round trip")
	}
}

func TestDecodeDataSetDeflatedLargeValueRoundTrips(t *testing.T) {
	f, pixels := largePixelFile(DeflatedExplicitVRLittleEndian, 9<<20+2)
	var buf bytes.Buffer
	if err := EncodeDataSet(&buf, f.DataSet, DeflatedExplicitVRLittleEndian); err != nil {
		t.Fatalf("EncodeDataSet: %v", err)
	}
	ds, err := DecodeDataSet(bytes.NewReader(buf.Bytes()), DeflatedExplicitVRLittleEndian)
	if err != nil {
		t.Fatalf("DecodeDataSet: %v", err)
	}
	assertPixels(t, ds, pixels)
}

func TestReadLargeValueRoundTripsFromStreamAndFile(t *testing.T) {
	for _, ts := range []TransferSyntax{ExplicitVRLittleEndian, DeflatedExplicitVRLittleEndian} {
		t.Run(ts.Name(), func(t *testing.T) {
			f, pixels := largePixelFile(ts, 9<<20+2)
			var buf bytes.Buffer
			if err := Write(&buf, f); err != nil {
				t.Fatalf("Write: %v", err)
			}
			got, err := Read(streamOnly{bytes.NewReader(buf.Bytes())})
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			assertPixels(t, got.DataSet, pixels)

			path := filepath.Join(t.TempDir(), "large.dcm")
			if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}
			got, err = ReadFile(path)
			if err != nil {
				t.Fatalf("ReadFile: %v", err)
			}
			assertPixels(t, got.DataSet, pixels)
		})
	}
}
