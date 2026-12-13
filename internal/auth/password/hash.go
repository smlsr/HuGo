// Package password implements HUGO's first-party username/email + password
// authentication (`POST /api/v1/auth/password/login`) and self-service password
// updates (`PUT /api/v1/me/password`) backed by Argon2id (`CR-022`,
// `docs/spec/AUTH-TENANCY.md` §12).
package password

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

const (
	// Argon2idMemoryKiB is the canonical Argon2id memory parameter (64 MiB).
	Argon2idMemoryKiB uint32 = 65536
	// Argon2idTime is the canonical Argon2id iteration count.
	Argon2idTime uint32 = 3
	// Argon2idThreads is the canonical Argon2id parallelism factor.
	Argon2idThreads uint8 = 4
	// Argon2idSaltBytes is the salt length in bytes.
	Argon2idSaltBytes = 16
	// Argon2idKeyBytes is the derived key length in bytes.
	Argon2idKeyBytes uint32 = 32

	// MinPasswordLength is the minimum rune length enforced on PUT /api/v1/me/password.
	MinPasswordLength = 12
	// MaxPasswordLength is the maximum rune length enforced on password login and updates.
	MaxPasswordLength = 128

	maxArgon2MemoryKiB uint32 = 256 * 1024
	maxArgon2Time      uint32 = 10
	maxArgon2Threads   uint8  = 16
	maxArgon2KeyBytes  uint32 = 128
)

var (
	// ErrInvalidHashFormat indicates a stored password_hash string is not a valid Argon2id PHC hash.
	ErrInvalidHashFormat = errors.New("password: invalid argon2id hash format")
	// ErrPasswordTooShort indicates a new password is shorter than MinPasswordLength.
	ErrPasswordTooShort = errors.New("password must be at least 12 characters")
	// ErrPasswordTooLong indicates a password exceeds MaxPasswordLength.
	ErrPasswordTooLong = errors.New("password must be at most 128 characters")
	// ErrPasswordInvalidUTF8 indicates a password contains invalid UTF-8 sequences.
	ErrPasswordInvalidUTF8 = errors.New("password must be valid UTF-8")
)

var (
	dummyHashOnce sync.Once
	dummyHashVal  string
)

func getDummyHash() string {
	dummyHashOnce.Do(func() {
		salt := make([]byte, Argon2idSaltBytes)
		if _, err := rand.Read(salt); err != nil {
			for i := range salt {
				salt[i] = byte(i*17 + 41)
			}
		}
		h, err := HashPasswordWithSalt("hugo-dummy-constant-time-credential", salt)
		if err != nil {
			panic("password: init dummy argon2id hash: " + err.Error())
		}
		dummyHashVal = h
	})
	return dummyHashVal
}

// HashPassword hashes plaintext with Argon2id (m=65536, t=3, p=4) using a fresh
// cryptographically random 16-byte salt and encodes it in standard PHC format.
func HashPassword(plaintext string) (string, error) {
	if plaintext == "" {
		return "", errors.New("password: plaintext must not be empty")
	}
	salt := make([]byte, Argon2idSaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("password: generate salt: %w", err)
	}
	return HashPasswordWithSalt(plaintext, salt)
}

// HashPasswordWithSalt hashes plaintext with Argon2id using caller-supplied salt
// bytes (at least 16 bytes) and returns a standard PHC string. Intended for
// deterministic seed/test fixture generation; production credential writes must
// use HashPassword.
func HashPasswordWithSalt(plaintext string, salt []byte) (string, error) {
	if plaintext == "" {
		return "", errors.New("password: plaintext must not be empty")
	}
	if len(salt) < Argon2idSaltBytes {
		return "", fmt.Errorf("password: salt must be at least %d bytes", Argon2idSaltBytes)
	}
	sum := argon2.IDKey([]byte(plaintext), salt, Argon2idTime, Argon2idMemoryKiB, Argon2idThreads, Argon2idKeyBytes)
	b64Salt := base64.RawStdEncoding.EncodeToString(salt)
	b64Sum := base64.RawStdEncoding.EncodeToString(sum)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, Argon2idMemoryKiB, Argon2idTime, Argon2idThreads, b64Salt, b64Sum), nil
}

// VerifyPassword compares plaintext against a PHC-encoded Argon2id hash in
// constant time.
func VerifyPassword(plaintext, encodedHash string) (bool, error) {
	parts := strings.Split(encodedHash, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return false, ErrInvalidHashFormat
	}

	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, ErrInvalidHashFormat
	}

	mem, timeCost, threads, err := parseArgon2Params(parts[3])
	if err != nil {
		return false, err
	}

	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) < 8 || len(salt) > 64 {
		return false, ErrInvalidHashFormat
	}

	wantSum, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(wantSum) < 16 || uint32(len(wantSum)) > maxArgon2KeyBytes {
		return false, ErrInvalidHashFormat
	}

	gotSum := argon2.IDKey([]byte(plaintext), salt, timeCost, mem, threads, uint32(len(wantSum)))
	return subtle.ConstantTimeCompare(gotSum, wantSum) == 1, nil
}

// DummyVerify executes an Argon2id verification against a startup-generated
// random-salt dummy hash so unknown identifiers and inactive accounts take
// comparable CPU time and never leak user existence via timing.
func DummyVerify(plaintext string) {
	_, _ = VerifyPassword(plaintext, getDummyHash())
}

// ValidateNewPassword enforces the CR-022 password length policy (12..128 runes).
func ValidateNewPassword(pw string) error {
	if !utf8.ValidString(pw) {
		return ErrPasswordInvalidUTF8
	}
	n := utf8.RuneCountInString(pw)
	if n < MinPasswordLength {
		return ErrPasswordTooShort
	}
	if n > MaxPasswordLength {
		return ErrPasswordTooLong
	}
	return nil
}

func parseArgon2Params(raw string) (mem uint32, timeCost uint32, threads uint8, err error) {
	var sawM, sawT, sawP bool
	for _, pair := range strings.Split(raw, ",") {
		k, v, ok := strings.Cut(pair, "=")
		if !ok {
			return 0, 0, 0, ErrInvalidHashFormat
		}
		parsed, convErr := strconv.ParseUint(v, 10, 32)
		if convErr != nil || parsed == 0 {
			return 0, 0, 0, ErrInvalidHashFormat
		}
		switch k {
		case "m":
			if uint32(parsed) > maxArgon2MemoryKiB {
				return 0, 0, 0, ErrInvalidHashFormat
			}
			mem = uint32(parsed)
			sawM = true
		case "t":
			if uint32(parsed) > maxArgon2Time {
				return 0, 0, 0, ErrInvalidHashFormat
			}
			timeCost = uint32(parsed)
			sawT = true
		case "p":
			if parsed > uint64(maxArgon2Threads) {
				return 0, 0, 0, ErrInvalidHashFormat
			}
			threads = uint8(parsed)
			sawP = true
		default:
			return 0, 0, 0, ErrInvalidHashFormat
		}
	}
	if !sawM || !sawT || !sawP {
		return 0, 0, 0, ErrInvalidHashFormat
	}
	return mem, timeCost, threads, nil
}
