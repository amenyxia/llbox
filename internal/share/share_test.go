package share

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/store"
)

const testRecipe = `recipe: 1
id: demo
name: Demo
version: 1.0.0
kind: service
description: demo
binary: demo
launch:
  run: ["${{ binary }}"]
`

func sampleBundle() *Bundle {
	return &Bundle{
		Version: 1, Kind: KindBundle, Recipe: testRecipe, Note: "hello",
		Models: []ModelConfig{{
			ID: "Qwen3-8B", Name: "Qwen3 8B", Params: map[string]string{"ctx-size": "8192", "ngl": "99"},
			Files: []FileRef{{Name: "q.gguf", Role: "model"}},
		}},
	}
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	b := sampleBundle()
	code, err := Encode(b)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(code, "llbox1:") || strings.ContainsAny(code, "+/= \n") {
		t.Fatalf("bad code %q", code)
	}
	got, err := Decode(code)
	if err != nil {
		t.Fatal(err)
	}
	if got.Models[0].Params["ctx-size"] != "8192" || got.Kind != KindBundle || got.Recipe != testRecipe {
		t.Fatalf("round trip: %+v", got)
	}
	// Chat apps wrap lines and add padding.
	wrapped := code[:20] + "\n  " + code[20:] + "=="
	if _, err := Decode(wrapped); err != nil {
		t.Fatalf("wrapped: %v", err)
	}
}

func rawCode(raw []byte) string {
	var buf bytes.Buffer
	zw, _ := flate.NewWriter(&buf, flate.BestCompression)
	zw.Write(raw)
	zw.Close()
	return CodePrefix + base64.RawURLEncoding.EncodeToString(buf.Bytes())
}

