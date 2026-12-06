package avatar

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{255, 0, 0, 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSavePNGAndRemove(t *testing.T) {
	dir := t.TempDir()
	rel, err := Save(dir, bytes.NewReader(pngBytes(t, 64, 64)))
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if filepath.Ext(rel) != ".png" || filepath.Dir(rel) != "avatars" {
		t.Fatalf("rel = %q", rel)
	}
	if _, err := os.Stat(filepath.Join(dir, rel)); err != nil {
		t.Fatalf("stat: %v", err)
	}
	if err := Remove(dir, rel); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, rel)); !os.IsNotExist(err) {
		t.Fatalf("file still exists")
	}
}

func TestSaveRejects(t *testing.T) {
	dir := t.TempDir()
	if _, err := Save(dir, bytes.NewReader(bytes.Repeat([]byte("x"), MaxUploadBytes+1))); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("too large err = %v", err)
	}
	if _, err := Save(dir, bytes.NewReader([]byte("not an image"))); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unsupported err = %v", err)
	}
	small := pngBytes(t, 8, 8)
	if _, err := Save(dir, bytes.NewReader(small)); !errors.Is(err, ErrDimensions) {
		t.Fatalf("small dimension err = %v", err)
	}
	if _, err := Save(dir, bytes.NewReader(pngBytes(t, 2048, 2048))); !errors.Is(err, ErrDimensions) {
		t.Fatalf("large dimension err = %v", err)
	}
}

func TestSaveJPEGProducesPNG(t *testing.T) {
	dir := t.TempDir()
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	rel, err := Save(dir, bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatalf("Save jpeg: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, rel))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := png.Decode(bytes.NewReader(raw)); err != nil {
		t.Fatalf("stored file is not png: %v", err)
	}
}

func TestRemoveRejectsTraversal(t *testing.T) {
	if err := Remove(t.TempDir(), "../etc/passwd"); err == nil {
		t.Fatal("traversal must fail")
	}
}
