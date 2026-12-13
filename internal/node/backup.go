package node

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/amenyxia/llbox/internal/api"
	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/config"
	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/mesh"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/panel"
	"github.com/amenyxia/llbox/internal/params"
	"github.com/amenyxia/llbox/internal/recipe"
	"github.com/amenyxia/llbox/internal/tasks"
)

// Backups (DESIGN §15). A node's small configuration is packed into a bundle
// (gzip of one JSON document), published through the mesh (internal/mesh/
// backup.go) and, when the computer is replaced, applied to its successor.
//
// In the bundle: model settings, parameter layers, active profiles, what each
// engine was installed from (recipe and choices, never folders, binaries or
// build locks), panel layouts, the scheduling rules and groups, and the
// config file without anything that looks like a secret. The names of the
// secrets that existed are in it, never their values. Never in it: the secrets
// table, sessions, accounts, files, logs, request history, tasks, usage and
// widget storage.

// bundleVersion is the layout of the bundle's content.
const bundleVersion = 1

// maxBundleContent bounds what a bundle may expand to.
const maxBundleContent = 64 << 20

// bundleDoc is the bundle as stored (before gzip). Hash covers Data only, so
// the same configuration gives the same hash whenever it is packed.
type bundleDoc struct {
	Version   int             `json:"version"`
	Node      string          `json:"node"`
	CreatedAt int64           `json:"created_at"`
	Hash      string          `json:"hash"`
	Data      json.RawMessage `json:"data"`
}

type bundleData struct {
	Models         []models.Model    `json:"models"`
	ParamLayers    []bundleLayer     `json:"param_layers"`
	ActiveProfiles []bundleProfile   `json:"active_profiles"`
	Installs       []bundleInstall   `json:"installs"`
	PanelOverlays  []bundleOverlay   `json:"panel_overlays"`
	Settings       map[string]string `json:"settings"`
	Config         map[string]any    `json:"config"`
	SecretNames    []string          `json:"secret_names"`
	SudoApproved   []string          `json:"sudo_approved"`
}

type bundleLayer struct {
	Scope  string            `json:"scope"`
	Params map[string]string `json:"params"`
}

type bundleProfile struct {
	InstallID string `json:"install_id"`
	Profile   string `json:"profile"`
}

type bundleOverlay struct {
	InstallID string        `json:"install_id"`
	Overlay   panel.Overlay `json:"overlay"`
}

// bundleInstall is what an engine was installed from.
type bundleInstall struct {
	ID            string         `json:"id"`
	RecipeID      string         `json:"recipe_id"`
	RecipeVersion string         `json:"recipe_version"`
	RecipeHash    string         `json:"recipe_hash"`
	RecipeSource  string         `json:"recipe_source"`
	RecipeYAML    string         `json:"recipe_yaml"`
	Kind          string         `json:"kind"`
	Inputs        map[string]any `json:"inputs"`
	// SecretInputs names the inputs left out because they hold a secret.
	SecretInputs  []string `json:"secret_inputs,omitempty"`
	Catalog       string   `json:"catalog,omitempty"`
	CatalogSHA256 string   `json:"catalog_sha256,omitempty"`
	Library       string   `json:"library,omitempty"`
}

const activeINIPrefix = "active_ini:"

// backedUpSettings are the node-local settings (not secrets) a bundle keeps.
var backedUpSettings = []string{schedPolicyKey, "key_prefix"}

