package mesh

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Signed-request headers.
const (
	HeaderFrom      = "Llbox-Node"      // signer node id
	HeaderTo        = "Llbox-To"        // intended recipient node id
	HeaderTime      = "Llbox-Time"      // Unix ms
	HeaderNonce     = "Llbox-Nonce"     // 128-bit random, base64url
	HeaderOnBehalf  = "Llbox-On-Behalf" // "account:<id>" | "key:<id>" | ""
	HeaderSignature = "Llbox-Signature" // base64 ed25519 over the canonical string
	HeaderBodyHash  = "Llbox-Body-SHA256"
)

// replayWindow bounds clock skew and how long nonces are remembered.
const replayWindow = 60 * time.Second

// signedPath is the part of the request URI that is signed: from "/mesh/"
// on, so a reverse proxy that mounts llbox under a prefix doesn't break
// signatures.
func signedPath(uri string) (string, error) {
	i := strings.Index(uri, "/mesh/")
	if i < 0 {
		return "", errors.New("not a mesh path")
	}
	return uri[i:], nil
}

// canonical is the signed string. The body is covered through its hash
// header, so the signature can be checked before the body is read.
func canonical(method, path, from, to, ts, nonce, onBehalf, bodyHash string) []byte {
	return []byte(strings.Join([]string{
		"llbox-mesh-1", method, path, from, to, ts, nonce, onBehalf, bodyHash,
	}, "\n"))
}

func bodyHash(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// Sign adds signature headers to req for recipient `to`. body must be the
// exact request body (nil for none); req.Body is set from it.
func (id *Identity) Sign(req *http.Request, to, onBehalf string, body []byte) error {
	if err := id.SignHash(req, to, onBehalf, bodyHash(body)); err != nil {
		return err
	}
	if body != nil {
		req.Body = io.NopCloser(bytes.NewReader(body))
		req.ContentLength = int64(len(body))
		req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	}
	return nil
}

// SignHash is Sign for a body that isn't at hand (a relay passing one on):
// bh is the hex sha256 of the body that will be sent. The body itself is
// left alone.
func (id *Identity) SignHash(req *http.Request, to, onBehalf, bh string) error {
	p, err := signedPath(req.URL.RequestURI())
	if err != nil {
		return err
	}
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	now := time.Now
	if id.Now != nil {
		now = id.Now
	}
	ts := strconv.FormatInt(now().UnixMilli(), 10)
	ns := base64.RawURLEncoding.EncodeToString(nonce)
	sig := ed25519.Sign(id.priv, canonical(req.Method, p, id.ID, to, ts, ns, onBehalf, bh))
	req.Header.Set(HeaderBodyHash, bh)
	req.Header.Set(HeaderFrom, id.ID)
	req.Header.Set(HeaderTo, to)
	req.Header.Set(HeaderTime, ts)
	req.Header.Set(HeaderNonce, ns)
	if onBehalf != "" {
		req.Header.Set(HeaderOnBehalf, onBehalf)
	} else {
		req.Header.Del(HeaderOnBehalf)
	}
	req.Header.Set(HeaderSignature, base64.StdEncoding.EncodeToString(sig))
	return nil
}

// KeyLookup returns the pinned public key of a peer that is allowed to
// call this node, or an error when the node is unknown or revoked.
type KeyLookup func(nodeID string) (ed25519.PublicKey, error)

// Verifier checks signed requests addressed to this node.
type Verifier struct {
	Self   string
	Lookup KeyLookup
	Now    func() time.Time

	mu        sync.Mutex
	nonces    map[string]time.Time
	lastSweep time.Time
}

// Caller is the verified origin of a request.
type Caller struct {
	Node     string
	OnBehalf string
	// Role and Revoked are what this node knows about the caller; they are
	// filled in after the signature checks out (see Mesh.signedWith).
	Role    string
	Revoked bool
}

// ErrUnsigned means the request carries no mesh signature at all.
var ErrUnsigned = errors.New("request is not signed")

// Verify authenticates req, reading at most maxBody bytes of its body. On
// success req.Body is replaced by the verified bytes, which are returned.
func (v *Verifier) Verify(req *http.Request, maxBody int64) (*Caller, []byte, error) {
	c, bh, err := v.VerifyHead(req)
	if err != nil {
		return nil, nil, err
	}
	var body []byte
	if req.Body != nil {
		body, err = io.ReadAll(io.LimitReader(req.Body, maxBody+1))
		req.Body.Close()
		if err != nil {
			return nil, nil, err
		}
		if int64(len(body)) > maxBody {
			return nil, nil, errors.New("body too large")
		}
	}
	if bodyHash(body) != bh {
		return nil, nil, errors.New("signature does not verify (body changed)")
	}
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	return c, body, nil
}

// VerifyHead checks everything about a signed request except its body (the
// signature covers the body's hash, returned here): who signed, for whom,
// when, and that the nonce wasn't used before. A relay that streams bodies
// on checks the head only: the node the request is for hashes the body.
func (v *Verifier) VerifyHead(req *http.Request) (*Caller, string, error) {
	from := req.Header.Get(HeaderFrom)
	sigB64 := req.Header.Get(HeaderSignature)
	if from == "" || sigB64 == "" {
		return nil, "", ErrUnsigned
	}
	if req.Header.Get(HeaderTo) != v.Self {
		return nil, "", errors.New("request was signed for another node")
	}
	now := time.Now
	if v.Now != nil {
		now = v.Now
	}
	tsStr := req.Header.Get(HeaderTime)
	ms, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return nil, "", errors.New("bad timestamp")
	}
	if d := now().Sub(time.UnixMilli(ms)); d > replayWindow || d < -replayWindow {
		return nil, "", fmt.Errorf("timestamp outside the %s window (check the clocks)", replayWindow)
	}
	nonce := req.Header.Get(HeaderNonce)
	if n, err := base64.RawURLEncoding.DecodeString(nonce); err != nil || len(n) != 16 {
		return nil, "", errors.New("bad nonce")
	}
	sig, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return nil, "", errors.New("bad signature encoding")
	}
	pub, err := v.Lookup(from)
	if err != nil {
		return nil, "", err
	}
	p, err := signedPath(req.URL.RequestURI())
	if err != nil {
		return nil, "", err
	}
	bh := req.Header.Get(HeaderBodyHash)
	onBehalf := req.Header.Get(HeaderOnBehalf)
	if len(bh) != 64 || !ed25519.Verify(pub, canonical(req.Method, p, from, v.Self, tsStr, nonce, onBehalf, bh), sig) {
		return nil, "", errors.New("signature does not verify")
	}
	// Only after the signature holds, so junk can't fill the nonce cache.
	if !v.remember(from+"/"+nonce, now()) {
		return nil, "", errors.New("replayed request")
	}
	return &Caller{Node: from, OnBehalf: onBehalf}, bh, nil
}

