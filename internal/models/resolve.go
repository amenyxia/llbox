package models

import (
	"context"
	"sort"
)

// Effective is one resolved parameter with its provenance.
type Effective struct {
	Key        string   `json:"key"`
	Value      string   `json:"value"`
	Source     string   `json:"source"`               // install | family | tag:<name> | model | profile:<name> | request
	Overridden []string `json:"overridden,omitempty"` // lower layers that set the key too (their Source labels, lowest first)
}

type namedLayer struct {
	source string
	params map[string]string
}

// canonLayer canonicalises keys in deterministic order: aliases are applied
// first (sorted), then keys already canonical, so a canonical spelling wins
// over an alias of the same parameter in the same layer.
func canonLayer(c Canonicalizer, p map[string]string) (keys []string, out map[string]string) {
	raw := make([]string, 0, len(p))
	for k := range p {
		raw = append(raw, k)
	}
	sort.Strings(raw)
	out = make(map[string]string, len(p))
	apply := func(wantCanonical bool) {
		for _, k := range raw {
			ck := canon(c, k)
			if (ck == k) != wantCanonical {
				continue
			}
			if _, seen := out[ck]; !seen {
				keys = append(keys, ck)
			}
			out[ck] = p[k]
		}
	}
	apply(false)
	apply(true)
	sort.Strings(keys)
	return keys, out
}

// Resolve merges layers for m, lowest precedence first: install, family,
// tag:<tag> (for each tag in m.Tags in order), model, profile (the install's
// active profile unless profile != ""), then request. Keys are canonicalised
// through cat (nil = identity) and returned in order of first appearance
// across layers.
func (s *Store) Resolve(ctx context.Context, m *Model, cat Canonicalizer, profile string, request map[string]string) ([]Effective, error) {
	if profile == "" {
		p, err := s.ActiveProfile(ctx, m.InstallID)
		if err != nil {
			return nil, err
		}
		profile = p
	}
	var layers []namedLayer
	for _, l := range []struct{ src, scope string }{
		{"install", InstallScope(m.InstallID)},
		{"family", FamilyScope(m.InstallID, m.Family)},
	} {
		p, err := getLayer(ctx, s.db, l.scope)
		if err != nil {
			return nil, err
		}
		layers = append(layers, namedLayer{l.src, p})
	}
	for _, tag := range m.Tags {
		if tag == "" {
			continue
		}
		p, err := getLayer(ctx, s.db, TagScope(m.InstallID, tag))
		if err != nil {
			return nil, err
		}
		layers = append(layers, namedLayer{"tag:" + tag, p})
	}
	layers = append(layers, namedLayer{"model", m.Params})
	if profile != "" {
		p, err := getLayer(ctx, s.db, ProfileScope(profile))
		if err != nil {
			return nil, err
		}
		layers = append(layers, namedLayer{"profile:" + profile, p})
	}
	layers = append(layers, namedLayer{"request", request})
	return mergeLayers(cat, layers), nil
}

func mergeLayers(cat Canonicalizer, layers []namedLayer) []Effective {
	out := []Effective{}
	idx := map[string]int{}
	for _, l := range layers {
		keys, vals := canonLayer(cat, l.params)
		for _, k := range keys {
			i, ok := idx[k]
			if !ok {
				idx[k] = len(out)
				out = append(out, Effective{Key: k, Value: vals[k], Source: l.source})
				continue
			}
			out[i].Overridden = append(out[i].Overridden, out[i].Source)
			out[i].Value, out[i].Source = vals[k], l.source
		}
	}
	return out
}
