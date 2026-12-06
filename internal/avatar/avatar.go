package avatar

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	MaxUploadBytes = 2 << 20
	MinDimension   = 32
	MaxDimension   = 1024
)

var (
	ErrTooLarge    = errors.New("avatar: file too large")
	ErrUnsupported = errors.New("avatar: unsupported image")
	ErrDimensions  = errors.New("avatar: dimensions out of range")
)

func Save(dir string, src io.Reader) (string, error) {
	raw, err := io.ReadAll(io.LimitReader(src, MaxUploadBytes+1))
	if err != nil {
		return "", err
	}
	if len(raw) > MaxUploadBytes {
		return "", ErrTooLarge
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return "", ErrUnsupported
	}
	if cfg.Width < MinDimension || cfg.Height < MinDimension ||
		cfg.Width > MaxDimension || cfg.Height > MaxDimension {
		return "", ErrDimensions
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", ErrUnsupported
	}
	nameBytes := make([]byte, 16)
	if _, err := rand.Read(nameBytes); err != nil {
		return "", err
	}
	rel := filepath.Join("avatars", hex.EncodeToString(nameBytes)+".png")
	abs := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(abs), ".avatar-*.png")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if err := png.Encode(tmp, img); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmp.Name(), abs); err != nil {
		return "", err
	}
	return rel, nil
}

func Remove(dir, rel string) error {
	clean := filepath.Clean(rel)
	if clean != rel || strings.HasPrefix(clean, "..") || !strings.HasPrefix(clean, "avatars"+string(filepath.Separator)) {
		return fmt.Errorf("avatar: invalid path %q", rel)
	}
	return os.Remove(filepath.Join(dir, clean))
}
