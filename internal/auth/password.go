package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	argonTime    = 3
	argonMemory  = 64 * 1024
	argonThreads = 2
	argonKeyLen  = 32
	argonSaltLen = 16

	argonMaxTime    = 10
	argonMaxThreads = 64
	argonMinMemory  = 8 // KiB，与 argon2 的最小内存要求一致
	argonMaxMemory  = 256 * 1024
	argonMinKeyLen  = 16
	argonMaxKeyLen  = 64
)

func HashPassword(password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s",
		argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	), nil
}

func VerifyPassword(encoded, password string) (bool, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, fmt.Errorf("invalid argon2id hash format")
	}
	var memory uint32
	var timeCost uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &timeCost, &threads); err != nil {
		return false, fmt.Errorf("invalid argon2id parameters: %w", err)
	}
	// 哈希串可能来自被篡改或损坏的数据库行：越界参数会让 argon2.IDKey panic、
	// 长期阻塞或申请巨量内存，必须在调用前拒绝。
	if timeCost < 1 || timeCost > argonMaxTime ||
		threads < 1 || threads > argonMaxThreads ||
		memory < argonMinMemory || memory > argonMaxMemory ||
		memory < 8*uint32(threads) {
		return false, fmt.Errorf("argon2id parameters out of range: m=%d,t=%d,p=%d", memory, timeCost, threads)
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false, fmt.Errorf("invalid salt: %w", err)
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false, fmt.Errorf("invalid key: %w", err)
	}
	if len(want) < argonMinKeyLen || len(want) > argonMaxKeyLen {
		return false, fmt.Errorf("argon2id key length out of range: %d", len(want))
	}
	got := argon2.IDKey([]byte(password), salt, timeCost, memory, threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}
