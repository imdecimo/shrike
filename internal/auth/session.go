package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"time"
)

const SessionTTL = 7 * 24 * time.Hour

type NewSessionData struct {
	RawToken  string
	TokenHash []byte
	CSRFToken string
}

func NewSession() (NewSessionData, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return NewSessionData{}, err
	}
	csrf := make([]byte, 32)
	if _, err := rand.Read(csrf); err != nil {
		return NewSessionData{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	return NewSessionData{
		RawToken:  token,
		TokenHash: HashToken(token),
		CSRFToken: hex.EncodeToString(csrf),
	}, nil
}

func HashToken(raw string) []byte {
	sum := sha256.Sum256([]byte(raw))
	return sum[:]
}
