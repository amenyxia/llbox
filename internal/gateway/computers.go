package gateway

import (
	"context"
	"strings"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/protocol"
)

// Computer is one computer of the mesh as the gateway sees it.
type Computer struct {
	ID     string // mesh node id
	Name   string
	Prefix string // "" = none (an unlinked computer, or one that has none yet)
	Worker bool
	Self   bool // this computer
}

// DirPeer is a current peer and whether it answers.
type DirPeer struct {
	Computer
	Online bool
}

// Directory is this computer and the computers it is linked to, with their
// prefixes. A computer that isn't linked has no prefix and no peers.
type Directory struct {
	Self  Computer
	Peers []DirPeer

	selfNames []string // this node's name and id (for key node grants); nil = no node limits
}

// IsPrefix reports whether s is the prefix of this computer or a peer.
func (d Directory) IsPrefix(s string) bool {
	if s == "" {
		return false
	}
	if d.Self.Prefix == s {
		return true
	}
	for _, p := range d.Peers {
		if p.Prefix == s {
			return true
		}
	}
	return false
}

// Target is the computer a prefixed model name asks for.
type Target struct {
	DirPeer
}

// Parse splits a requested model name. "x:rest" is prefixed exactly when x
// is a computer's prefix; anything else, "qwen3:8b" included, is a plain
// name. Prefixed returns the computer; plain is the name the engine knows.
func (d Directory) Parse(requested string) (t *Target, plain string) {
	i := strings.IndexByte(requested, ':')
	if i <= 0 || i == len(requested)-1 {
		return nil, requested
	}
	head, rest := requested[:i], requested[i+1:]
	if d.Self.Prefix == head {
		return &Target{DirPeer{Computer: d.Self, Online: true}}, rest
	}
	for _, p := range d.Peers {
		if p.Prefix == head {
			return &Target{p}, rest
		}
	}
	return nil, requested
}

// HostedModel is a model route of a computer.
type HostedModel struct {
	Computer Computer
	Route    ModelRoute
}

// directory is the mesh as seen from this node right now.
func (g *Gateway) directory(ctx context.Context) Directory {
	var d Directory
	if g.d.Remote != nil {
		d = g.d.Remote.Directory(ctx)
	}
	d.Self.Self = true
	if g.d.Self != nil {
		d.selfNames = g.d.Self()
		if len(d.selfNames) > 0 && d.Self.Name == "" {
			d.Self.Name = d.selfNames[0]
		}
		if len(d.selfNames) > 1 && d.Self.ID == "" {
			d.Self.ID = d.selfNames[1]
		}
	}
	return d
}

// allowed is the one permission check for model and mount requests, used
// both to route a request and to list what may be requested, so the two
// can't disagree. It says whether p may use model (a plain name; "" for a
// mount) over proto on computer c: the key's node grants must allow the
// computer, and its model patterns the model on it.
func (g *Gateway) allowed(p *auth.Principal, dir Directory, c Computer, model, proto string) bool {
	if p == nil {
		return false
	}
	switch {
	case c.Self && dir.selfNames != nil:
		if !p.AllowsNode(dir.selfNames...) {
			return false
		}
	case !c.Self:
		if !p.AllowsNode(c.Name, c.ID) {
			return false
		}
	}
	if model == "" {
		return true
	}
	if p.Grants == nil || !p.Grants.AllowsModelOn(dir.IsPrefix, c.Prefix, model) {
		return false
	}
	if len(p.Grants.Protocols) == 0 {
		return true
	}
	for _, x := range p.Grants.Protocols {
		if x == proto {
			return true
		}
	}
	return false
}

// visibleModels is what GET /v1/models (or /anthropic/v1/models) lists: the
// plain names at least one computer p may use has, plus, if p may choose
// the computer and this one is linked, every "<prefix>:<model>" it may use.
// Every name it returns is accepted by serveModel, and every name serveModel
// accepts is in it.
func (g *Gateway) visibleModels(ctx context.Context, p *auth.Principal, proto string) []protocol.ModelInfo {
	dir := g.directory(ctx)
	var hosted []HostedModel
	for _, m := range g.routes.get(ctx).Models {
		hosted = append(hosted, HostedModel{Computer: dir.Self, Route: m})
	}
	fwd := forwarded(ctx) != nil
	if g.d.Remote != nil && !fwd {
		hosted = append(hosted, g.d.Remote.Models(ctx)...)
	}
	choose := !fwd && p != nil && p.Grants != nil && p.Grants.CanChooseComputer() && len(dir.Peers) > 0 // linked
	var out []protocol.ModelInfo
	seen := map[string]bool{}
	add := func(name string, h HostedModel) {
		if !seen[name] {
			seen[name] = true
			out = append(out, protocol.ModelInfo{ID: name, OwnedBy: "llbox", Created: h.Route.Created})
		}
	}
	for _, h := range hosted {
		m := h.Route.Model
		if !h.Route.speaks(proto) || !g.allowed(p, dir, h.Computer, m, proto) {
			continue
		}
		// "d:qwen" can't be asked for by that name once d is a prefix: it
		// would mean qwen on d.
		if t, _ := dir.Parse(m); t == nil || fwd {
			add(m, h)
		}
		if choose && h.Computer.Prefix != "" {
			add(h.Computer.Prefix+":"+m, h)
		}
	}
	return out
}

// PreviewModels is the list of model names a key with these grants would
// see, over any protocol it may use: what the key editor shows.
func (g *Gateway) PreviewModels(ctx context.Context, grants auth.Grants) []string {
	p := &auth.Principal{Kind: "key", Grants: &grants}
	seen := map[string]bool{}
	out := []string{}
	for _, proto := range []string{protocol.OpenAI, protocol.Anthropic} {
		for _, m := range g.visibleModels(ctx, p, proto) {
			if !seen[m.ID] {
				seen[m.ID] = true
				out = append(out, m.ID)
			}
		}
	}
	return out
}
