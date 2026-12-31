package media

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"runtime"
	"testing"
)

// solid is a picture of one colour with its top left pixel different, so that turning it can be seen.
func solid(w, h int) *image.RGBA {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(m.Pix); i += 4 {
		copy(m.Pix[i:], []byte{0, 0, 200, 255})
	}
	return m
}

func pngOf(t *testing.T, m image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func jpegOf(t *testing.T, m image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, m, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// rgba reads a pixel of a stored picture.
func rgba(t *testing.T, p picture, x, y int) color.NRGBA {
	t.Helper()
	m, _, err := image.Decode(bytes.NewReader(p.body))
	if err != nil {
		t.Fatal(err)
	}
	return color.NRGBAModel.Convert(m.At(x, y)).(color.NRGBA)
}

func near(a, b uint8) bool { return max(a, b)-min(a, b) <= 8 }

func TestWhatIsNotAPictureIsRefused(t *testing.T) {
	var animated bytes.Buffer
	if err := gif.Encode(&animated, solid(4, 4), nil); err != nil {
		t.Fatal(err)
	}
	whole := pngOf(t, solid(40, 40))
	for name, src := range map[string][]byte{
		"nothing":                   nil,
		"text":                      []byte("hello, this is not a picture"),
		"html":                      []byte("<!DOCTYPE html><script>alert(1)</script>"),
		"svg":                       []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`),
		"gif":                       animated.Bytes(),
		"png magic then text":       []byte("\x89PNG\r\n\x1a\n<script>alert(1)</script>"),
		"jpeg magic then text":      []byte("\xff\xd8\xff<script>alert(1)</script>"),
		"webp magic then text":      []byte("RIFF\x40\x00\x00\x00WEBPVP8 <script>alert(1)</script>"),
		"a cut off png":             whole[:len(whole)-20],
		"a cut off jpeg":            jpegOf(t, solid(40, 40))[:200],
		"a cut off webp":            fixture(t, "red-lossy.webp")[:40],
		"gif header, png afterward": append([]byte("GIF89a"), whole...),
	} {
		if _, err := rewrite(src); !errors.Is(err, ErrNotImage) {
			t.Errorf("%s: %v, want ErrNotImage", name, err)
		}
	}
}

func TestAFileOverTheSizeLimitIsRefused(t *testing.T) {
	src := append(pngOf(t, solid(4, 4)), make([]byte, MaxUploadBytes)...)
	if _, err := rewrite(src); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("got %v", err)
	}
}

// hugePNG is a few dozen bytes whose header claims a w by h picture.
func hugePNG(w, h uint32) []byte {
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr, w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8], ihdr[9] = 16, 6 // 16 bit RGBA, the dearest there is
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	chunk := func(kind string, data []byte) {
		_ = binary.Write(&b, binary.BigEndian, uint32(len(data)))
		start := b.Len()
		b.WriteString(kind)
		b.Write(data)
		_ = binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(b.Bytes()[start:]))
	}
	chunk("IHDR", ihdr)
	chunk("IDAT", []byte{0x78, 0x9c})
	chunk("IEND", nil)
	return b.Bytes()
}

// hugeJPEG is a small JPEG whose frame header claims a w by h picture.
func hugeJPEG(t *testing.T, w, h uint16) []byte {
	b := jpegOf(t, solid(8, 8))
	at := bytes.Index(b, []byte{0xff, 0xc0})
	if at < 0 {
		t.Fatal("no frame header")
	}
	binary.BigEndian.PutUint16(b[at+5:], h)
	binary.BigEndian.PutUint16(b[at+7:], w)
	return b
}

// hugeWebP claims a canvas in its extended header.
func hugeWebP(w, h uint32) []byte {
	b := []byte("RIFF\x16\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x00\x00\x00\x00")
	for _, v := range []uint32{w - 1, h - 1} {
		b = append(b, byte(v), byte(v>>8), byte(v>>16))
	}
	return b
}

// The limit is read from the header: nothing is reserved for the pixels of a picture that is refused.
func TestHugeDimensionsAreRefusedBeforeDecoding(t *testing.T) {
	for name, src := range map[string][]byte{
		"png":          hugePNG(30000, 30000),
		"png too wide": hugePNG(MaxSide+1, 1),
		"png too high": hugePNG(1, MaxSide+1),
		"jpeg":         hugeJPEG(t, 60000, 60000),
		"webp":         hugeWebP(16000, 16000),
	} {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, err := rewrite(src)
		runtime.ReadMemStats(&after)
		if !errors.Is(err, ErrDimensions) {
			t.Errorf("%s: %v, want ErrDimensions", name, err)
		}
		if got := after.TotalAlloc - before.TotalAlloc; got > 8<<20 {
			t.Errorf("%s: %d bytes were reserved", name, got)
		}
	}
	// A WebP whose header claims a small canvas for a larger frame is not decoded either.
	lie := fixture(t, "half-clear-lossy.webp")
	copy(lie[24:30], []byte{0, 0, 0, 0, 0, 0})
	if _, err := rewrite(lie); !errors.Is(err, ErrNotImage) {
		t.Errorf("small canvas, larger frame: %v", err)
	}
	if _, err := rewrite(pngOf(t, image.NewGray(image.Rect(0, 0, MaxSide, 2)))); err != nil {
		t.Errorf("exactly the limit: %v", err)
	}
}

// withExif puts an Exif segment after the start of a JPEG: an orientation and a note that stands for a location.
func withExif(src []byte, order binary.ByteOrder, orientation uint16) []byte {
	mark := "II"
	if order == binary.BigEndian {
		mark = "MM"
	}
	tiff := []byte(mark)
	tiff = append(tiff, make([]byte, 6+2+12+4)...)
	order.PutUint16(tiff[2:], 42)
	order.PutUint32(tiff[4:], 8)
	order.PutUint16(tiff[8:], 1)       // one entry
	order.PutUint16(tiff[10:], 0x0112) // orientation
	order.PutUint16(tiff[12:], 3)      // a short
	order.PutUint32(tiff[14:], 1)
	order.PutUint16(tiff[18:], orientation)
	body := append([]byte("Exif\x00\x00"), tiff...)
	body = append(body, "GPS-SECRET-PLACE"...)
	seg := []byte{0xff, 0xe1, 0, 0}
	binary.BigEndian.PutUint16(seg[2:], uint16(len(body)+2))
	out := append([]byte{}, src[:2]...)
	out = append(out, append(seg, body...)...)
	return append(out, src[2:]...)
}

func TestHiddenDataIsDropped(t *testing.T) {
	const tail = "<script>HIDDEN-TAIL</script>"
	for name, src := range map[string][]byte{
		"png with a tail":   append(pngOf(t, solid(16, 8)), tail...),
		"jpeg with a tail":  append(jpegOf(t, solid(16, 8)), tail...),
		"jpeg with a place": withExif(jpegOf(t, solid(16, 8)), binary.BigEndian, 1),
		"webp with a tail":  append(fixture(t, "red-lossy.webp"), tail...),
		"webp with a place": fixture(t, "with-exif.webp"),
	} {
		p, err := rewrite(src)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		for _, secret := range []string{"HIDDEN-TAIL", "SECRET", "Exif"} {
			if bytes.Contains(p.body, []byte(secret)) {
				t.Errorf("%s: the stored file still holds %q", name, secret)
			}
		}
	}
}

func TestPNGAndJPEGKeepTheirType(t *testing.T) {
	for want, src := range map[string][]byte{typePNG: pngOf(t, solid(16, 8)), typeJPEG: jpegOf(t, solid(16, 8))} {
		p, err := rewrite(src)
		if err != nil || p.contentType != want || p.width != 16 || p.height != 8 {
			t.Errorf("%s: %v %s %dx%d", want, err, p.contentType, p.width, p.height)
		}
	}
}

// A photo held upright is stored upright, since the note saying how to turn it is dropped.
func TestTheExifOrientationIsApplied(t *testing.T) {
	// 32 by 16 with a white block in the top left corner.
	m := solid(32, 16)
	for y := range 8 {
		for x := range 8 {
			m.Set(x, y, color.White)
		}
	}
	src := jpegOf(t, m)
	// Where the block ends up for each orientation, as the middle of a corner.
	for o, want := range map[uint16]struct{ w, h, x, y int }{
		1: {32, 16, 3, 3}, 2: {32, 16, 28, 3}, 3: {32, 16, 28, 12}, 4: {32, 16, 3, 12},
		5: {16, 32, 3, 3}, 6: {16, 32, 12, 3}, 7: {16, 32, 12, 28}, 8: {16, 32, 3, 28},
	} {
		for _, order := range []binary.ByteOrder{binary.BigEndian, binary.LittleEndian} {
			p, err := rewrite(withExif(src, order, o))
			if err != nil || p.width != want.w || p.height != want.h {
				t.Fatalf("orientation %d: %v %dx%d", o, err, p.width, p.height)
			}
			if c := rgba(t, p, want.x, want.y); c.R < 200 || c.G < 200 {
				t.Errorf("orientation %d: no white block at %d,%d: %v", o, want.x, want.y, c)
			}
		}
	}
	for _, bad := range []uint16{0, 9, 60000} {
		if got := orientation(withExif(src, binary.BigEndian, bad)); got != 1 {
			t.Errorf("orientation %d read as %d", bad, got)
		}
	}
}

// There is no WebP writer, so a WebP is stored as a JPEG or, with transparency, as a PNG. The colours stay.
func TestWebPIsStoredAsJPEGOrPNGWithItsColours(t *testing.T) {
	for _, tc := range []struct {
		file, kind string
		x, y       int
		want       color.NRGBA
	}{
		{"red-lossy.webp", typeJPEG, 16, 8, color.NRGBA{220, 20, 30, 255}},
		{"blue-lossless.webp", typeJPEG, 4, 2, color.NRGBA{10, 90, 200, 255}},
		{"half-clear-lossy.webp", typePNG, 24, 8, color.NRGBA{20, 160, 40, 255}},
	} {
		p, err := rewrite(fixture(t, tc.file))
		if err != nil || p.contentType != tc.kind {
			t.Errorf("%s: %v %s", tc.file, err, p.contentType)
			continue
		}
		c := rgba(t, p, tc.x, tc.y)
		if !near(c.R, tc.want.R) || !near(c.G, tc.want.G) || !near(c.B, tc.want.B) || c.A != tc.want.A {
			t.Errorf("%s: colour %v, want %v", tc.file, c, tc.want)
		}
	}
	p, err := rewrite(fixture(t, "half-clear-lossy.webp"))
	if err != nil {
		t.Fatal(err)
	}
	if c := rgba(t, p, 2, 8); c.A != 0 {
		t.Errorf("the clear half is not clear: %v", c)
	}
}
