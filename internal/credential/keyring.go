// Package credential mints and encrypts the SSH passwords handed to
// gamebox containers.
package credential

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"

	"golang.org/x/crypto/hkdf"
)

// keyInfo binds the derived key to SSH credentials so it never coincides with
// a flag key derived from the same SECRET_KEY.
const keyInfo = "shrike ssh credential v1"

const passwordBytes = 18

// Keyring holds the AES-256 key derived from SECRET_KEY.
type Keyring struct {
	key []byte
}

// NewKeyring derives the credential encryption key from the service secret
// with HKDF-SHA256. The secret must be at least 32 bytes.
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

// GeneratePassword returns a 24-character URL-safe password (144 random bits).
func GeneratePassword() (string, error) {
	raw := make([]byte, passwordBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// Encrypt seals plain as nonce||ciphertext||tag.
func (k *Keyring) Encrypt(plain string) ([]byte, error) {
	gcm, err := k.aead()
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, []byte(plain), nil), nil
}

// Decrypt recovers a password from a ciphertext produced by Encrypt under the
// same keyring. Errors never carry the plaintext.
func (k *Keyring) Decrypt(ciphertext []byte) (string, error) {
	gcm, err := k.aead()
	if err != nil {
		return "", err
	}
	if len(ciphertext) < gcm.NonceSize() {
		return "", errors.New("SSH 密码密文过短")
	}
	nonce, sealed := ciphertext[:gcm.NonceSize()], ciphertext[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, sealed, nil)
	if err != nil {
		return "", errors.New("SSH 密码解密失败")
	}
	return string(plain), nil
}

func (k *Keyring) aead() (cipher.AEAD, error) {
	block, err := aes.NewCipher(k.key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
