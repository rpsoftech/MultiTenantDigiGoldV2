package media

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"

	"golang.org/x/image/webp"
)

// Limits of one picture. They are checked before anything is decoded.
const (
	// MaxUploadBytes bounds the file that is sent.
	MaxUploadBytes = 2 << 20
	// MaxSide bounds width and height, read from the picture's header, so a small file cannot make the server
	// reserve memory for a huge picture.
	MaxSide = 4096
	// maxStoredBytes bounds the file the server writes, which can be larger than the one that was sent.
	maxStoredBytes = 4 << 20

	jpegQuality = 85

	typePNG  = "image/png"
	typeJPEG = "image/jpeg"
)

var (
	// ErrNotImage means the bytes are not a whole PNG, JPEG or WebP picture.
	ErrNotImage = errors.New("media: not a PNG, JPEG or WebP picture")
	// ErrTooLarge means the file, as sent or as the server writes it, is over the size limit.
	ErrTooLarge = errors.New("media: the file is too large")
	// ErrDimensions means the picture is wider or higher than MaxSide.
	ErrDimensions = errors.New("media: the picture is too wide or too high")
)

// picture is a file the server wrote itself.
type picture struct {
	body          []byte
	contentType   string
	ext           string
	width, height int
}

type codec struct {
	config func(r *bytes.Reader) (image.Config, error)
	decode func(r *bytes.Reader) (image.Image, error)
}

var (
	pngCodec = codec{
		config: func(r *bytes.Reader) (image.Config, error) { return png.DecodeConfig(r) },
		decode: func(r *bytes.Reader) (image.Image, error) { return png.Decode(r) },
	}
	jpegCodec = codec{
		config: func(r *bytes.Reader) (image.Config, error) { return jpeg.DecodeConfig(r) },
		decode: func(r *bytes.Reader) (image.Image, error) { return jpeg.Decode(r) },
	}
	webpCodec = codec{
		config: func(r *bytes.Reader) (image.Config, error) { return webp.DecodeConfig(r) },
		decode: func(r *bytes.Reader) (image.Image, error) { return webp.Decode(r) },
	}
)

// sniff tells the type from the first bytes. A file name and a Content-Type header are never looked at.
func sniff(b []byte) (codec, string, bool) {
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return pngCodec, typePNG, true
	case bytes.HasPrefix(b, []byte("\xff\xd8\xff")):
		return jpegCodec, typeJPEG, true
	case len(b) > 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return webpCodec, "image/webp", true
	}
	return codec{}, "", false
}

// rewrite decodes the upload and writes it new, so that only the pixels survive: no location, no comments, nothing
// after the end of the picture. A PNG stays a PNG and a JPEG a JPEG. There is no WebP writer without a C library, so
// a WebP picture is stored as a JPEG, or as a PNG when it has transparent parts.
func rewrite(src []byte) (picture, error) {
	if len(src) > MaxUploadBytes {
		return picture{}, ErrTooLarge
	}
	dec, kind, ok := sniff(src)
	if !ok {
		return picture{}, ErrNotImage
	}
	cfg, err := dec.config(bytes.NewReader(src))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 {
		return picture{}, ErrNotImage
	}
	if cfg.Width > MaxSide || cfg.Height > MaxSide {
		return picture{}, ErrDimensions
	}
	img, err := dec.decode(bytes.NewReader(src))
	if err != nil {
		return picture{}, ErrNotImage
	}

	out := picture{contentType: kind, ext: "jpg"}
	switch kind {
	case typeJPEG:
		// A phone writes how to turn the picture next to it, and that note is about to be dropped.
		img = orient(img, orientation(src))
	case typePNG:
		out.ext = "png"
	default: // WebP
		img = fromWebP(img)
		out.contentType = typeJPEG
		if o, ok := img.(interface{ Opaque() bool }); !ok || !o.Opaque() {
			out.contentType, out.ext = typePNG, "png"
		}
	}
	var buf bytes.Buffer
	if out.contentType == typePNG {
		err = png.Encode(&buf, img)
	} else {
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: jpegQuality})
	}
	if err != nil {
		return picture{}, ErrNotImage
	}
	if buf.Len() > maxStoredBytes {
		return picture{}, ErrTooLarge
	}
	out.body, out.width, out.height = buf.Bytes(), img.Bounds().Dx(), img.Bounds().Dy()
	return out, nil
}