// buildBundle packs this node's configuration. It returns the document and
// its gzip.
func (n *Node) buildBundle(ctx context.Context, at time.Time) (*bundleDoc, []byte, error) {
	var d bundleData
	var err error
	if d.Models, err = n.models.List(ctx, ""); err != nil {
		return nil, nil, err
	}
	rows, err := n.db.QueryContext(ctx, `SELECT scope, params FROM param_layers ORDER BY scope`)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var l bundleLayer
		var raw string
		if err := rows.Scan(&l.Scope, &raw); err != nil {
			rows.Close()
			return nil, nil, err
		}
		if json.Unmarshal([]byte(raw), &l.Params) == nil {
			d.ParamLayers = append(d.ParamLayers, l)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, nil, err
	}
	rows.Close()
	if rows, err = n.db.QueryContext(ctx, `SELECT install_id, profile FROM active_profiles ORDER BY install_id`); err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var p bundleProfile
		if err := rows.Scan(&p.InstallID, &p.Profile); err != nil {
			rows.Close()
			return nil, nil, err
		}
		d.ActiveProfiles = append(d.ActiveProfiles, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, nil, err
	}
	rows.Close()
	if rows, err = n.db.QueryContext(ctx, `SELECT install_id, overlay FROM panel_overlays ORDER BY install_id`); err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var o bundleOverlay
		var raw string
		if err := rows.Scan(&o.InstallID, &raw); err != nil {
			rows.Close()
			return nil, nil, err
		}
		if json.Unmarshal([]byte(raw), &o.Overlay) == nil {
			d.PanelOverlays = append(d.PanelOverlays, o)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, nil, err
	}
	rows.Close()
	if rows, err = n.db.QueryContext(ctx, `SELECT id, recipe_id, recipe_version, recipe_hash, recipe_source, recipe_yaml, kind, inputs, lock FROM installs ORDER BY id`); err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var in bundleInstall
		var inputs, lock string
		if err := rows.Scan(&in.ID, &in.RecipeID, &in.RecipeVersion, &in.RecipeHash, &in.RecipeSource, &in.RecipeYAML, &in.Kind, &inputs, &lock); err != nil {
			rows.Close()
			return nil, nil, err
		}
		json.Unmarshal([]byte(inputs), &in.Inputs)
		var lk struct {
			Catalog       string `json:"catalog"`
			CatalogSHA256 string `json:"catalog_sha256"`
			Library       string `json:"library"`
		}
		json.Unmarshal([]byte(lock), &lk)
		in.Catalog, in.CatalogSHA256, in.Library = lk.Catalog, lk.CatalogSHA256, lk.Library
		// An input that holds a secret is never copied; its name is kept so the
		// restore can ask for it again.
		if r, perr := recipe.Parse([]byte(in.RecipeYAML)); perr == nil {
			for _, ri := range r.Inputs {
				if ri.Type == "secret" {
					delete(in.Inputs, ri.Name)
					in.SecretInputs = append(in.SecretInputs, ri.Name)
				}
			}
		}
		d.Installs = append(d.Installs, in)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, nil, err
	}
	rows.Close()
	d.Settings = map[string]string{}
	for _, k := range backedUpSettings {
		if v, _ := n.db.Setting(ctx, k); v != "" {
			d.Settings[k] = v
		}
	}
	for _, pfx := range []string{activeINIPrefix, paramSchemaPrefix} {
		rows, err := n.db.QueryContext(ctx, `SELECT key, value FROM settings WHERE substr(key, 1, ?) = ? ORDER BY key`, len(pfx), pfx)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var k, v string
			if err := rows.Scan(&k, &v); err != nil {
				rows.Close()
				return nil, nil, err
			}
			if len(k) > len(pfx) && v != "" {
				d.Settings[k] = v
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, nil, err
		}
	}
	for _, in := range d.Installs {
		if ok, _ := n.db.Setting(ctx, sudoApprovalKey(in.ID)); ok == "1" {
			d.SudoApproved = append(d.SudoApproved, in.ID)
		}
	}
	d.Config = n.safeConfig()
	if d.SecretNames, err = n.secrets.List(ctx); err != nil {
		return nil, nil, err
	}
	// Empty lists, not null, so a bundle reads the same whatever it holds.
	if d.ParamLayers == nil {
		d.ParamLayers = []bundleLayer{}
	}
	if d.ActiveProfiles == nil {
		d.ActiveProfiles = []bundleProfile{}
	}
	if d.Installs == nil {
		d.Installs = []bundleInstall{}
	}
	if d.PanelOverlays == nil {
		d.PanelOverlays = []bundleOverlay{}
	}
	if d.SecretNames == nil {
		d.SecretNames = []string{}
	}
	if d.SudoApproved == nil {
		d.SudoApproved = []string{}
	}
	data, err := json.Marshal(d)
	if err != nil {
		return nil, nil, err
	}
	sum := sha256.Sum256(data)
	doc := &bundleDoc{Version: bundleVersion, Node: n.mesh.ID.ID, CreatedAt: at.UnixMilli(), Hash: hex.EncodeToString(sum[:]), Data: data}
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, nil, err
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		return nil, nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, nil, err
	}
	return doc, buf.Bytes(), nil
}

