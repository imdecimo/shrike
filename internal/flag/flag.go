// Package flag generates round flags, keeps them encrypted at rest and
// hashes them for submission matching.
package flag

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"

	"golang.org/x/crypto/hkdf"
)

// keyInfo is the HKDF info string that binds the derived key to flag use.
const keyInfo = "shrike/flag/v1"

// Keyring holds the AES-256 key derived from SECRET_KEY.
type Keyring struct {
	key []byte
}

// NewKeyring derives the flag encryption key from the service secret with
// HKDF-SHA256. The secret must be at least 32 bytes.
func NewKeyring(secret []byte) (*Keyring, error) {
	if len(secret) < 32 {
		return nil, errors.New("SECRET_KEY 至少需要 32 字节")
	}
	reader := hkdf.New(sha256.New, secret, nil, []byte(keyInfo))
	key := make([]byte, 32)
	if _, err := io.ReadFull(reader, key); err != nil {
		return nil, err
	}
	return &Keyring{key: key}, nil
}

// Generator mints flags with one prefix under a fixed key.
func (k *Keyring) Generator(prefix string) *Generator {
	return &Generator{key: k.key, prefix: prefix, rand: rand.Reader}
}

// Generator produces flags of the form <prefix>{32 lowercase hex}.
type Generator struct {
	key    []byte
	prefix string
	rand   io.Reader
}

// Generate mints a new flag and returns its plaintext, SHA-256 hash and
// AES-256-GCM ciphertext. Only the hash and ciphertext should be stored.
func (g *Generator) Generate() (string, []byte, []byte, error) {
	raw := make([]byte, 16)
	if _, err := io.ReadFull(g.rand, raw); err != nil {
		return "", nil, nil, err
	}
	plain := fmt.Sprintf("%s{%s}", g.prefix, hex.EncodeToString(raw))
	ciphertext, err := g.encrypt(plain)
	if err != nil {
		return "", nil, nil, err
	}
	return plain, Hash(plain), ciphertext, nil
}

// encrypt seals plain as nonce||ciphertext||tag.
func (g *Generator) encrypt(plain string) ([]byte, error) {
	block, err := aes.NewCipher(g.key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(g.rand, nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, []byte(plain), nil), nil
}

// Decrypt recovers a flag plaintext from a ciphertext produced by Generate
// under the same keyring. Errors never carry the plaintext.
func (g *Generator) Decrypt(ciphertext []byte) (string, error) {
	block, err := aes.NewCipher(g.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(ciphertext) < gcm.NonceSize() {
		return "", errors.New("flag 密文过短")
	}
	nonce, sealed := ciphertext[:gcm.NonceSize()], ciphertext[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, sealed, nil)
	if err != nil {
		return "", errors.New("flag 解密失败")
	}
	return string(plain), nil
}

// Hash is the SHA-256 digest of a flag plaintext, used for submission matching.
func Hash(plain string) []byte {
	sum := sha256.Sum256([]byte(plain))
	return sum[:]
}

// Normalize trims surrounding whitespace from a submitted flag.
func Normalize(raw string) string {
	return strings.TrimSpace(raw)
}

// Match reports whether plain is exactly <prefix>{32 lowercase hex}.
func Match(plain, prefix string) bool {
	start := prefix + "{"
	if !strings.HasPrefix(plain, start) || !strings.HasSuffix(plain, "}") {
		return false
	}
	body := plain[len(start) : len(plain)-1]
	if len(body) != 32 || strings.ToLower(body) != body {
		return false
	}
	_, err := hex.DecodeString(body)
	return err == nil
}