// fromWebP turns a decoded lossy WebP into true colours. Its planes use the limited range of video (black is 16,
// white 235), while the standard library reads a YCbCr picture as full range, which would wash the colours out.
func fromWebP(img image.Image) image.Image {
	var planes *image.YCbCr
	var alpha *image.NYCbCrA
	switch m := img.(type) {
	case *image.YCbCr:
		planes = m
	case *image.NYCbCrA:
		planes, alpha = &m.YCbCr, m
	default:
		return img // lossless: already true colours
	}
	b := planes.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	clamp := func(v int) uint8 { return uint8(min(max((v+128)>>8, 0), 255)) }
	for y := b.Min.Y; y < b.Max.Y; y++ {
		row := out.Pix[(y-b.Min.Y)*out.Stride:]
		for x := b.Min.X; x < b.Max.X; x++ {
			c := planes.COffset(x, y)
			l := 298 * (int(planes.Y[planes.YOffset(x, y)]) - 16)
			u, v := int(planes.Cb[c])-128, int(planes.Cr[c])-128
			p := row[(x-b.Min.X)*4:]
			p[0], p[1], p[2], p[3] = clamp(l+409*v), clamp(l-100*u-208*v), clamp(l+516*u), 255
			if alpha != nil {
				p[3] = alpha.A[alpha.AOffset(x, y)]
			}
		}
	}
	return out
}

// orientation reads the Exif orientation (1 to 8) of a JPEG, and 1 when it says nothing that can be read.
func orientation(b []byte) int {
	// Walk the segments before the picture data: 0xFF, a marker and a big endian length that counts itself.
	for i := 2; i+4 <= len(b) && b[i] == 0xff && b[i+1] != 0xda; {
		n := int(binary.BigEndian.Uint16(b[i+2:]))
		if n < 2 || i+2+n > len(b) {
			break
		}
		if seg := b[i+4 : i+2+n]; b[i+1] == 0xe1 && bytes.HasPrefix(seg, []byte("Exif\x00\x00")) {
			return tiffOrientation(seg[6:])
		}
		i += 2 + n
	}
	return 1
}

func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var order binary.ByteOrder = binary.BigEndian
	if string(t[:2]) == "II" {
		order = binary.LittleEndian
	}
	at := int64(order.Uint32(t[4:]))
	if at < 8 || at+2 > int64(len(t)) {
		return 1
	}
	for i, n := int(at)+2, int(order.Uint16(t[at:])); n > 0 && i+12 <= len(t); i, n = i+12, n-1 {
		if order.Uint16(t[i:]) == 0x0112 {
			if v := int(order.Uint16(t[i+8:])); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}

// orient turns and mirrors the picture as the Exif orientation says.
func orient(img image.Image, o int) image.Image {
	if o == 1 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	src := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(src, src.Bounds(), img, b.Min, draw.Src)
	dw, dh := w, h
	if o >= 5 { // quarter turns swap the sides
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := range dh {
		for x := range dw {
			var sx, sy int
			switch o {
			case 2:
				sx, sy = w-1-x, y
			case 3:
				sx, sy = w-1-x, h-1-y
			case 4:
				sx, sy = x, h-1-y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, h-1-x
			case 7:
				sx, sy = w-1-y, h-1-x
			case 8:
				sx, sy = w-1-y, x
			}
			copy(dst.Pix[y*dst.Stride+x*4:][:4], src.Pix[sy*src.Stride+sx*4:][:4])
		}
	}
	return dst
}