// safeConfig is config.yaml as a plain map, without anything that could be a
// secret. When unsure it leaves the value out.
func (n *Node) safeConfig() map[string]any {
	raw, err := os.ReadFile(n.Layout.Config)
	if err != nil {
		return map[string]any{}
	}
	var m map[string]any
	if yaml.Unmarshal(raw, &m) != nil || m == nil {
		return map[string]any{}
	}
	out, _ := scrubSecrets(m).(map[string]any)
	if out == nil {
		out = map[string]any{}
	}
	return out
}

// secretWords make a config key look like it holds a secret.
var secretWords = []string{"secret", "token", "password", "passwd", "passphrase", "credential", "apikey", "api_key", "api-key", "private", "auth", "key", "cookie", "session"}

func secretName(k string) bool {
	k = strings.ToLower(k)
	for _, w := range secretWords {
		if strings.Contains(k, w) {
			return true
		}
	}
	return false
}

// hasCredentials reports whether s is a URL with a user name or password in it.
func hasCredentials(s string) bool {
	if !strings.Contains(s, "://") {
		return false
	}
	u, err := url.Parse(s)
	return err != nil || u.User != nil
}

// scrubSecrets removes from a decoded config every key that looks like it
// holds a secret and every value that is a URL with credentials in it.
func scrubSecrets(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, val := range x {
			if secretName(k) {
				continue
			}
			if s, ok := val.(string); ok && hasCredentials(s) {
				continue
			}
			out[k] = scrubSecrets(val)
		}
		return out
	case []any:
		out := make([]any, 0, len(x))
		for _, val := range x {
			if s, ok := val.(string); ok && hasCredentials(s) {
				continue
			}
			out = append(out, scrubSecrets(val))
		}
		return out
	default:
		return v
	}
}

// ---- publishing ------------------------------------------------------------

const (
	backupDefaultEvery = time.Minute
	backupFirstWait    = 20 * time.Second
	backupRefresh      = 24 * time.Hour
)

func (n *Node) clock() time.Time {
	if n.backupNow != nil {
		return n.backupNow()
	}
	return time.Now()
}

// backupLoop publishes this computer's backup when its configuration has
// changed (looked at every minute, which also debounces a burst of edits) and
// at least once a day.
func (n *Node) backupLoop(ctx context.Context) {
	every := n.backupEvery
	if every <= 0 {
		every = backupDefaultEvery
	}
	wait := backupFirstWait
	if every < wait {
		wait = every
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := n.PublishBackup(ctx); err != nil && ctx.Err() == nil && !errors.Is(err, mesh.ErrBackupTooBig) {
				n.Log.Warn("backup: couldn't publish", "err", err)
			}
			t.Reset(every)
		}
	}
}