func TestDecodeRejects(t *testing.T) {
	bomb := rawCode(bytes.Repeat([]byte(" "), 40<<20)) // tiny code, huge expansion
	if len(bomb) > 1<<20 {
		t.Fatalf("test bomb not small: %d", len(bomb))
	}
	valid, _ := json.Marshal(sampleBundle())
	for name, in := range map[string]string{
		"empty":        "",
		"no prefix":    "abc",
		"bad base64":   "llbox1:!!!!",
		"not deflate":  "llbox1:" + base64.RawURLEncoding.EncodeToString([]byte("plain text, not deflate")),
		"bomb":         bomb,
		"bad json":     rawCode([]byte("{nope")),
		"unknown key":  rawCode([]byte(`{"version":1,"kind":"recipe","evil":1}`)),
		"bad version":  rawCode([]byte(`{"version":2,"kind":"recipe"}`)),
		"bad kind":     rawCode([]byte(`{"version":1,"kind":"x"}`)),
		"recipe junk":  rawCode([]byte(`{"version":1,"kind":"recipe","recipe":"not: a recipe"}`)),
		"bad model id": rawCode([]byte(`{"version":1,"kind":"model","models":[{"id":"../x"}]}`)),
		"path in file": rawCode([]byte(`{"version":1,"kind":"model","models":[{"id":"a","files":[{"name":"/etc/passwd","role":"model"}]}]}`)),
		"newline val":  rawCode([]byte(`{"version":1,"kind":"model","models":[{"id":"a","params":{"k":"a\nb"}}]}`)),
	} {
		if _, err := Decode(in); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
	if _, err := Decode(rawCode(valid)); err != nil {
		t.Fatalf("valid: %v", err)
	}
}

func TestParseForms(t *testing.T) {
	code, _ := Encode(sampleBundle())
	y, _ := sampleBundle().YAML()
	for name, in := range map[string]string{"code": code, "bundle yaml": string(y), "bare recipe": testRecipe, "padded code": "\n  " + code + "\n"} {
		b, err := Parse(in)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if b.Recipe == "" {
			t.Errorf("%s: no recipe", name)
		}
	}
	if b, _ := Parse(testRecipe); b.Kind != KindRecipe {
		t.Fatalf("bare recipe kind %q", b.Kind)
	}
	for name, in := range map[string]string{
		"empty": "", "scalar": "hello", "list": "- a", "unknown field": "version: 1\nkind: recipe\nrecipe: x\nzzz: 1",
		"bad recipe": "id: x", "huge": strings.Repeat("a", MaxInput+1),
	} {
		if _, err := Parse(in); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestSecretName(t *testing.T) {
	for k, want := range map[string]bool{
		"api-key": true, "hf-token": true, "HF_TOKEN": true, "hft": true, "ssl-key-file": true, "apiKey": true,
		"password": true, "access_token": true, "Authorization": true, "client-secret": true,
		"ctx-size": false, "ngl": false, "cache-type-k": false, "top-k": false, "hf-repo": false, "n-keep": false, "keep": false,
	} {
		if got := SecretName(k); got != want {
			t.Errorf("SecretName(%q) = %v, want %v", k, got, want)
		}
	}
}

func TestLooksLikeToken(t *testing.T) {
	for v, want := range map[string]bool{
		"hf_abcdefghijklmnopqrstuvwxyz123456":         true,
		"sk-abcdefghijklmnopqrstuvwxyz":               true,
		"ghp_abcdefghijklmnopqrstuvwxyz0123456789":    true,
		"eyJhbGciOiJIUzI1.eyJzdWIiOiIxMjM0NTY.abcdef": true,
		"Bearer abcdefghijklmnop":                     true,
		"AKIAABCDEFGHIJKLMNOP":                        true,
		"9f2c4e1a7b3d5c8e0f1a2b3c4d5e6f708192a3b4":    true,
		"aB3dE5gH7jK9mN1pQ3sT5vW7yZ9bD1fH3":           true,
		"Qwen3-30B-A3B-Instruct-2507-UD-Q4_K_XL":      false,
		"8192":                                        false,
		"auto":                                        false,
		"q8_0":                                        false,
		"hf_short":                                    false,
		"0.7":                                         false,
	} {
		if got := LooksLikeToken(v); got != want {
			t.Errorf("LooksLikeToken(%q) = %v, want %v", v, got, want)
		}
	}
}

func TestPaths(t *testing.T) {
	for in, want := range map[string]string{
		"/home/alice/models/q.gguf": "q.gguf", "~/models/q.gguf": "q.gguf", `C:\Users\r\m\q.gguf`: "q.gguf",
		`c:/m/q.gguf`: "q.gguf", `\\nas\share\q.gguf`: "q.gguf", "/models/": "models", "/": "", "~": "",
	} {
		if !IsAbsPath(in) {
			t.Errorf("IsAbsPath(%q) false", in)
		}
		if got := BaseName(in); got != want {
			t.Errorf("BaseName(%q) = %q, want %q", in, got, want)
		}
	}
	for _, in := range []string{"", "q.gguf", "models/q.gguf", "8192", "https://x/y", "a:b", "-1"} {
		if IsAbsPath(in) {
			t.Errorf("IsAbsPath(%q) true", in)
		}
	}
}

func TestSanitize(t *testing.T) {
	b := &Bundle{
		Version: 1, Kind: KindBundle,
		Recipe: testRecipe + "# token hf_abcdefghijklmnopqrstuvwxyz123456\n# path /usr/local/bin is kept\n",
		Note:   "see /home/alice/notes/x.txt and https://example.com/a/b, key sk-abcdefghijklmnopqrstuvwxyz",
		Models: []ModelConfig{{
			ID: "m", Notes: "from C:\\Users\\alice\\models\\q.gguf ok",
			Files: []FileRef{{Name: "/home/alice/m/q.gguf", Role: "model"}, {Name: `D:\x\mm.gguf`, Role: "mmproj"}},
			Params: map[string]string{
				"api-key": "hunter2", "hf-token": "", "ctx-size": "8192", "model-draft": "/mnt/d/draft.gguf",
				"chat-template-file": `\\nas\t\tpl.jinja`, "x": "hf_abcdefghijklmnopqrstuvwxyz123456",
				"y": "${secrets.openai}", "z": "$HF_TOKEN", "ok": "secret:foo", "hf-repo": "unsloth/Qwen3",
			},
		}},
		Profiles: map[string]map[string]string{"fast": {"ctx-size": "4096", "api-key": "x"}, "leaky": {"token": "t"}},
	}
	notes := Sanitize(b)
	if len(notes) == 0 {
		t.Fatal("no notes")
	}
	m := b.Models[0]
	wantParams := map[string]string{"ctx-size": "8192", "model-draft": "draft.gguf", "chat-template-file": "tpl.jinja", "hf-repo": "unsloth/Qwen3"}
	if len(m.Params) != len(wantParams) {
		t.Fatalf("params %v", m.Params)
	}
	for k, v := range wantParams {
		if m.Params[k] != v {
			t.Errorf("param %s = %q, want %q", k, m.Params[k], v)
		}
	}
	if m.Files[0].Name != "q.gguf" || m.Files[1].Name != "mm.gguf" {
		t.Errorf("files %+v", m.Files)
	}
	if strings.Contains(b.Recipe, "hf_abc") || !strings.Contains(b.Recipe, "/usr/local/bin") {
		t.Errorf("recipe %q", b.Recipe)
	}
	if strings.Contains(b.Note, "/home/alice") || strings.Contains(b.Note, "sk-abc") || !strings.Contains(b.Note, "https://example.com/a/b") || !strings.Contains(b.Note, "x.txt") {
		t.Errorf("note %q", b.Note)
	}
	if strings.Contains(m.Notes, `C:\`) || !strings.Contains(m.Notes, "q.gguf") {
		t.Errorf("model notes %q", m.Notes)
	}
	if len(b.Profiles) != 1 || b.Profiles["fast"]["api-key"] != "" || b.Profiles["fast"]["ctx-size"] != "4096" {
		t.Errorf("profiles %v", b.Profiles)
	}
	// Nothing sensitive survives a full serialization.
	raw, _ := json.Marshal(b)
	for _, bad := range []string{"hunter2", "/home/alice", "hf_abcdefghijklmnop", "/mnt/d", "nas"} {
		if strings.Contains(string(raw), bad) {
			t.Errorf("leaked %q in %s", bad, raw)
		}
	}
	if err := b.Validate(); err != nil {
		t.Fatalf("sanitized bundle invalid: %v", err)
	}
}

func newTestStore(t *testing.T) (*Store, *time.Time) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := NewStore(db, "n1", nil)
	now := time.Now()
	s.now = func() time.Time { return now }
	return s, &now
}

func TestStoreLifecycle(t *testing.T) {
	ctx := context.Background()
	s, now := newTestStore(t)
	blob := []byte(`{"version":1}`)

	rec, token, err := s.Create(ctx, CreateParams{Kind: KindRecipe, Title: "t", Blob: blob, CreatedBy: "alice", MaxDownloads: 2})
	if err != nil {
		t.Fatal(err)
	}
	if !ValidToken(token) || rec.TokenHash == token || rec.TokenHash != HashToken(token) {
		t.Fatalf("token handling: %q %+v", token, rec)
	}
	if got, _ := s.Get(ctx, rec.ID); got.ExpiresAt-got.CreatedAt != DefaultTTL.Milliseconds() || got.Origin != "n1" || got.HLC == "" {
		t.Fatalf("defaults %+v", got)
	}

	if _, err := s.Open(ctx, "nope", false); err != ErrNotFound {
		t.Fatalf("junk token: %v", err)
	}
	if _, err := s.Open(ctx, strings.Repeat("A", tokenLen), true); err != ErrNotFound {
		t.Fatalf("unknown token: %v", err)
	}
	// Landing page does not count; raw fetches do, up to max.
	if _, err := s.Open(ctx, token, false); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := s.Open(ctx, token, true); err != nil {
			t.Fatalf("fetch %d: %v", i, err)
		}
	}
	if _, err := s.Open(ctx, token, true); err != ErrGone {
		t.Fatalf("over max: %v", err)
	}
	if _, err := s.Open(ctx, token, false); err != ErrGone {
		t.Fatalf("landing over max: %v", err)
	}

	// Expiry and revocation.
	rec2, tok2, _ := s.Create(ctx, CreateParams{Kind: KindRecipe, Title: "t2", Blob: blob, CreatedBy: "alice", TTL: time.Hour})
	*now = now.Add(2 * time.Hour)
	if _, err := s.Open(ctx, tok2, true); err != ErrGone {
		t.Fatalf("expired: %v", err)
	}
	*now = now.Add(-2 * time.Hour)
	if err := s.Revoke(ctx, rec2.ID, "bob", false); err != ErrForbidden {
		t.Fatalf("non-owner revoke: %v", err)
	}
	if err := s.Revoke(ctx, rec2.ID, "bob", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(ctx, tok2, true); err != ErrGone {
		t.Fatalf("revoked: %v", err)
	}
	if err := s.Revoke(ctx, "shr_missing", "a", true); err != ErrNotFound {
		t.Fatalf("missing: %v", err)
	}

	// Listing: own vs all.
	_, _, _ = s.Create(ctx, CreateParams{Kind: KindModel, Title: "b", Blob: blob, CreatedBy: "bob"})
	if l, _ := s.List(ctx, "alice"); len(l) != 2 {
		t.Fatalf("alice list %d", len(l))
	}
	l, _ := s.List(ctx, "")
	if len(l) != 3 {
		t.Fatalf("all list %d", len(l))
	}
	st := map[string]int{}
	for _, x := range l {
		st[x.Status]++
	}
	if st["exhausted"] != 1 || st["revoked"] != 1 || st["active"] != 1 {
		t.Fatalf("statuses %v", st)
	}

	// Validation.
	for _, p := range []CreateParams{
		{Kind: "x", Blob: nil}, {Blob: blob, TTL: MaxTTL + time.Second}, {Blob: blob, MaxDownloads: -1},
	} {
		if _, _, err := s.Create(ctx, p); err == nil {
			t.Errorf("expected error for %+v", p)
		}
	}

	// Prune keeps recent ends, drops old ones, and notifies OnChange for each pruned ID.
	var pruned []string
	s.OnChange = func(id string) { pruned = append(pruned, id) }
	*now = now.Add(PruneAfter + 25*time.Hour)
	n, err := s.Prune(ctx)
	if err != nil || n < 2 {
		t.Fatalf("prune %d %v", n, err)
	}
	if int64(len(pruned)) != n {
		t.Fatalf("OnChange called %d times, want %d: %v", len(pruned), n, pruned)
	}
	if l, _ := s.List(ctx, ""); len(l) != 0 {
		t.Fatalf("after prune %d", len(l))
	}
	// Upsert must not re-insert a share already past PruneAfter.
	s.OnChange = nil
	oldPeer := Record{
		ID: "shr_expiredold0001", TokenHash: HashToken("old"), Kind: KindRecipe, Title: "old", Blob: blob,
		SHA256: rec.SHA256, CreatedBy: "alice", CreatedAt: 1,
		ExpiresAt: now.Add(-PruneAfter - time.Hour).UnixMilli(), HLC: "999999999999999-00000", Origin: "n2",
	}
	if ok, err := s.Upsert(ctx, oldPeer); err != nil || ok {
		t.Fatalf("expired peer share re-inserted: ok=%v err=%v", ok, err)
	}
	revAt := now.Add(-PruneAfter - time.Hour).UnixMilli()
	oldRevoked := oldPeer
	oldRevoked.ID = "shr_revokedold0001"
	oldRevoked.TokenHash = HashToken("oldrev")
	oldRevoked.ExpiresAt = now.Add(time.Hour).UnixMilli()
	oldRevoked.RevokedAt = &revAt
	if ok, err := s.Upsert(ctx, oldRevoked); err != nil || ok {
		t.Fatalf("revoked peer share re-inserted: ok=%v err=%v", ok, err)
	}
}

func TestUpsertLastWriterWins(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	rec, tok, _ := s.Create(ctx, CreateParams{Kind: KindRecipe, Title: "t", Blob: []byte("{}"), CreatedBy: "a"})
	if _, err := s.Open(ctx, tok, true); err != nil {
		t.Fatal(err)
	}

	// JSON-serializable round trip, as mesh would ship it.
	raw, _ := json.Marshal(rec)
	var in Record
	if err := json.Unmarshal(raw, &in); err != nil {
		t.Fatal(err)
	}

	older := in
	older.Title, older.HLC = "older", "000000000000000-00000"
	if ok, err := s.Upsert(ctx, older); err != nil || ok {
		t.Fatalf("older applied: %v %v", ok, err)
	}
	newer := in
	newer.Title, newer.HLC, newer.Origin, newer.Downloads = "newer", "999999999999999-00000", "n2", 0
	rev := int64(5)
	newer.RevokedAt = &rev
	if ok, err := s.Upsert(ctx, newer); err != nil || !ok {
		t.Fatalf("newer not applied: %v %v", ok, err)
	}
	got, _ := s.Get(ctx, rec.ID)
	if got.Title != "newer" || got.RevokedAt == nil || got.Downloads != 1 {
		t.Fatalf("after upsert %+v", got)
	}
	// Same hlc: higher origin wins, lower loses.
	tie := newer
	tie.Title, tie.Origin = "tie-low", "n1"
	if ok, _ := s.Upsert(ctx, tie); ok {
		t.Fatal("lower origin won a tie")
	}
	tie.Title, tie.Origin = "tie-high", "n3"
	if ok, _ := s.Upsert(ctx, tie); !ok {
		t.Fatal("higher origin lost a tie")
	}
	// New record from a peer.
	peer := Record{ID: "shr_0123456789abcdef", TokenHash: HashToken("x"), Kind: KindRecipe, Title: "p", Blob: []byte("{}"),
		SHA256: rec.SHA256, CreatedBy: "z", ExpiresAt: time.Now().Add(time.Hour).UnixMilli(), HLC: "1", Origin: "n9"}
	if ok, err := s.Upsert(ctx, peer); err != nil || !ok {
		t.Fatalf("insert: %v %v", ok, err)
	}
	bad := peer
	bad.ID, bad.SHA256 = "shr_ffffffffffffffff", "00"
	if _, err := s.Upsert(ctx, bad); err == nil {
		t.Fatal("accepted record with wrong sha256")
	}
	if all, _ := s.All(ctx); len(all) != 2 {
		t.Fatalf("all %d", len(all))
	}
}

func FuzzDecode(f *testing.F) {
	good, _ := Encode(sampleBundle())
	for _, s := range []string{good, "", "llbox1:", "llbox1:AAAA", rawCode([]byte("{}")), rawCode([]byte(`{"version":1,"kind":"model","models":[{"id":"a"}]}`)), "llbox1:" + strings.Repeat("A", 100)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		b, err := Decode(s)
		if err == nil {
			if b.Validate() != nil {
				t.Fatal("Decode returned an invalid bundle")
			}
			if _, err := Encode(b); err != nil {
				t.Fatalf("re-encode: %v", err)
			}
		}
	})
}

func FuzzParse(f *testing.F) {
	good, _ := Encode(sampleBundle())
	y, _ := sampleBundle().YAML()
	for _, s := range []string{good, string(y), testRecipe, "", "{}", "- a", "version: 1\nkind: model\nmodels:\n- id: a\n", "id: x\nrecipe: 1", "\x00", "a: &x [*x]"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		b, err := Parse(s)
		if err == nil && b.Validate() != nil {
			t.Fatal("Parse returned an invalid bundle")
		}
	})
}

func FuzzSanitize(f *testing.F) {
	for _, s := range []string{"/home/a/b", `C:\x\y`, "hf_aaaaaaaaaaaaaaaaaaaa", "~/x", "a b c", "//", `\\`} {
		f.Add(s, s)
	}
	f.Fuzz(func(t *testing.T, k, v string) {
		b := &Bundle{Version: 1, Kind: KindModel, Note: v, Models: []ModelConfig{{ID: "a", Notes: v, Params: map[string]string{k: v}}}}
		Sanitize(b)
		for pk, pv := range b.Models[0].Params {
			if SecretName(pk) || LooksLikeToken(pv) || IsAbsPath(pv) {
				t.Fatalf("unsanitized param %q=%q", pk, pv)
			}
		}
	})
}
