package share

import (
	"bytes"
	"compress/flate"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// CodePrefix starts every share code.
const CodePrefix = "llbox1:"

// MaxDecoded caps the decompressed size of a share code, so a tiny code
// cannot expand into memory exhaustion.
const MaxDecoded = 1 << 20

// maxEncoded caps the text length Decode will look at.
const maxEncoded = 2 << 20

// Encode renders b as a share code: "llbox1:" + base64url(raw deflate(json)).
func Encode(b *Bundle) (string, error) {
	raw, err := json.Marshal(b)
	if err != nil {
		return "", err
	}
	if len(raw) > MaxDecoded {
		return "", errors.New("bundle is too large to share as a code")
	}
	var buf bytes.Buffer
	zw, err := flate.NewWriter(&buf, flate.BestCompression)
	if err != nil {
		return "", err
	}
	if _, err := zw.Write(raw); err != nil {
		return "", err
	}
	if err := zw.Close(); err != nil {
		return "", err
	}
	return CodePrefix + base64.RawURLEncoding.EncodeToString(buf.Bytes()), nil
}

// Decode parses and validates a share code. Whitespace (line wraps from
// chat apps) is ignored.
func Decode(code string) (*Bundle, error) {
	if len(code) > maxEncoded {
		return nil, errors.New("share code is too large")
	}
	code = strings.Map(func(r rune) rune {
		if r == ' ' || r == '\n' || r == '\r' || r == '\t' {
			return -1
		}
		return r
	}, code)
	rest, ok := strings.CutPrefix(code, CodePrefix)
	if !ok {
		return nil, errors.New("not a share code (expected the llbox1: prefix)")
	}
	rest = strings.TrimRight(rest, "=")
	comp, err := base64.RawURLEncoding.DecodeString(rest)
	if err != nil {
		return nil, errors.New("share code is damaged (bad encoding)")
	}
	zr := flate.NewReader(bytes.NewReader(comp))
	defer zr.Close()
	raw, err := io.ReadAll(io.LimitReader(zr, MaxDecoded+1))
	if err != nil {
		return nil, errors.New("share code is damaged (bad compression)")
	}
	if len(raw) > MaxDecoded {
		return nil, errors.New("share code expands to more than 1 MiB")
	}
	var b Bundle
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return nil, errors.New("share code is damaged (bad content)")
	}
	if err := b.Validate(); err != nil {
		return nil, err
	}
	return &b, nil
}
