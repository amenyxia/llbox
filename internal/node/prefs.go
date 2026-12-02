package node

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/amenyxia/llbox/internal/api"
)

// Per-account preferences (DESIGN §16): one replicated record per account,
// prefs.<account id>, holding the optional-feature switches (features.go),
// the person's interface choices ("ui": theme, list views, ...) and the last
// page they were on ("last"), so a different computer or browser opens where
// they left off.

// maxPrefsBytes bounds one account's whole record.
const maxPrefsBytes = 64 << 10

// ErrPrefsTooBig is returned for a record over maxPrefsBytes.
var ErrPrefsTooBig = errors.New("preferences are too big (64 KB at most)")

var prefKeyRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`)

type accountPrefs struct {
	Features map[string]bool            `json:"features,omitempty"`
	UI       map[string]json.RawMessage `json:"ui,omitempty"`
	Last     *api.LastState             `json:"last,omitempty"`
}

func parsePrefs(src string) accountPrefs {
	var p accountPrefs
	if src != "" {
		_ = json.Unmarshal([]byte(src), &p)
	}
	return p
}

// prefsLock serialises read-modify-write of preference records on this
// computer (two computers writing the same account is last-write-wins).
var prefsLock sync.Mutex

// updatePrefs changes one account's record and shares it.
func (n *Node) updatePrefs(ctx context.Context, accountID string, change func(*accountPrefs) error) error {
	if accountID == "" {
		return errors.New("no account")
	}
	prefsLock.Lock()
	defer prefsLock.Unlock()
	key := prefsPrefix + accountID
	src, err := n.db.Setting(ctx, key)
	if err != nil {
		return err
	}
	p := parsePrefs(src)
	if err := change(&p); err != nil {
		return err
	}
	raw := ""
	if len(p.Features) > 0 || len(p.UI) > 0 || p.Last != nil {
		b, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if len(b) > maxPrefsBytes {
			return ErrPrefsTooBig
		}
		raw = string(b)
	}
	if err := n.db.SetSetting(ctx, key, raw); err != nil {
		return err
	}
	n.events.Publish("settings.features", nil)
	return n.mesh.Records.Capture(ctx, "setting", key)
}

// AccountPrefs returns an account's interface choices and last page.
func (n *Node) AccountPrefs(ctx context.Context, accountID string) api.Prefs {
	src, _ := n.db.Setting(ctx, prefsPrefix+accountID)
	p := parsePrefs(src)
	out := api.Prefs{UI: p.UI, Last: p.Last}
	if out.UI == nil {
		out.UI = map[string]json.RawMessage{}
	}
	return out
}

// PatchPrefs merges a change into an account's interface choices: each key in
// ui is set, or removed when null; last replaces the last page.
func (n *Node) PatchPrefs(ctx context.Context, accountID string, in api.PrefsPatch) (api.Prefs, error) {
	for k := range in.UI {
		if !prefKeyRE.MatchString(k) {
			return api.Prefs{}, errors.New("a preference name is letters, digits and . _ : - (64 at most): " + k)
		}
	}
	if in.Last != nil {
		if !validLastPath(in.Last.Path) {
			return api.Prefs{}, errors.New("that isn't a page of this app")
		}
	}
	err := n.updatePrefs(ctx, accountID, func(p *accountPrefs) error {
		if p.UI == nil {
			p.UI = map[string]json.RawMessage{}
		}
		for k, v := range in.UI {
			if string(v) == "null" {
				delete(p.UI, k)
			} else {
				p.UI[k] = v
			}
		}
		if in.Last != nil {
			p.Last = &api.LastState{Path: in.Last.Path, UpdatedAt: time.Now().UnixMilli()}
		}
		return nil
	})
	if err != nil {
		return api.Prefs{}, err
	}
	return n.AccountPrefs(ctx, accountID), nil
}

// Pages that are never somewhere to resume to: sign-in and setup.
var noResume = []string{"/login", "/logout", "/setup", "/join"}

func validLastPath(p string) bool {
	if p == "" || len(p) > 2048 || p[0] != '/' || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "\\\r\n\t\x00") {
		return false
	}
	path, _, _ := strings.Cut(p, "?")
	for _, bad := range noResume {
		if path == bad || strings.HasPrefix(path, bad+"/") {
			return false
		}
	}
	return !strings.HasPrefix(path, "/api/") && !strings.HasPrefix(path, "/mesh/")
}

// prefsAPI adapts the node to the API.
type prefsAPI struct{ n *Node }

func (p prefsAPI) Get(ctx context.Context, accountID string) api.Prefs {
	return p.n.AccountPrefs(ctx, accountID)
}
func (p prefsAPI) Patch(ctx context.Context, accountID string, in api.PrefsPatch) (api.Prefs, error) {
	return p.n.PatchPrefs(ctx, accountID, in)
}
func (p prefsAPI) TooBig(err error) bool { return errors.Is(err, ErrPrefsTooBig) }

var _ api.PrefsStore = prefsAPI{}
