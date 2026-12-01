package hf

import (
	"path"
	"regexp"
	"sort"
	"strings"
)

// Quant is one selectable GGUF variant of a repo: a single file or the full
// set of shards of a split model.
type Quant struct {
	Name     string     `json:"name"`      // "Q4_K_M", "IQ3_XXS", "F16", "BF16", "UD-Q4_K_XL", ...
	Files    []RepoFile `json:"files"`     // all shards (…-00001-of-00003.gguf), sorted, or the single file
	Size     int64      `json:"size"`      // total bytes
	FitsVRAM *bool      `json:"fits_vram"` // set by Annotate
}

// Paths returns the repo paths of the quant's files, suitable for
// DownloadSpec.Include.
func (q Quant) Paths() []string {
	out := make([]string, len(q.Files))
	for i, f := range q.Files {
		out[i] = f.Path
	}
	return out
}

// GGUFRepo is a repo's files organised for the picker.
type GGUFRepo struct {
	Quants []Quant    `json:"quants"` // sorted by total size ascending
	MMProj []RepoFile `json:"mmproj"` // multimodal projector files, sorted by path
	Other  []RepoFile `json:"other"`  // everything that is not a .gguf (README, configs, ...)
}

// quantRe finds a quantisation token delimited by start/end or one of "-_. ".
// "UD-" (Unsloth dynamic) is part of the name. Matching is case-insensitive;
// names are normalised to upper case.
var quantRe = regexp.MustCompile(`(?i)(?:^|[-_.\s])((?:UD-)?(?:` +
	`IQ[1-4]_(?:XXS|XS|NL|S|M)|` +
	`TQ[12]_0|` +
	`MXFP4(?:_MOE)?|` +
	`Q[1-8]_K(?:_(?:XXS|XS|S|M|L|XL))?|` +
	`Q[1-8]_[01]|` +
	`BF16|FP16|FP32|F16|F32` +
	`))(?:$|[-_.\s])`)

var shardRe = regexp.MustCompile(`(?i)^(.*)-(\d{5})-of-(\d{5})\.gguf$`)

// quantFrom extracts a quant name from s, or "".
func quantFrom(s string) string {
	m := quantRe.FindStringSubmatch(s)
	if m == nil {
		return ""
	}
	return strings.ToUpper(m[1])
}

// GroupGGUF organises repo files for the GGUF picker: split shards are joined
// into one Quant (also when they live in a quant-named subfolder such as
// "BF16/"), mmproj files are listed separately, and quants are ordered by
// total size ascending.
func GroupGGUF(files []RepoFile) GGUFRepo {
	var g GGUFRepo
	type group struct {
		q Quant
	}
	groups := map[string]*group{}
	var order []string
	for _, f := range files {
		base := path.Base(f.Path)
		lower := strings.ToLower(base)
		if !strings.HasSuffix(lower, ".gguf") {
			g.Other = append(g.Other, f)
			continue
		}
		if strings.Contains(lower, "mmproj") {
			g.MMProj = append(g.MMProj, f)
			continue
		}
		stem := base[:len(base)-len(".gguf")]
		if m := shardRe.FindStringSubmatch(base); m != nil {
			stem = m[1]
		}
		dir := path.Dir(f.Path)
		name := quantFrom(stem)
		if name == "" {
			// Folder-per-quant layouts (unsloth) may name files without it.
			for d := dir; d != "." && d != "/" && name == ""; d = path.Dir(d) {
				name = quantFrom(path.Base(d))
			}
		}
		if name == "" {
			name = stem
		}
		key := dir + "\x00" + stem
		gr := groups[key]
		if gr == nil {
			gr = &group{q: Quant{Name: name}}
			groups[key] = gr
			order = append(order, key)
		}
		gr.q.Files = append(gr.q.Files, f)
		gr.q.Size += f.Size
	}
	for _, k := range order {
		q := groups[k].q
		sort.Slice(q.Files, func(i, j int) bool { return q.Files[i].Path < q.Files[j].Path })
		g.Quants = append(g.Quants, q)
	}
	sort.SliceStable(g.Quants, func(i, j int) bool {
		a, b := g.Quants[i], g.Quants[j]
		if a.Size != b.Size {
			return a.Size < b.Size
		}
		return a.Name < b.Name
	})
	sort.Slice(g.MMProj, func(i, j int) bool { return g.MMProj[i].Path < g.MMProj[j].Path })
	return g
}

// vramHeadroom is the rough factor for KV cache and compute buffers on top of
// the weights; real needs depend on context size, so this is only a hint.
const vramHeadroom = 1.15

// Annotate sets FitsVRAM on every quant: size*1.15 <= vramBytes. With
// vramBytes <= 0 (unknown or no GPU) FitsVRAM is left nil.
func (g *GGUFRepo) Annotate(vramBytes int64) {
	for i := range g.Quants {
		if vramBytes <= 0 {
			g.Quants[i].FitsVRAM = nil
			continue
		}
		fits := float64(g.Quants[i].Size)*vramHeadroom <= float64(vramBytes)
		g.Quants[i].FitsVRAM = &fits
	}
}
