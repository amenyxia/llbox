package auth

// Principal is the authenticated identity attached to a request.
type Principal struct {
	Kind      string // "account" | "key"
	AccountID string
	Username  string
	Role      string
	KeyID     string // when Kind == "key"
	KeyName   string
	Caps      CapSet  // effective: role caps, or key caps ∩ owner's current role caps
	Grants    *Grants // when Kind == "key"
}

// Can reports whether the principal holds capability c.
func (p *Principal) Can(c Capability) bool {
	return p != nil && p.Caps.Has(c)
}

// ActorName is the human label used in history: "alice" or "alice/key-name".
func (p *Principal) ActorName() string {
	if p == nil {
		return ""
	}
	if p.Kind == "key" {
		return p.Username + "/" + p.KeyName
	}
	return p.Username
}