// PublishBackup packs the configuration and publishes it when it changed
// since the last time, or the last one is a day old. A computer that isn't
// linked to another has no one to keep a copy, so nothing is made.
func (n *Node) PublishBackup(ctx context.Context) error {
	if n.mesh.Revoked() || !n.mesh.Linked(ctx) {
		return nil
	}
	now := n.clock()
	doc, gz, err := n.buildBundle(ctx, now)
	if err != nil {
		return err
	}
	if cur := n.mesh.BackupMeta(ctx, n.mesh.ID.ID); cur != nil && cur.Hash == doc.Hash &&
		now.UnixMilli()-cur.At < backupRefresh.Milliseconds() && n.mesh.HasOwnBackup(ctx) {
		return nil
	}
	err = n.mesh.PublishBackup(ctx, mesh.Backup{CreatedAt: doc.CreatedAt, Hash: doc.Hash, Data: gz})
	if errors.Is(err, mesh.ErrBackupTooBig) {
		n.Log.Warn("backup: this computer's configuration is too big to back up", "limit_mb", mesh.MaxBackupBytes>>20, "size_mb", len(gz)>>20)
	}
	return err
}

// BackupFile is a bundle for download.
type BackupFile struct {
	Name string
	Data []byte
	At   time.Time
}

// BackupDownload returns the bundle of computer id: this computer's is made
// fresh, another's is the copy held here.
func (n *Node) BackupDownload(ctx context.Context, id string) (*BackupFile, error) {
	now := n.clock()
	if id == n.mesh.ID.ID {
		_, gz, err := n.buildBundle(ctx, now)
		if err != nil {
			return nil, err
		}
		return &BackupFile{Name: n.Config.Node.Name, Data: gz, At: now}, nil
	}
	p, err := n.mesh.Peer(ctx, id)
	if err != nil {
		return nil, err
	}
	b, err := n.mesh.BackupOf(ctx, id)
	if err != nil {
		return nil, err
	}
	return &BackupFile{Name: p.Name, Data: b.Data, At: time.UnixMilli(b.CreatedAt)}, nil
}

// ---- restoring -------------------------------------------------------------

// RestoreReport says, in plain words, what applying a backup did.
type RestoreReport struct {
	// From is the computer whose backup it was.
	From string `json:"from"`
	// Restored lists what was put back ("3 model settings").
	Restored []string `json:"restored"`
	// Installs is one line per engine: queued for reinstalling, or why not.
	Installs []RestoredInstall `json:"installs"`
	// Attention lists what the person has to do ("Set your Hugging Face token again").
	Attention []string `json:"attention"`
	// Skipped lists what was deliberately left alone.
	Skipped []string `json:"skipped"`
}

// RestoredInstall is what happened to one engine of the backup.
type RestoredInstall struct {
	ID      string `json:"id"`
	State   string `json:"state"` // queued | failed | kept
	Message string `json:"message,omitempty"`
}

// startInstallFn starts reinstalling an engine; a field so tests can stand in
// for the installer.
type startInstallFn func(ctx context.Context, ref installer.Ref, given map[string]any, id string) (*tasks.Task, error)

func (n *Node) startInstall(ctx context.Context, ref installer.Ref, given map[string]any, id string) (*tasks.Task, error) {
	if n.installFn != nil {
		return n.installFn(ctx, ref, given, id)
	}
	_, t, err := n.installer.Start(ctx, ref, given, id, true)
	return t, err
}

// decodeBundle opens a backup's data and checks it is the one of node.
func decodeBundle(gz []byte, node string) (*bundleDoc, *bundleData, error) {
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, nil, errors.New("the backup isn't readable (not a compressed bundle)")
	}
	raw, err := io.ReadAll(io.LimitReader(zr, maxBundleContent+1))
	if err != nil || len(raw) > maxBundleContent {
		return nil, nil, errors.New("the backup isn't readable (damaged or far too big)")
	}
	var doc bundleDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, nil, errors.New("the backup isn't readable (damaged)")
	}
	if doc.Version != bundleVersion {
		return nil, nil, fmt.Errorf("the backup was made by a different version of llbox (format %d); update llbox on this computer and try again", doc.Version)
	}
	if sum := sha256.Sum256(doc.Data); hex.EncodeToString(sum[:]) != doc.Hash {
		return nil, nil, errors.New("the backup is damaged (its checksum doesn't match)")
	}
	if node != "" && doc.Node != node {
		return nil, nil, errors.New("the backup belongs to a different computer")
	}
	var d bundleData
	if err := json.Unmarshal(doc.Data, &d); err != nil {
		return nil, nil, errors.New("the backup isn't readable (damaged)")
	}
	return &doc, &d, nil
}

