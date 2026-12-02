package auth

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
)

// A worker has no accounts or keys of its own, so it can't re-resolve
// "account:<id>" the way a member does. For a worker target the forwarding
// member instead states who the caller is and what they may do. The claim
// travels in the signed on-behalf header; the worker trusts it because it
// comes from a member, and members never accept one (PrincipalFor refuses
// it).

const claimPrefix = "claim:"

type claim struct {
	Kind     string       `json:"k"`
	Account  string       `json:"a,omitempty"`
	Username string       `json:"u"`
	Role     string       `json:"r,omitempty"`
	KeyID    string       `json:"i,omitempty"`
	KeyName  string       `json:"n,omitempty"`
	Caps     []Capability `json:"c,omitempty"`
	Grants   *Grants      `json:"g,omitempty"`
}

// Claim is the on-behalf string for p when the receiving node is a worker.
func (p *Principal) Claim() string {
	if p == nil {
		return ""
	}
	c := claim{Kind: p.Kind, Account: p.AccountID, Username: p.Username, Role: p.Role,
		KeyID: p.KeyID, KeyName: p.KeyName, Caps: p.Caps.Slice(), Grants: p.Grants}
	b, _ := json.Marshal(c)
	return claimPrefix + base64.RawURLEncoding.EncodeToString(b)
}

// IsClaim reports whether an on-behalf string is a claim (see Claim).
func IsClaim(onBehalf string) bool { return strings.HasPrefix(onBehalf, claimPrefix) }

// PrincipalFromClaim rebuilds the caller a member vouched for. via names the
// member (for history: "<member>/<user>").
func PrincipalFromClaim(onBehalf, via string) (*Principal, error) {
	raw, ok := strings.CutPrefix(onBehalf, claimPrefix)
	if !ok {
		return nil, ErrInvalidCredentials
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || len(b) > 64<<10 {
		return nil, ErrInvalidCredentials
	}
	var c claim
	if err := json.Unmarshal(b, &c); err != nil || (c.Kind != "account" && c.Kind != "key") || c.Username == "" {
		return nil, errors.Join(ErrInvalidCredentials, errors.New("malformed claim"))
	}
	for _, x := range c.Caps {
		if _, ok := capKnown[x]; !ok {
			return nil, ErrInvalidCredentials
		}
	}
	p := &Principal{Kind: c.Kind, AccountID: c.Account, Username: via + "/" + c.Username, Role: c.Role,
		KeyID: c.KeyID, KeyName: c.KeyName, Caps: NewCapSet(c.Caps...), Grants: c.Grants}
	if c.Kind == "key" && p.Grants == nil {
		p.Grants = &Grants{}
	}
	return p, nil
}
