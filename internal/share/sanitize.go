package share

import (
	"regexp"
	"sort"
	"strings"

	"github.com/amenyxia/llbox/internal/models"
)

// secretWords are key-name segments that mark a parameter as a credential.
var secretWords = map[string]bool{
	"token": true, "tokens": true, "key": true, "keys": true, "apikey": true, "secret": true, "secrets": true,
	"password": true, "passwd": true, "pwd": true, "passphrase": true, "auth": true, "authorization": true,
	"credential": true, "credentials": true, "bearer": true, "cookie": true, "hft": true, "jwt": true,
}

var segSplit = regexp.MustCompile(`[^a-z0-9]+`)

// SecretName reports whether a parameter or variable name looks like it
// holds a credential (api-key, hf-token, SSL_KEY_FILE, ...).
func SecretName(name string) bool {
	lower := strings.ToLower(name)
	for _, seg := range segSplit.Split(lower, -1) {
		if secretWords[seg] {
			return true
		}
	}
	// camelCase and glued forms: apiKey, HFToken, accesstoken.
	for _, w := range []string{"apikey", "token", "secret", "password", "passwd"} {
		if strings.Contains(lower, w) {
			return true
		}
	}
	return false
}

var (
	// Well-known credential shapes.
	tokenShapes = regexp.MustCompile(`(?i)\b(?:llb_[A-Za-z0-9_-]{20,}|hf_[A-Za-z0-9]{16,}|sk-[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|` +
		`AKIA[0-9A-Z]{16}|xox[abprs]-[A-Za-z0-9-]{10,}|AIza[0-9A-Za-z_-]{30,}|eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]*|glpat-[A-Za-z0-9_-]{16,})`)
	bearerRe  = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{12,}`)
	secretRef = regexp.MustCompile(`(?i)(\$\{?\s*secrets?[.:_ ]|\{\{\s*secrets?[.:_ ]|\bsecret:|\bsecrets://|\$\{?[A-Za-z0-9_]*(?:TOKEN|KEY|SECRET|PASSWORD|PASSWD|CREDENTIAL)[A-Za-z0-9_]*\}?)`)
	// longRandom: 32+ chars of base64/hex alphabet with digits and letters.
	longRandom = regexp.MustCompile(`^[A-Za-z0-9+/=]{32,}$`)
	hexRe      = regexp.MustCompile(`^[0-9a-f]{32,}$`)
	winDrive   = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
	// absPathInText finds absolute paths inside prose (notes). The path must
	// start a word so URLs (https://host/x) are left alone.
	// homeDir finds a home folder prefix (which names the user) anywhere.
	homeDir       = regexp.MustCompile(`(?i)(?:/home|/Users|[A-Z]:[\\/](?:Users|Documents and Settings))[\\/][^\\/\s"'` + "`" + `),:\]]+`)
	absPathInText = regexp.MustCompile("(^|[\\s\"'(\\[=,])((?:~|[A-Za-z]:)?[\\\\/][^\\s\"')\\],]*[\\\\/][^\\s\"')\\],]*|~[^\\s\"')\\],]*)")
)

const redacted = "[redacted]"

// LooksLikeToken reports whether v is shaped like a credential.
func LooksLikeToken(v string) bool {
	v = strings.TrimSpace(v)
	if tokenShapes.MatchString(v) || bearerRe.MatchString(v) {
		return true
	}
	if longRandom.MatchString(v) {
		var digit, lower, upper bool
		for _, r := range v {
			switch {
			case r >= '0' && r <= '9':
				digit = true
			case r >= 'a' && r <= 'z':
				lower = true
			case r >= 'A' && r <= 'Z':
				upper = true
			}
		}
		if digit && lower && upper {
			return true
		}
		if digit && !upper && hexRe.MatchString(v) {
			return true
		}
	}
	return false
}

// IsAbsPath reports whether s is an absolute local path in POSIX, home
// (~), Windows drive or UNC form.
func IsAbsPath(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	return s[0] == '/' || s == "~" || strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `~\`) ||
		strings.HasPrefix(s, `\\`) || winDrive.MatchString(s)
}

// BaseName returns the last path element, treating both / and \ as
// separators regardless of the host OS.
func BaseName(p string) string {
	p = strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(p), `\`, "/"), "/")
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		p = p[i+1:]
	}
	p = strings.TrimPrefix(p, "~")
	if p == "" || p == "." || p == ".." {
		return ""
	}
	return p
}

// cleanValue sanitizes one parameter value; ok=false means drop the param.
func cleanValue(v string) (string, bool) {
	if secretRef.MatchString(v) || LooksLikeToken(v) {
		return "", false
	}
	if IsAbsPath(v) {
		if b := BaseName(v); b != "" {
			return b, true
		}
		return "", false
	}
	return v, true
}

func cleanParams(owner string, p map[string]string, notes *[]string) map[string]string {
	if len(p) == 0 {
		return nil
	}
	out := make(map[string]string, len(p))
	for k, v := range p {
		if SecretName(k) {
			*notes = append(*notes, owner+": removed "+k+" (looks like a secret)")
			continue
		}
		nv, ok := cleanValue(v)
		if !ok {
			*notes = append(*notes, owner+": removed "+k+" (value looks like a secret)")
			continue
		}
		if nv != v {
			*notes = append(*notes, owner+": "+k+" path shortened to a file name")
		}
		out[k] = nv
	}
	return out
}

func redactTokens(s string) string {
	s = tokenShapes.ReplaceAllString(s, redacted)
	return bearerRe.ReplaceAllString(s, "Bearer "+redacted)
}

// leaks reports whether a short label carries a credential or a local path.
func leaks(s string) bool {
	return LooksLikeToken(s) || redactTokens(s) != s || IsAbsPath(s) || homeDir.MatchString(s)
}

// cleanText redacts credential shapes and absolute paths in free text.
func cleanText(s string) string {
	s = redactTokens(s)
	return absPathInText.ReplaceAllStringFunc(s, func(m string) string {
		sub := absPathInText.FindStringSubmatch(m)
		if len(sub) < 3 || !IsAbsPath(sub[2]) {
			return m
		}
		return sub[1] + BaseName(sub[2])
	})
}

// Sanitize strips what must not leave the node: parameters that are or
// reference secrets, token-shaped values anywhere, and local absolute paths
// (reduced to base names). It edits b in place and returns a human-readable
// list of what it changed.
func Sanitize(b *Bundle) []string {
	var notes []string
	if cleaned := redactTokens(b.Recipe); cleaned != b.Recipe {
		b.Recipe = cleaned
		notes = append(notes, "recipe: credential-like text redacted")
	}
	// Recipes are kept working, so paths aren't shortened; only the home
	// folder (which names the user) is replaced.
	if cleaned := homeDir.ReplaceAllString(b.Recipe, "~"); cleaned != b.Recipe {
		b.Recipe = cleaned
		notes = append(notes, "recipe: home folder paths replaced with ~")
	}
	b.Note = cleanText(b.Note)
	for i := range b.Models {
		m := &b.Models[i]
		m.Notes = cleanText(m.Notes)
		m.Params = cleanParams("model "+m.ID, m.Params, &notes)
		// Names and tags can't hold "[redacted]": drop what leaks instead.
		if leaks(m.Name) {
			m.Name = m.ID
			notes = append(notes, "model "+m.ID+": name removed (looked like a credential or path)")
		}
		if leaks(m.Family) {
			m.Family = ""
			notes = append(notes, "model "+m.ID+": family removed (looked like a credential or path)")
		}
		tags := m.Tags[:0:0]
		for _, t := range m.Tags {
			if leaks(t) {
				notes = append(notes, "model "+m.ID+": a tag was removed (looked like a credential or path)")
				continue
			}
			tags = append(tags, t)
		}
		if len(m.Tags) > 0 {
			m.Tags = tags
		}
		for j := range m.Files {
			f := &m.Files[j]
			if !relPath(f.Name) {
				f.Name = BaseName(f.Name)
			}
			if IsAbsPath(f.File) {
				f.File = BaseName(f.File)
			}
			f.File = redactTokens(f.File)
			f.Repo = redactTokens(f.Repo)
		}
	}
	if len(b.Profiles) > 0 {
		names := make([]string, 0, len(b.Profiles))
		for n := range b.Profiles {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			p := cleanParams("profile "+n, b.Profiles[n], &notes)
			if len(p) == 0 {
				delete(b.Profiles, n)
			} else {
				b.Profiles[n] = p
			}
		}
		if len(b.Profiles) == 0 {
			b.Profiles = nil
		}
	}
	return notes
}

// FromModels converts stored models (and optional profile layers) into
// bundle form: files keep their place in the models folder (absolute paths,
// which may name the owner, become base names) and their Hugging Face
// origin; then Sanitize is applied by the caller.
func FromModels(list []models.Model) []ModelConfig {
	out := make([]ModelConfig, 0, len(list))
	for _, m := range list {
		mc := ModelConfig{ID: m.ID, Name: m.Name, Family: m.Family, Params: m.Params, Tags: m.Tags, Notes: m.Notes}
		for _, f := range m.Files {
			ref := FileRef{Name: f.Path, Role: f.Role}
			if !relPath(ref.Name) {
				ref.Name = BaseName(f.Path)
			}
			if src, err := models.ParseHFSource(f.Source); err == nil {
				ref.Repo, ref.File, ref.Revision = src.Repo, src.File, src.Revision
			}
			if ref.Name != "" {
				mc.Files = append(mc.Files, ref)
			}
		}
		out = append(out, mc)
	}
	return out
}