// remember records a nonce; false if it was already seen in the window.
func (v *Verifier) remember(key string, now time.Time) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.nonces == nil {
		v.nonces = map[string]time.Time{}
	}
	if _, seen := v.nonces[key]; seen {
		return false
	}
	if len(v.nonces) > 4096 && now.Sub(v.lastSweep) >= 5*time.Second {
		for k, t := range v.nonces {
			if now.Sub(t) > 2*replayWindow {
				delete(v.nonces, k)
			}
		}
		v.lastSweep = now
	}
	v.nonces[key] = now
	return true
}

// HeaderResponseSignature authenticates a response: ed25519 over the
// request's nonce and the response body, so a peer's answer can't be
// forged or replayed on a link without HTTPS.
const HeaderResponseSignature = "Llbox-Response-Signature"

func responseCanonical(from, nonce string, status int, body []byte) []byte {
	sum := sha256.Sum256(body)
	return []byte("llbox-mesh-resp-1\n" + from + "\n" + nonce + "\n" + strconv.Itoa(status) + "\n" + hex.EncodeToString(sum[:]))
}

// SignResponse returns the response signature for a request nonce.
func (id *Identity) SignResponse(nonce string, status int, body []byte) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(id.priv, responseCanonical(id.ID, nonce, status, body)))
}

// VerifyResponse checks a response signature from node `from`.
func VerifyResponse(pub ed25519.PublicKey, from, nonce string, status int, body []byte, sig string) error {
	b, err := base64.StdEncoding.DecodeString(sig)
	if err != nil || len(b) != ed25519.SignatureSize || !ed25519.Verify(pub, responseCanonical(from, nonce, status, body), b) {
		return errors.New("response signature does not verify")
	}
	return nil
}
