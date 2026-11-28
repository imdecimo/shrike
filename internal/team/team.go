// Package team holds team-domain helpers shared by the HTTP layer and the CSV
// importer: invite codes, credential passwords, and name/username rules.
package team

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// usernamePattern matches the account username rule used by registration and
// CSV import: 3–32 ASCII letters, digits, underscores, or hyphens.
var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{3,32}$`)

// NewInviteCode returns a 16-character hex invite code (64 bits of entropy).
func NewInviteCode() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// ValidName reports whether name is a usable team name. Length is counted in
// characters, not bytes, so Chinese team names are measured the same way as
// the event name validation.
func ValidName(name string) error {
	name = strings.TrimSpace(name)
	if n := utf8.RuneCountInString(name); n < 2 || n > 64 {
		return fmt.Errorf("队名需为 2–64 个字符")
	}
	return nil
}

// CredentialPassword returns a 16-character hex initial password for accounts
// created by CSV import.
func CredentialPassword() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b)[:16], nil
}

// ValidUsername reports whether username satisfies the account rule. It is the
// single source of truth shared with httpapi's registration validation.
func ValidUsername(username string) bool {
	return usernamePattern.MatchString(username)
}
