package imagex

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/png"
	"testing"

	xwebp "golang.org/x/image/webp"
)

func TestTransformResize(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 200, 100))
	var src bytes.Buffer
	if err := png.Encode(&src, img); err != nil {
		t.Fatal(err)
	}
	out, ct, err := Transform(&src, Options{MaxWidth: 50, Format: PNG})
	if err != nil {
		t.Fatal(err)
	}
	if ct != "image/png" {
		t.Fatalf("ct=%s", ct)
	}
	decoded, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Bounds().Dx() != 50 || decoded.Bounds().Dy() != 25 {
		t.Fatalf("size=%v", decoded.Bounds())
	}
}

func TestTransformWebPRoundTrip(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 32, 16))
	for y := range 16 {
		for x := range 32 {
			img.Set(x, y, image.Black)
		}
	}
	var src bytes.Buffer
	if err := png.Encode(&src, img); err != nil {
		t.Fatal(err)
	}
	out, ct, err := Transform(&src, Options{Format: WEBP, Quality: 80})
	if err != nil {
		t.Fatal(err)
	}
	if ct != "image/webp" {
		t.Fatalf("ct=%s", ct)
	}
	if len(out) == 0 {
		t.Fatal("empty webp")
	}
	decoded, err := xwebp.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Bounds().Dx() != 32 || decoded.Bounds().Dy() != 16 {
		t.Fatalf("size=%v", decoded.Bounds())
	}
}

// A PNG header is enough to claim any size; the pixels need not exist.
func TestTransformRejectsPixelBomb(t *testing.T) {
	var src bytes.Buffer
	if err := png.Encode(&src, image.NewGray(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	b := src.Bytes()
	binary.BigEndian.PutUint32(b[16:], 60_000) // IHDR width
	binary.BigEndian.PutUint32(b[20:], 60_000) // IHDR height
	binary.BigEndian.PutUint32(b[29:], crc32.ChecksumIEEE(b[12:29]))
	if _, _, err := Transform(bytes.NewReader(b), Options{Format: PNG}); !errors.Is(err, ErrTooManyPixels) {
		t.Fatalf("err = %v, want ErrTooManyPixels", err)
	}
}

func TestTransformThinImage(t *testing.T) {
	var src bytes.Buffer
	if err := png.Encode(&src, image.NewGray(image.Rect(0, 0, 4000, 1))); err != nil {
		t.Fatal(err)
	}
	out, _, err := Transform(&src, Options{MaxWidth: 100, Format: PNG})
	if err != nil {
		t.Fatal(err)
	}
	if cfg, err := png.DecodeConfig(bytes.NewReader(out)); err != nil || cfg.Width != 100 || cfg.Height != 1 {
		t.Fatalf("got %dx%d, %v; want 100x1", cfg.Width, cfg.Height, err)
	}
}
