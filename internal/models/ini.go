package models

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"sort"
	"strings"
)

// familyKey is an llbox extension written by ExportINI only when a model's
// family differs from the ID-derived default, so exports round-trip.
const familyKey = "llbox-family"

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
}

type kv struct{ k, v string }

// parseINI splits data into sections. Comments (# or ;) and blank lines are
// skipped; "key = value" splits on the first '=' and a bare "key" has value
// "". Sections with the same name are merged in place with a warning.
func parseINI(data []byte) ([]*iniSection, []string) {
	var secs []*iniSection
	byName := map[string]*iniSection{}
	var warns []string
	var cur *iniSection
	sc := bufio.NewScanner(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			end := strings.IndexByte(line, ']')
			if end < 0 {
				warns = append(warns, fmt.Sprintf("line %d: malformed section header %q", n, line))
				cur = nil
				continue
			}
			name := strings.TrimSpace(line[1:end])
			if s, ok := byName[name]; ok {
				warns = append(warns, fmt.Sprintf("line %d: duplicate section [%s] merged", n, name))
				cur = s
				continue
			}
			cur = &iniSection{name: name, line: n}
			byName[name] = cur
			secs = append(secs, cur)
			continue
		}
		if cur == nil {
			warns = append(warns, fmt.Sprintf("line %d: setting outside any section ignored", n))
			continue
		}
		k, v := line, ""
		if i := strings.IndexByte(line, '='); i >= 0 {
			k, v = strings.TrimSpace(line[:i]), strings.TrimSpace(line[i+1:])
		}
		if k == "" || strings.ContainsAny(k, "[]#; \t") {
			warns = append(warns, fmt.Sprintf("line %d: invalid key %q ignored", n, k))
			continue
		}
		cur.pairs = append(cur.pairs, kv{k, v})
	}
	if err := sc.Err(); err != nil {
		warns = append(warns, "read error: "+err.Error())
	}
	return secs, warns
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
	id     string
	family string
	files  map[string]string // role -> path
	params map[string]string
}

// ImportINI reads a models.ini into installID's layers and models. [*] is the
// install layer, [family.X] a family layer, any other section a model whose
// ID is the section name (invalid IDs are skipped with a warning). Keys are
// canonicalised through cat (nil = identity); values stay verbatim. With
// replace=false, existing models are left alone and existing layer keys keep
// their values; with replace=true they are overwritten (layers are replaced
// wholesale). The import is atomic.
func (s *Store) ImportINI(ctx context.Context, installID string, data []byte, cat Canonicalizer, replace bool) (*ImportResult, error) {
	if strings.TrimSpace(installID) == "" {
		return nil, &ValidationError{"install_id", "is required"}
	}
	secs, warns := parseINI(data)
	res := &ImportResult{Created: []string{}, Updated: []string{}}
	var install map[string]string
	families := map[string]map[string]string{}
	var famOrder []string
	var mods []*importedModel
	for _, sec := range secs {
		kvs := settings(sec, cat, &warns)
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
		default:
			if !ValidID(sec.name) {
				warns = append(warns, fmt.Sprintf("line %d: invalid model id [%s] skipped", sec.line, sec.name))
				continue
			}
			im := &importedModel{id: sec.name, files: map[string]string{}, params: map[string]string{}}
			for k, v := range kvs {
				switch {
				case k == "model":
					im.files[RoleModel] = v
				case k == "mmproj":
					im.files[RoleMMProj] = v
				case k == "model-draft" || k == "md":
					im.files[RoleDraft] = v
				case k == familyKey:
					im.family = v
				default:
					im.params[k] = v
				}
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
		for _, im := range mods {
			var files []File
			for _, role := range []string{RoleModel, RoleMMProj, RoleDraft} {
				if p := im.files[role]; p != "" {
					files = append(files, File{Path: p, Role: role})
				}
			}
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
				if err := existing.normalize(); err != nil {
					return fmt.Errorf("[%s]: %w", im.id, err)
				}
				if err := saveModel(ctx, q, existing); err != nil {
					return err
				}
				res.Updated = append(res.Updated, im.id)
			case err == ErrNotFound:
				m := Model{ID: im.id, InstallID: installID, Family: im.family, Files: files, Params: im.params}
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
// the install layer, [family.X] sections, then one section per model with
// model/mmproj/model-draft lines for its files followed by params. Ordering
// is deterministic and the output round-trips through ImportINI. Files with
// role "other" and additional files of a role already written have no INI
// form and are omitted.
func (s *Store) ExportINI(ctx context.Context, installID string) ([]byte, error) {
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
		writeParams(&b, inst)
	}
	prefix := "family:" + installID + "/"
	rows, err := s.db.QueryContext(ctx, `SELECT scope FROM param_layers WHERE substr(scope, 1, ?) = ? ORDER BY scope`, len(prefix), prefix)
	if err != nil {
		return nil, err
	}
	var scopes []string
	for rows.Next() {
		var sc string
		if err := rows.Scan(&sc); err != nil {
			rows.Close()
			return nil, err
		}
		scopes = append(scopes, sc)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, sc := range scopes {
		p, err := getLayer(ctx, s.db, sc)
		if err != nil {
			return nil, err
		}
		section("family." + strings.TrimPrefix(sc, prefix))
		writeParams(&b, p)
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
					fmt.Fprintf(&b, "%s = %s\n", role.key, f.Path)
				}
			}
		}
		if m.Family != DefaultFamily(m.ID) {
			fmt.Fprintf(&b, "%s = %s\n", familyKey, m.Family)
		}
		writeParams(&b, m.Params)
	}
	return b.Bytes(), nil
}
