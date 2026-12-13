package models

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/amenyxia/llbox/internal/problem"
)

// familyKey and tagsKey are llbox extensions written by ExportINI so exports
// round-trip: familyKey only when a model's family differs from the ID-derived
// default, and tagsKey only when a model has tags.
const (
	familyKey = "llbox-family"
	tagsKey   = "llbox-tags"
)

// ImportResult summarises an INI import.
type ImportResult struct {
	Created  []string `json:"created"`
	Updated  []string `json:"updated"`
	Warnings []string `json:"warnings"`
}

type iniSection struct {
	name  string
	line  int
	pairs []kv
	lines []int // lines[i] is the line of pairs[i]
}

type kv struct{ k, v string }

// parseINI splits data into sections. Comments (# or ;) and blank lines are
// skipped; "key = value" splits on the first '=' and a bare "key" has value
// "". Sections with the same name are merged in place with a warning.
func parseINI(data []byte) ([]*iniSection, []string) {
	secs, probs := scanINI(data)
	var warns []string
	for _, p := range probs {
		if p.Line > 0 {
			warns = append(warns, fmt.Sprintf("line %d: %s", p.Line, p.Message))
		} else {
			warns = append(warns, p.Message)
		}
	}
	return secs, warns
}

// scanINI is parseINI with each warning as a located problem. A header or
// setting that can't be read is an error; the rest are warnings.
func scanINI(data []byte) ([]*iniSection, []problem.Problem) {
	var secs []*iniSection
	byName := map[string]*iniSection{}
	var probs []problem.Problem
	var cur *iniSection
	sc := bufio.NewScanner(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	n := 0
	for sc.Scan() {
		n++
		raw := sc.Text()
		line := strings.TrimSpace(raw)
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		col := len(raw) - len(strings.TrimLeft(raw, " \t")) + 1
		if line[0] == '[' {
			end := strings.IndexByte(line, ']')
			if end < 0 {
				probs = append(probs, problem.Err(n, col, fmt.Sprintf("malformed section header %q", line)))
				cur = nil
				continue
			}
			name := strings.TrimSpace(line[1:end])
			if s, ok := byName[name]; ok {
				probs = append(probs, problem.Warn(n, col, fmt.Sprintf("duplicate section [%s] merged", name)))
				cur = s
				continue
			}
			cur = &iniSection{name: name, line: n}
			byName[name] = cur
			secs = append(secs, cur)
			continue
		}
		if cur == nil {
			probs = append(probs, problem.Err(n, col, "setting outside any section ignored"))
			continue
		}
		k, v := line, ""
		if i := strings.IndexByte(line, '='); i >= 0 {
			k, v = strings.TrimSpace(line[:i]), strings.TrimSpace(line[i+1:])
		}
		if k == "" || strings.ContainsAny(k, "[]#; \t") {
			probs = append(probs, problem.Err(n, col, fmt.Sprintf("invalid key %q ignored", k)))
			continue
		}
		cur.pairs = append(cur.pairs, kv{k, v})
		cur.lines = append(cur.lines, n)
	}
	if err := sc.Err(); err != nil {
		probs = append(probs, problem.Err(0, 0, "read error: "+err.Error()))
	}
	return secs, probs
}

// settings turns pairs into a canonical-key map; later duplicates win (warned).
func settings(sec *iniSection, cat Canonicalizer, warns *[]string) map[string]string {
	raw := make(map[string]string, len(sec.pairs))
	for _, p := range sec.pairs {
		ck := canon(cat, p.k)
		if _, dup := raw[ck]; dup {
			*warns = append(*warns, fmt.Sprintf("[%s]: %q set more than once; last value wins", sec.name, ck))
		}
		raw[ck] = p.v
	}
	return raw
}

type importedModel struct {
	id      string
	family  string
	tags    []string
	hasTags bool
	files   map[string]string // role -> path
	extra   []File            // shards and other files resolved from hf-repo
	params  map[string]string
}

func parseTags(raw string) []string {
	parts := strings.Split(raw, ",")
	seen := make(map[string]bool, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		t := strings.TrimSpace(p)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

// ImportINI reads a models.ini into installID's layers and models. [*] is the
// install layer, [family.X] a family layer, [tag.X] a tag layer, any other
// section a model whose ID is the section name (invalid IDs are skipped with a
// warning). Keys are canonicalised through cat (nil = identity); values stay
// verbatim. With replace=false, existing models are left alone and existing
// layer keys keep their values; with replace=true they are overwritten (layers
// are replaced wholesale). The import is atomic.
// Paths converts file paths between the stored form (relative to the models
// folder) and absolute paths, for INI import and export. Nil = no conversion.
type Paths struct {
	IsPath func(key string) bool            // a path-type setting
	Rel    func(abs string) (string, bool)  // absolute → relative, ok if inside the models folder
	Abs    func(rel string) (string, error) // relative → absolute
	// HF resolves llama.cpp's hf-repo/hf-file settings ("org/repo:Q4_K_M",
	// optional file) to the files to download, with sources set: the main
	// file first (role model), then extra shards (other) and an mmproj.
	// Nil = not supported here.
	HF func(ctx context.Context, repo, file string) ([]File, error)
}

// hfKeys are llama.cpp's Hugging Face settings (long and short names).
var hfKeys = map[string][]string{
	"repo":       {"hf-repo", "hf", "hfr"},
	"file":       {"hf-file", "hff"},
	"repo-draft": {"hf-repo-draft", "hfd"},
	"file-draft": {"hf-file-draft", "hffd"},
}

// takeHF removes llama.cpp's hf-* settings from kv and returns them.
func takeHF(kv map[string]string) map[string]string {
	out := map[string]string{}
	for name, keys := range hfKeys {
		for _, k := range keys {
			if v, ok := kv[k]; ok {
				delete(kv, k)
				out[name] = strings.TrimSpace(v)
			}
		}
	}
	return out
}

// portable rewrites absolute paths inside the models folder as relative
// ones and warns about those outside it.
func (p *Paths) portable(where string, key, v string, warns *[]string) string {
	if p == nil || p.Rel == nil || !filepath.IsAbs(v) {
		return v
	}
	if r, ok := p.Rel(v); ok {
		return r
	}
	*warns = append(*warns, fmt.Sprintf("%s: %s is outside the models folder, so it won't work on other computers", where, key))
	return v
}

func (p *Paths) portableParams(where string, kv map[string]string, warns *[]string) {
	if p == nil || p.IsPath == nil {
		return
	}
	for k, v := range kv {
		if v != "" && p.IsPath(k) {
			kv[k] = p.portable(where, k, v, warns)
		}
	}
}

// absolute is the reverse of portable, for INI files used outside llbox.
func (p *Paths) absolute(key, v string) string {
	if p == nil || p.Abs == nil || v == "" || filepath.IsAbs(v) || strings.Contains(v, "${{") {
		return v
	}
	if a, err := p.Abs(v); err == nil {
		return a
	}
	return v
}

func (p *Paths) absoluteParams(kv map[string]string) map[string]string {
	if p == nil || p.IsPath == nil {
		return kv
	}
	out := make(map[string]string, len(kv))
	for k, v := range kv {
		if p.IsPath(k) {
			v = p.absolute(k, v)
		}
		out[k] = v
	}
	return out
}

func (s *Store) ImportINI(ctx context.Context, installID string, data []byte, cat Canonicalizer, replace bool, paths *Paths) (*ImportResult, error) {
	if strings.TrimSpace(installID) == "" {
		return nil, &ValidationError{"install_id", "is required"}
	}
	secs, warns := parseINI(data)
	res := &ImportResult{Created: []string{}, Updated: []string{}}
	var install map[string]string
	families := map[string]map[string]string{}
	var famOrder []string
	tags := map[string]map[string]string{}
	var tagOrder []string
	var mods []*importedModel
	for _, sec := range secs {
		kvs := settings(sec, cat, &warns)
		paths.portableParams("["+sec.name+"]", kvs, &warns)
		switch {
		case sec.name == "*":
			install = kvs
		case strings.HasPrefix(sec.name, "family."):
			fam := strings.TrimPrefix(sec.name, "family.")
			if fam == "" || strings.ContainsAny(fam, "/\r\n") {
				warns = append(warns, fmt.Sprintf("line %d: invalid family name in [%s] skipped", sec.line, sec.name))
				continue
			}
			families[fam] = kvs
			famOrder = append(famOrder, fam)
		case strings.HasPrefix(sec.name, "tag."):
			tag := strings.TrimPrefix(sec.name, "tag.")
			if tag == "" || strings.ContainsAny(tag, "/\r\n") {
				warns = append(warns, fmt.Sprintf("line %d: invalid tag name in [%s] skipped", sec.line, sec.name))
				continue
			}
			tags[tag] = kvs
			tagOrder = append(tagOrder, tag)
		default:
			if !ValidID(sec.name) {
				warns = append(warns, fmt.Sprintf("line %d: invalid model id [%s] skipped", sec.line, sec.name))
				continue
			}
			im := &importedModel{id: sec.name, files: map[string]string{}, params: map[string]string{}}
			for k, v := range kvs {
				switch {
				case k == "model":
					im.files[RoleModel] = paths.portable("["+sec.name+"]", k, v, &warns)
				case k == "mmproj":
					im.files[RoleMMProj] = paths.portable("["+sec.name+"]", k, v, &warns)
				case k == "model-draft" || k == "md":
					im.files[RoleDraft] = paths.portable("["+sec.name+"]", k, v, &warns)
				case k == familyKey:
					im.family = v
				case k == tagsKey:
					im.tags = parseTags(v)
					im.hasTags = true
				case strings.HasPrefix(k, "cost."):
					warns = append(warns, fmt.Sprintf("[%s]: skipped legacy pricing key %q (configure pricing under Settings → Pricing)", sec.name, k))
				default:
					im.params[k] = v
				}
			}
			if hfs := takeHF(im.params); len(hfs) > 0 {
				im.resolveHF(ctx, paths, hfs, &warns)
			}
			if im.files[RoleModel] == "" {
				warns = append(warns, fmt.Sprintf("[%s]: no model file set", sec.name))
			}
			mods = append(mods, im)
		}
	}
	err := s.inTx(ctx, func(q execer) error {
		put := func(scope string, p map[string]string) error {
			if len(p) == 0 {
				return nil
			}
			if err := validateParams(scope, p); err != nil {
				return err
			}
			if !replace {
				cur, err := getLayer(ctx, q, scope)
				if err != nil {
					return err
				}
				for k, v := range p {
					if _, ok := cur[k]; !ok {
						cur[k] = v
					}
				}
				p = cur
			}
			return setLayer(ctx, q, scope, p)
		}
		if err := put(InstallScope(installID), install); err != nil {
			return err
		}
		for _, fam := range famOrder {
			if err := put(FamilyScope(installID, fam), families[fam]); err != nil {
				return err
			}
		}
		for _, tag := range tagOrder {
			if err := put(TagScope(installID, tag), tags[tag]); err != nil {
				return err
			}
		}
		for _, im := range mods {
			var files []File
			for _, role := range []string{RoleModel, RoleMMProj, RoleDraft} {
				if p := im.files[role]; p != "" {
					files = append(files, File{Path: p, Role: role})
				}
			}
			files = append(files, im.extra...)
			existing, err := getModel(ctx, q, im.id)
			switch {
			case err == nil && existing.InstallID != installID:
				warns = append(warns, fmt.Sprintf("[%s]: id already used by install %q; skipped", im.id, existing.InstallID))
			case err == nil && !replace:
				warns = append(warns, fmt.Sprintf("[%s]: already exists; skipped", im.id))
			case err == nil:
				existing.Files = files
				existing.Params = im.params
				if im.family != "" {
					existing.Family = im.family
				} else {
					existing.Family = DefaultFamily(im.id)
				}
				if im.hasTags {
					existing.Tags = im.tags
				}
				if err := existing.normalize(); err != nil {
					return fmt.Errorf("[%s]: %w", im.id, err)
				}
				if err := saveModel(ctx, q, existing); err != nil {
					return err
				}
				res.Updated = append(res.Updated, im.id)
			case err == ErrNotFound:
				m := Model{ID: im.id, InstallID: installID, Family: im.family, Tags: im.tags, Files: files, Params: im.params}
				if err := m.normalize(); err != nil {
					return fmt.Errorf("[%s]: %w", im.id, err)
				}
				if err := insertModel(ctx, q, &m); err != nil {
					return err
				}
				res.Created = append(res.Created, im.id)
			default:
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	res.Warnings = warns
	if res.Warnings == nil {
		res.Warnings = []string{}
	}
	return res, nil
}

// resolveHF turns llama.cpp's hf-repo/hf-file (and -draft) settings into
// downloadable files. Files set explicitly win.
func (im *importedModel) resolveHF(ctx context.Context, paths *Paths, hfs map[string]string, warns *[]string) {
	where := "[" + im.id + "]"
	if paths == nil || paths.HF == nil {
		*warns = append(*warns, where+": hf-repo can't be resolved here; set model = hf://org/repo/file instead")
		return
	}
	add := func(repo, file, role string) {
		if repo == "" {
			return
		}
		fs, err := paths.HF(ctx, repo, file)
		if err != nil {
			*warns = append(*warns, fmt.Sprintf("%s: %s: %v", where, repo, err))
			return
		}
		for i, f := range fs {
			switch {
			case i == 0 && im.files[role] == "":
				im.files[role] = f.Source
			case i == 0:
				// an explicit file wins
			case f.Role == RoleMMProj && role == RoleModel && im.files[RoleMMProj] == "":
				im.files[RoleMMProj] = f.Source
			case f.Role == RoleOther:
				im.extra = append(im.extra, File{Path: f.Source, Role: RoleOther})
			}
		}
	}
	add(hfs["repo"], hfs["file"], RoleModel)
	add(hfs["repo-draft"], hfs["file-draft"], RoleDraft)
}

func writeParams(b *bytes.Buffer, p map[string]string) {
	keys := make([]string, 0, len(p))
	for k := range p {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if p[k] == "" {
			fmt.Fprintf(b, "%s\n", k)
		} else {
			fmt.Fprintf(b, "%s = %s\n", k, p[k])
		}
	}
}

// ExportINI renders installID's layers and models as a models.ini: [*] from
// the install layer, [family.X] sections, [tag.X] sections, then one section
// per model with model/mmproj/model-draft lines for its files followed by
// params. Ordering is deterministic and the output round-trips through
// ImportINI. Files with role "other" and additional files of a role already
// written have no INI form and are omitted.
//
// With paths set, relative paths are written as absolute ones (for running
// llama-server directly); otherwise the file stays portable.
func (s *Store) ExportINI(ctx context.Context, installID string, paths *Paths) ([]byte, error) {
	var b bytes.Buffer
	section := func(name string) {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "[%s]\n", name)
	}
	inst, err := getLayer(ctx, s.db, InstallScope(installID))
	if err != nil {
		return nil, err
	}
	if len(inst) > 0 {
		section("*")
		writeParams(&b, paths.absoluteParams(inst))
	}
	for _, kind := range []struct{ scopePrefix, iniPrefix string }{
		{FamilyScope(installID, ""), "family."},
		{TagScope(installID, ""), "tag."},
	} {
		layers, err := s.ListLayers(ctx, kind.scopePrefix)
		if err != nil {
			return nil, err
		}
		for _, l := range layers {
			section(kind.iniPrefix + strings.TrimPrefix(l.Scope, kind.scopePrefix))
			writeParams(&b, paths.absoluteParams(l.Params))
		}
	}
	ms, err := s.List(ctx, installID)
	if err != nil {
		return nil, err
	}
	for _, m := range ms {
		section(m.ID)
		done := map[string]bool{}
		for _, role := range []struct{ role, key string }{{RoleModel, "model"}, {RoleMMProj, "mmproj"}, {RoleDraft, "model-draft"}} {
			for _, f := range m.Files {
				if f.Role == role.role && !done[role.role] {
					done[role.role] = true
					v := paths.absolute(role.key, f.Path)
					if f.Source != "" && paths == nil {
						v = f.Source // portable: downloads itself where it's imported
					}
					fmt.Fprintf(&b, "%s = %s\n", role.key, v)
				}
			}
		}
		if m.Family != DefaultFamily(m.ID) {
			fmt.Fprintf(&b, "%s = %s\n", familyKey, m.Family)
		}
		if len(m.Tags) > 0 {
			fmt.Fprintf(&b, "%s = %s\n", tagsKey, strings.Join(m.Tags, ", "))
		}
		writeParams(&b, paths.absoluteParams(m.Params))
	}
	return b.Bytes(), nil
}

// CheckINI reads a models.ini without importing it: the ids of the models it
// describes (the "[*]", "[family.x]" and "[tag.x]" sections aren't models) and
// anything in it that would be skipped.
func CheckINI(data []byte) (ids []string, warnings []string) {
	secs, warns := parseINI(data)
	ids = []string{}
	for _, sec := range secs {
		switch {
		case sec.name == "*" || strings.HasPrefix(sec.name, "family.") || strings.HasPrefix(sec.name, "tag."):
		case ValidID(sec.name):
			ids = append(ids, sec.name)
		default:
			warns = append(warns, fmt.Sprintf("line %d: invalid model id [%s] skipped", sec.line, sec.name))
		}
	}
	return ids, warns
}

// CheckINIProblems is CheckINI with every problem located: what can't be
// read, and what would be skipped or probably isn't meant (a model with no
// file, a setting given twice). The editor marks these at their lines.
func CheckINIProblems(data []byte) (ids []string, probs []problem.Problem) {
	secs, probs := scanINI(data)
	ids = []string{}
	hfKey := map[string]bool{}
	for _, names := range hfKeys {
		for _, k := range names {
			hfKey[k] = true
		}
	}
	for _, sec := range secs {
		seen := map[string]int{}
		hasFile := false
		for i, p := range sec.pairs {
			line := sec.lines[i]
			if first, dup := seen[p.k]; dup {
				probs = append(probs, problem.Warn(line, 1, fmt.Sprintf("%q is set twice in [%s] (first on line %d); the last one wins", p.k, sec.name, first)))
			}
			seen[p.k] = line
			if p.k == "model" || p.k == "m" || hfKey[p.k] {
				hasFile = true
			}
		}
		switch {
		case sec.name == "*":
		case strings.HasPrefix(sec.name, "family."):
			if fam := strings.TrimPrefix(sec.name, "family."); fam == "" || strings.ContainsAny(fam, "/\r\n") {
				probs = append(probs, problem.Warn(sec.line, 1, fmt.Sprintf("[%s] isn't a usable family name, so it's skipped", sec.name)))
			}
		case strings.HasPrefix(sec.name, "tag."):
			if tag := strings.TrimPrefix(sec.name, "tag."); tag == "" || strings.ContainsAny(tag, "/\r\n") {
				probs = append(probs, problem.Warn(sec.line, 1, fmt.Sprintf("[%s] isn't a usable tag name, so it's skipped", sec.name)))
			}
		case ValidID(sec.name):
			ids = append(ids, sec.name)
			if !hasFile {
				probs = append(probs, problem.Warn(sec.line, 1, fmt.Sprintf("[%s] has no model file (set model = … or hf-repo = …)", sec.name)))
			}
		default:
			probs = append(probs, problem.Warn(sec.line, 1, fmt.Sprintf("[%s] isn't a usable model name, so it's skipped", sec.name)))
		}
	}
	sort.SliceStable(probs, func(i, j int) bool { return probs[i].Line < probs[j].Line })
	return ids, probs
}
