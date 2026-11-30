package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// argon2 parameters (OWASP). Unexported vars so tests can lower the cost.
var (
	argonMemory  uint32 = 47104
	argonTime    uint32 = 1
	argonThreads uint8  = 1
)

const (
	argonSaltLen = 16
	argonKeyLen  = 32
	// Upper bounds on parameters accepted from an encoded string, so a
	// corrupted or hostile hash cannot make verification allocate gigabytes.
	argonMaxMemory  = 1 << 20 // KiB
	argonMaxTime    = 16
	argonMaxThreads = 16
)

// hashSem bounds concurrent argon2 computations (each uses ~46 MiB).
var hashSem = make(chan struct{}, 2)

// HashPassword returns a PHC-encoded argon2id hash of pw.
func HashPassword(pw string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	hashSem <- struct{}{}
	key := argon2.IDKey([]byte(pw), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	<-hashSem
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version,
		argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key)), nil
}

// VerifyPassword checks pw against a PHC string in constant time. Params are
// taken from the encoded string so old hashes keep working after tuning.
func VerifyPassword(encoded, pw string) (bool, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return false, errors.New("auth: unsupported password hash format")
	}
	var ver int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &ver); err != nil || ver != argon2.Version {
		return false, errors.New("auth: unsupported argon2 version")
	}
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil {
		return false, errors.New("auth: bad argon2 parameters")
	}
	if m == 0 || t == 0 || p == 0 || m > argonMaxMemory || t > argonMaxTime || p > argonMaxThreads {
		return false, errors.New("auth: argon2 parameters out of range")
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) == 0 {
		return false, errors.New("auth: bad salt")
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(want) == 0 {
		return false, errors.New("auth: bad hash")
	}
	hashSem <- struct{}{}
	got := argon2.IDKey([]byte(pw), salt, t, m, p, uint32(len(want)))
	<-hashSem
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// CheckPasswordPolicy enforces length 10..256 characters, rejects common
// passwords and single-character repeats.
func CheckPasswordPolicy(pw string) error {
	n := utf8.RuneCountInString(pw)
	switch {
	case n < 10:
		return &ValidationError{"password", "must be at least 10 characters"}
	case n > 256:
		return &ValidationError{"password", "must be at most 256 characters"}
	}
	first, _ := utf8.DecodeRuneInString(pw)
	if strings.Repeat(string(first), n) == pw {
		return &ValidationError{"password", "must not be a single repeated character"}
	}
	if _, bad := commonPasswords[strings.ToLower(pw)]; bad {
		return &ValidationError{"password", "is too common"}
	}
	return nil
}

var commonPasswords = func() map[string]struct{} {
	list := []string{
		"password", "password1", "password12", "password123", "password1234",
		"passw0rd12", "p@ssw0rd123", "1234567890", "12345678901", "123456789012",
		"0123456789", "1234512345", "qwertyuiop", "qwerty1234", "qwerty12345",
		"qwertyuiop1", "qwerty123456", "1q2w3e4r5t", "1qaz2wsx3edc", "zaq12wsxcde3",
		"asdfghjkl1", "asdfghjklq", "zxcvbnm123", "abcdefghij", "abcd123456",
		"abc1234567", "iloveyou12", "iloveyou123", "letmein123", "letmein1234",
		"welcome123", "welcome1234", "welcome12345", "administrator", "admin12345",
		"admin123456", "adminadmin", "administrator1", "changeme123", "changeme12",
		"changemenow", "defaultpass", "default1234", "trustno1234", "monkey1234",
		"dragon1234", "football123", "baseball123", "superman123", "batman1234",
		"sunshine123", "princess123", "starwars123", "whatever123", "freedom123",
		"master1234", "shadow1234", "michael123", "jennifer123", "charlie123",
		"computer123", "internet123", "service1234", "secret1234", "secret12345",
		"mypassword", "mypassword1", "mypassword12", "mypassword123", "pass123456",
		"pass1234567", "passwordpassword", "password!", "password1!", "password123!",
		"p@ssword123", "pa55word12", "pa55w0rd123", "test123456", "testtest12",
		"testing1234", "qazwsxedc1", "qazwsxedcrfv", "1111111111", "2222222222",
		"0000000000", "1234567891", "9876543210", "987654321", "1029384756",
		"1357924680", "123123123", "123123123123", "1234567890123", "11111111111",
		"llboxllbox", "llbox12345", "llbox123456", "letmeinplease", "opensesame",
		"loginlogin", "login12345", "username123", "hello12345", "helloworld1",
	}
	m := make(map[string]struct{}, len(list))
	for _, p := range list {
		m[p] = struct{}{}
	}
	return m
}()