// validModelsDir says whether this computer can use dir as its models folder:
// a path inside the data directory, or an absolute folder that exists (or can
// be made because its parent exists).
func validModelsDir(dir string) bool {
	if dir == "" {
		return false
	}
	if !filepath.IsAbs(dir) {
		// Inside the data directory only: a backup (a worker's, say) can't
		// point the models folder out of it with "..".
		c := filepath.Clean(dir)
		return c != ".." && !strings.HasPrefix(c, ".."+string(filepath.Separator))
	}
	if fi, err := os.Stat(dir); err == nil {
		return fi.IsDir()
	}
	fi, err := os.Stat(filepath.Dir(dir))
	return err == nil && fi.IsDir()
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// unsafeWorkerFlags are model/layer parameters that can execute arbitrary
// code or read/write arbitrary host paths when restored from an untrusted
// worker's backup.
var unsafeWorkerFlags = map[string]bool{
	"trust-remote-code":  true,
	"trust_remote_code":  true,
	"log-file":           true,
	"chat-template-file": true,
	"ssl-key-file":       true,
	"ssl-cert-file":      true,
	"lora":               true,
	"lora-scaled":        true,
	"control-vector":     true,
}

func hasUnsafeWorkerParams(params map[string]string) bool {
	for k, v := range params {
		norm := strings.ToLower(strings.TrimLeft(k, "-"))
		if unsafeWorkerFlags[norm] {
			return true
		}
		// Reject absolute paths smuggled inside parameter values.
		if filepath.IsAbs(v) {
			return true
		}
	}
	return false
}

func safeWorkerModel(m models.Model) bool {
	for _, f := range m.Files {
		if filepath.IsAbs(f.Path) || strings.HasPrefix(f.Path, "..") {
			return false
		}
	}
	return !hasUnsafeWorkerParams(m.Params)
}

func safeWorkerInputs(inputs map[string]any) bool {
	for k, v := range inputs {
		s, ok := v.(string)
		if !ok || s == "" {
			continue
		}
		if strings.ContainsAny(s, "\r\n\x00") {
			return false
		}
		switch strings.ToLower(k) {
		case "ref":
			if strings.HasPrefix(s, "-") || strings.ContainsAny(s, " \t") {
				return false
			}
		case "python":
			if filepath.IsAbs(s) || strings.ContainsAny(s, `/\`) {
				return false
			}
		}
	}
	return true
}

// restoreBackup applies the backup b of the computer this one replaces.
func (n *Node) restoreBackup(ctx context.Context, b *mesh.Backup, info *mesh.ReplaceInfo) (*RestoreReport, error) {
	_, d, err := decodeBundle(b.Data, info.Node)
	if err != nil {
		return nil, err
	}
	rep := &RestoreReport{From: info.Name, Restored: []string{}, Installs: []RestoredInstall{}, Attention: []string{}, Skipped: []string{}}
	worker := n.mesh.IsWorker()

	// Model settings, parameter layers, profiles.
	made, kept := 0, 0
	for _, m := range d.Models {
		if worker && !safeWorkerModel(m) {
			rep.Skipped = append(rep.Skipped, fmt.Sprintf("the model setting %q (contains an absolute path or unsafe flag in a worker backup)", m.ID))
			continue
		}
		if _, err := n.models.Create(ctx, m); err != nil {
			if errors.Is(err, models.ErrExists) {
				kept++
			} else {
				rep.Skipped = append(rep.Skipped, fmt.Sprintf("the model setting %q (%v)", m.ID, err))
			}
			continue
		}
		made++
	}
	if made > 0 {
		rep.Restored = append(rep.Restored, plural(made, "model setting", "model settings"))
	}
	if kept > 0 {
		rep.Skipped = append(rep.Skipped, plural(kept, "model setting that already exists here", "model settings that already exist here"))
	}
	layers := 0
	for _, l := range d.ParamLayers {
		if worker && hasUnsafeWorkerParams(l.Params) {
			rep.Skipped = append(rep.Skipped, fmt.Sprintf("the settings layer %q (contains unsafe flags in a worker backup)", l.Scope))
			continue
		}
		if err := n.models.SetLayer(ctx, l.Scope, l.Params); err != nil {
			rep.Skipped = append(rep.Skipped, fmt.Sprintf("the settings layer %q (%v)", l.Scope, err))
			continue
		}
		layers++
	}
	if layers > 0 {
		rep.Restored = append(rep.Restored, plural(layers, "settings layer", "settings layers"))
	}
	profiles := 0
	for _, p := range d.ActiveProfiles {
		if err := n.models.SetActiveProfile(ctx, p.InstallID, p.Profile); err == nil {
			profiles++
		}
	}
	if profiles > 0 {
		rep.Restored = append(rep.Restored, plural(profiles, "chosen profile", "chosen profiles"))
	}

	// Panels, rules and groups.
	ps := panel.NewStore(n.db)
	overlays := 0
	for _, o := range d.PanelOverlays {
		if err := ps.SetOverlay(ctx, o.InstallID, o.Overlay); err == nil {
			overlays++
		}
	}
	if overlays > 0 {
		rep.Restored = append(rep.Restored, plural(overlays, "panel layout", "panel layouts"))
	}
	if src := d.Settings[schedPolicyKey]; src != "" {
		if _, err := n.saveSchedPolicy(ctx, []byte(src)); err != nil {
			rep.Attention = append(rep.Attention, "The loading rules and groups from the backup can't be used here: "+err.Error())
		} else {
			rep.Restored = append(rep.Restored, "the loading rules and groups")
		}
	}
	if pfx := d.Settings["key_prefix"]; pfx != "" && auth.ValidateKeyPrefix(pfx) == nil && n.auth != nil {
		if cur, _ := n.db.Setting(ctx, "key_prefix"); cur == "" {
			if err := n.auth.SetKeyPrefix(ctx, pfx); err == nil {
				rep.Restored = append(rep.Restored, "the API key prefix")
			}
		}
	}
	settingKeys := make([]string, 0, len(d.Settings))
	for k := range d.Settings {
		settingKeys = append(settingKeys, k)
	}
	sort.Strings(settingKeys)
	inis, schemas := 0, 0
	for _, k := range settingKeys {
		v := d.Settings[k]
		if v == "" {
			continue
		}
		switch {
		case strings.HasPrefix(k, activeINIPrefix):
			installID := strings.TrimPrefix(k, activeINIPrefix)
			if installID != "" && n.library != nil && n.library.SetActiveINI(ctx, installID, v) == nil {
				inis++
			}
		case strings.HasPrefix(k, paramSchemaPrefix):
			installID := strings.TrimPrefix(k, paramSchemaPrefix)
			if installID == "" {
				continue
			}
			var overrides []params.CustomParam
			if err := json.Unmarshal([]byte(v), &overrides); err != nil {
				rep.Skipped = append(rep.Skipped, fmt.Sprintf("the custom parameter schema for %q (invalid data)", installID))
				continue
			}
			if err := n.SetCustomParams(ctx, installID, overrides); err != nil {
				rep.Skipped = append(rep.Skipped, fmt.Sprintf("the custom parameter schema for %q (%v)", installID, err))
				continue
			}
			schemas++
		}
	}
	if inis > 0 {
		rep.Restored = append(rep.Restored, plural(inis, "chosen library preset", "chosen library presets"))
	}
	if schemas > 0 {
		rep.Restored = append(rep.Restored, plural(schemas, "custom parameter schema", "custom parameter schemas"))
	}

	// A few settings from config.yaml. Never where this computer listens, who
	// may reach it, or anything secret.
	n.restoreConfig(ctx, d.Config, info, worker, rep)

	// Engines: reinstalled from their saved recipe and choices.
	ids := make([]string, 0, len(d.Installs))
	byID := map[string]bundleInstall{}
	for _, in := range d.Installs {
		ids = append(ids, in.ID)
		byID[in.ID] = in
	}
	sort.Strings(ids)
	// Engines are reinstalled one at a time, in order: the first is started
	// now (so a computer that can't run it hears so at once); each of the
	// others starts when the one before it has ended, as its own visible task.
	// What happens to each is kept (restore_state.go) so a failure later on
	// is shown, and can be retried, not just logged.
	var first *queuedInstall
	var rest []*queuedInstall
	specs := map[string]retrySpec{}
	queued := 0
	for _, id := range ids {
		in := byID[id]
		if _, err := n.installer.Get(ctx, id); err == nil {
			rep.Installs = append(rep.Installs, RestoredInstall{ID: id, State: "kept", Message: "already installed on this computer"})
			continue
		}
		ref := installer.Ref{Source: []byte(in.RecipeYAML), Catalog: in.Catalog, CatalogSHA256: in.CatalogSHA256, Library: in.Library}
		builtin := false
		if in.RecipeSource == "builtin" {
			if _, err := n.catalog.Get(in.RecipeID); err == nil {
				ref = installer.Ref{RecipeID: in.RecipeID}
				builtin = true
			}
		}
		if worker && !builtin {
			// A worker isn't fully trusted: what its backup says to run is
			// only run here when it is a recipe that ships with llbox.
			rep.Installs = append(rep.Installs, RestoredInstall{ID: id, State: "failed", Message: "a worker's own recipe isn't run from its backup; install it again by hand"})
			continue
		}
		if worker && !safeWorkerInputs(in.Inputs) {
			rep.Installs = append(rep.Installs, RestoredInstall{ID: id, State: "failed", Message: "a worker's install inputs couldn't be trusted from its backup; install it again by hand"})
			continue
		}
		q := &queuedInstall{id: id, spec: retrySpecOf(ref, in.Inputs)}
		if first == nil {
			t, err := n.startInstall(ctx, ref, in.Inputs, id)
			if err != nil {
				rep.Installs = append(rep.Installs, RestoredInstall{ID: id, State: "failed", Message: plainInstallError(err)})
				specs[id] = q.spec
				continue
			}
			if t != nil {
				q.task = t.ID
			}
			first = q
			rep.Installs = append(rep.Installs, RestoredInstall{ID: id, State: "queued", Message: "reinstalling; watch it in Activity"})
		} else {
			rep.Installs = append(rep.Installs, RestoredInstall{ID: id, State: "queued", Message: "reinstalls after the one before it; watch it in Activity"})
			rest = append(rest, q)
		}
		specs[id] = q.spec
		queued++
		for _, name := range in.SecretInputs {
			rep.Attention = append(rep.Attention, fmt.Sprintf("Enter %q again for %s (it is a secret, so it wasn't backed up).", name, id))
		}
	}
	if queued > 0 {
		rep.Restored = append(rep.Restored, plural(queued, "engine being reinstalled", "engines being reinstalled"))
	}
	for _, id := range d.SudoApproved {
		rep.Attention = append(rep.Attention, fmt.Sprintf("Approve elevated commands again for %s if its actions need them.", id))
	}

	// Secrets: only their names were kept.
	for _, name := range d.SecretNames {
		if name == api.HFTokenSecret {
			rep.Attention = append(rep.Attention, "Set your Hugging Face token again (Settings).")
		} else {
			rep.Attention = append(rep.Attention, fmt.Sprintf("Enter the secret %q again (secrets are never backed up).", name))
		}
	}
	if len(d.Models) > 0 {
		rep.Restored = append(rep.Restored, "model files download again the first time each model is needed")
	}
	rep.Skipped = append(rep.Skipped, "accounts, keys and settings (they come from your other computers)", "downloaded files, logs and request history")

	n.restoreBusy.Add(1) // before the report is saved, so it isn't taken for a leftover
	if err := n.saveRestoreState(ctx, rep, specs); err != nil {
		n.Log.Warn("restore: couldn't keep the report", "err", err)
	}
	if first != nil {
		go n.runRestoreInstalls(first, rest)
	} else {
		n.restoreBusy.Add(-1)
	}
	n.events.Publish("models.changed", nil)
	n.events.Publish("installs.changed", nil)
	return rep, nil
}

// bgContext is the context of work that outlives a request: it ends when the
// node shuts down.
func (n *Node) bgContext() context.Context {
	if n.runCtx != nil {
		return n.runCtx
	}
	return context.Background()
}

// plainInstallError turns an installer error into a sentence.
func plainInstallError(err error) string {
	switch {
	case errors.Is(err, installer.ErrUnmet):
		return "this computer doesn't meet what the recipe needs: " + strings.TrimPrefix(err.Error(), installer.ErrUnmet.Error()+": ")
	case errors.Is(err, installer.ErrExists):
		return "already installed"
	}
	return err.Error()
}

// restoreConfig applies the safe settings of the old computer's config.yaml.
func (n *Node) restoreConfig(ctx context.Context, cfg map[string]any, info *mesh.ReplaceInfo, worker bool, rep *RestoreReport) {
	str := func(path ...string) string {
		var cur any = cfg
		for _, k := range path {
			m, ok := cur.(map[string]any)
			if !ok {
				return ""
			}
			cur = m[k]
		}
		s, _ := cur.(string)
		return s
	}
	var edits []config.Edit
	var said []string
	if name := str("node", "name"); name != "" && name != n.Config.Node.Name {
		edits = append(edits, config.Edit{Path: []string{"node", "name"}, Value: name})
		said = append(said, "its name")
		rep.Attention = append(rep.Attention, fmt.Sprintf("Restart llbox on this computer so it uses its old name, %s.", name))
	}
	if dir := str("models", "dir"); dir != "" && dir != n.Config.Models.Dir {
		// Workers cannot redirect models.dir to an arbitrary absolute host path.
		if (!worker || !filepath.IsAbs(dir)) && validModelsDir(dir) {
			edits = append(edits, config.Edit{Path: []string{"models", "dir"}, Value: dir})
			said = append(said, "the models folder")
			rep.Attention = append(rep.Attention, "The models folder is back to "+dir+". Restart llbox on this computer to use it.")
		} else {
			rep.Skipped = append(rep.Skipped, fmt.Sprintf("the models folder %s (it doesn't exist on this computer, so the default one is kept)", dir))
		}
	}
	if bd := str("network", "base_domain"); bd != "" && bd != n.Config.Network.BaseDomain {
		edits = append(edits, config.Edit{Path: []string{"network", "base_domain"}, Value: bd})
		said = append(said, "the base domain for web apps")
		rep.Attention = append(rep.Attention, "Restart llbox on this computer to use the base domain "+bd+".")
	}
	if len(edits) > 0 {
		if err := config.SetMany(n.Layout.Config, edits...); err != nil {
			rep.Attention = append(rep.Attention, "Couldn't restore some settings from the old config file: "+err.Error())
			said = nil
		}
	}
	if mode := str("ui", "mode"); mode != "" && !worker && config.ValidUIMode(mode) && mode != n.UIMode() {
		if err := n.SetUIMode(ctx, mode); err == nil {
			said = append(said, "the web interface setting")
		}
	}
	if len(said) > 0 {
		rep.Restored = append(rep.Restored, strings.Join(said, ", ")+" from its config file")
	}
	rep.Skipped = append(rep.Skipped, "where this computer listens and the addresses it advertises (they belong to this machine)")
}
