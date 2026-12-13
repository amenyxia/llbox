package mesh

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Backups (DESIGN §15, "Joining and backups"). Every computer packs its small
// configuration into a bundle (the node package builds it) and publishes it
// as a replicated record of kind "backup", keyed by the computer's own id.
// Members keep the latest bundle of every computer. They never apply one
// themselves; it is only read when a new computer takes over from a dead one.

// Backup limits.
const (
	// BackupVersion is the layout of the bundle inside a backup.
	BackupVersion = 1
	// MaxBackupBytes is the most one computer's compressed bundle may take.
	MaxBackupBytes = 20 << 20
	// maxBackupRecord bounds the record as it travels (the bundle is base64
	// inside JSON).
	maxBackupRecord = MaxBackupBytes*4/3 + 4096
	// maxSyncBody is how much of a sync or backup answer is read: a backup
	// is far bigger than anything else a computer sends.
	maxSyncBody = maxBackupRecord + 1<<20
	// replaceWindow is how long a replacement worker may fetch the backup of
	// the computer it replaced.
	replaceWindow = 24 * time.Hour
)

// workerBackupEvery is the least time between two backups kept from one worker.
var workerBackupEvery = 5 * time.Minute

const (

	// KindBackup is the record kind.
	KindBackup       = "backup"
	backupMetaPrefix = "backup.meta."
)

// Backup is the record. Data is the compressed bundle: gzip of a JSON
// document that itself carries the version, the node id, when it was made and
// a hash of its content. The fields next to it say the same in short so a
// card can show "backed up 5 minutes ago" without opening the bundle.
type Backup struct {
	V         int    `json:"v"`
	Node      string `json:"node"`
	CreatedAt int64  `json:"created_at"` // Unix ms
	Hash      string `json:"hash"`       // of the bundle's content (not of when it was made)
	Size      int    `json:"size"`       // bytes of Data
	// TooBig stands in for a bundle past MaxBackupBytes: there is no Data,
	// and the card says so.
	TooBig bool   `json:"too_big,omitempty"`
	Data   []byte `json:"data,omitempty"`
}

// BackupMeta is what this node knows about a computer's backup without
// opening it.
type BackupMeta struct {
	At     int64  `json:"at"`
	Size   int    `json:"size"`
	TooBig bool   `json:"too_big,omitempty"`
	Hash   string `json:"hash,omitempty"`
}

// Errors from replacing a computer.
var (
	// ErrStillOnline: only a computer that is offline can be replaced.
	ErrStillOnline = errors.New("it's still online. Remove it first, or wait until it is really gone")
	// ErrNoBackup: no usable backup of that computer is kept here.
	ErrNoBackup = errors.New("no backup of that computer is kept here")
	// ErrBackupTooBig is returned when a bundle past the limit was not published.
	ErrBackupTooBig = errors.New("the backup is too big to keep")
)

// ---- the record kind -------------------------------------------------------

// backupKind keeps backup records in mesh_records only. Nothing is applied to
// tables; Apply checks the record and remembers its short description.
type backupKind struct{ m *Mesh }

func (backupKind) Name() string { return KindBackup }

// List names the backups held (their data isn't loaded: they are big).
func (k backupKind) List(ctx context.Context) (map[string]json.RawMessage, error) {
	rows, err := k.m.db.QueryContext(ctx, "SELECT id FROM mesh_records WHERE kind = ? AND deleted = 0", KindBackup)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]json.RawMessage{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = json.RawMessage("{}")
	}
	return out, rows.Err()
}

// Snapshot is the backup being published (this node's own) or the one held.
func (k backupKind) Snapshot(ctx context.Context, id string) (json.RawMessage, bool, error) {
	if id == k.m.ID.ID {
		if d := k.m.backupDraft.Load(); d != nil {
			return *d, true, nil
		}
	}
	var data string
	err := k.m.db.QueryRowContext(ctx, "SELECT data FROM mesh_records WHERE kind = ? AND id = ? AND deleted = 0", KindBackup, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return json.RawMessage(data), true, nil
}

func (k backupKind) Apply(ctx context.Context, id string, data json.RawMessage, deleted bool) error {
	if deleted {
		return k.m.db.SetSetting(ctx, backupMetaPrefix+id, "")
	}
	b, err := parseBackup(data, id)
	if err != nil {
		return err
	}
	return k.m.putBackupMeta(ctx, b)
}

// parseBackup reads and checks a backup record for node.
func parseBackup(data []byte, node string) (*Backup, error) {
	if len(data) > maxBackupRecord {
		return nil, errors.New("a backup is bigger than the limit")
	}
	var b Backup
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, fmt.Errorf("unreadable backup: %w", err)
	}
	if b.Node != node || b.V < 1 || b.CreatedAt <= 0 {
		return nil, errors.New("the backup doesn't belong to the computer it is filed under")
	}
	if b.TooBig {
		if len(b.Data) != 0 {
			return nil, errors.New("a backup marked too big carries data")
		}
		return &b, nil
	}
	if len(b.Data) == 0 || len(b.Data) > MaxBackupBytes || b.Size != len(b.Data) || b.Hash == "" {
		return nil, errors.New("the backup's size or hash is wrong")
	}
	return &b, nil
}

func (m *Mesh) putBackupMeta(ctx context.Context, b *Backup) error {
	raw, _ := json.Marshal(BackupMeta{At: b.CreatedAt, Size: b.Size, TooBig: b.TooBig, Hash: b.Hash})
	return m.db.SetSetting(ctx, backupMetaPrefix+b.Node, string(raw))
}

// BackupMeta describes the backup this node holds for computer id (nil: none).
func (m *Mesh) BackupMeta(ctx context.Context, id string) *BackupMeta {
	v, _ := m.db.Setting(ctx, backupMetaPrefix+id)
	if v == "" {
		return nil
	}
	var bm BackupMeta
	if json.Unmarshal([]byte(v), &bm) != nil {
		return nil
	}
	return &bm
}

// BackupOf returns the backup held for computer id; ErrNoBackup when there
// is none (or it was too big to keep).
func (m *Mesh) BackupOf(ctx context.Context, id string) (*Backup, error) {
	var data string
	err := m.db.QueryRowContext(ctx, "SELECT data FROM mesh_records WHERE kind = ? AND id = ? AND deleted = 0", KindBackup, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoBackup
	}
	if err != nil {
		return nil, err
	}
	b, err := parseBackup([]byte(data), id)
	if err != nil {
		return nil, err
	}
	if b.TooBig {
		return nil, ErrNoBackup
	}
	return b, nil
}

// PublishBackup publishes b as this computer's own backup. A bundle past the
// limit is not published: a short stand-in says so instead, and
// ErrBackupTooBig is returned. The same bundle again is a no-op.
func (m *Mesh) PublishBackup(ctx context.Context, b Backup) error {
	b.V, b.Node = BackupVersion, m.ID.ID
	b.Size = len(b.Data)
	tooBig := len(b.Data) > MaxBackupBytes
	if tooBig {
		b.Data, b.Size, b.TooBig = nil, 0, true
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	if len(raw) > maxBackupRecord {
		return errors.New("the backup is bigger than the limit")
	}
	d := json.RawMessage(raw)
	m.backupDraft.Store(&d)
	defer m.backupDraft.Store(nil)
	if err := m.Records.Capture(ctx, KindBackup, m.ID.ID); err != nil {
		return err
	}
	if err := m.putBackupMeta(ctx, &b); err != nil {
		return err
	}
	if tooBig {
		return ErrBackupTooBig
	}
	return nil
}

// takeWorkerBackup keeps a worker's backup of itself. Nothing else a worker
// says is believed: the record must be the worker's own, is stamped here, and
// is never applied to anything (a worker's bundle is only read back to the
// worker that replaces it).
func (m *Mesh) takeWorkerBackup(ctx context.Context, p *Peer, recs []Record) {
	for _, r := range recs {
		if r.Kind != KindBackup || r.ID != p.ID || r.Origin != p.ID || r.Deleted {
			continue
		}
		// A worker can't make the members re-store and re-send a big bundle
		// every few seconds by changing it all the time.
		if v, ok := m.workerBackupAt.Load(p.ID); ok && time.Since(v.(time.Time)) < workerBackupEvery {
			continue
		}
		if _, err := parseBackup(r.Data, p.ID); err != nil {
			m.log.Warn("mesh: a worker's backup was refused", "peer", p.Name, "err", err)
			continue
		}
		if err := m.Records.Store(ctx, KindBackup, p.ID, r.Data); err != nil {
			m.log.Warn("mesh: a worker's backup could not be kept", "peer", p.Name, "err", err)
			continue
		}
		m.workerBackupAt.Store(p.ID, time.Now())
	}
}

// ownBackup keeps the backup record a node wrote about itself.
func ownBackup(recs []Record, self string) []Record {
	var out []Record
	for _, r := range recs {
		if r.Kind == KindBackup && r.ID == self && r.Origin == self && !r.Deleted {
			out = append(out, r)
		}
	}
	return out
}

// ---- fetching a predecessor's backup --------------------------------------

type backupResponse struct {
	Backup *Backup `json:"backup"`
}

// serveBackup hands a backup to a computer that replaces the one it belongs
// to. A member may read any backup (it holds all of them anyway). A worker
// may read exactly one: the one of the computer it was made to replace, for a
// day. A worker holds no backups to give.
func (m *Mesh) serveBackup(w http.ResponseWriter, r *http.Request, c *Caller) {
	ctx := r.Context()
	if m.IsWorker() {
		writeErr(w, http.StatusForbidden, "worker_refused", "a worker holds no backups")
		return
	}
	id := r.URL.Query().Get("node")
	if id == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "which computer's backup?")
		return
	}
	if c.Role == RoleWorker {
		cutoff := m.now().Add(-replaceWindow).UnixMilli()
		_, _ = m.db.ExecContext(ctx, "DELETE FROM mesh_replaced WHERE at < ?", cutoff)
		var at int64
		err := m.db.QueryRowContext(ctx, "SELECT at FROM mesh_replaced WHERE new_id = ? AND old_id = ?", c.Node, id).Scan(&at)
		if err != nil || m.now().UnixMilli()-at > replaceWindow.Milliseconds() {
			writeErr(w, http.StatusForbidden, "worker_refused", "a worker may only get the backup of the computer it replaces")
			return
		}
	}
	b, err := m.BackupOf(ctx, id)
	switch {
	case errors.Is(err, ErrNoBackup):
		writeErr(w, http.StatusNotFound, "no_backup", ErrNoBackup.Error())
	case err != nil:
		writeErr(w, http.StatusInternalServerError, "internal", "reading the backup failed")
	default:
		m.writeSigned(w, r, http.StatusOK, backupResponse{Backup: b})
	}
}

// FetchBackup asks peer from for the backup of computer id.
func (m *Mesh) FetchBackup(ctx context.Context, from *Peer, id string) (*Backup, error) {
	data, err := m.Call(ctx, from, http.MethodGet, "/mesh/backup?node="+url.QueryEscape(id), "", nil)
	if err != nil {
		var re *RemoteError
		if errors.As(err, &re) && re.Status == http.StatusNotFound {
			return nil, ErrNoBackup
		}
		return nil, err
	}
	var resp backupResponse
	if err := json.Unmarshal(data, &resp); err != nil || resp.Backup == nil {
		return nil, errors.New("the other computer sent a backup that can't be read")
	}
	if _, err := parseBackup(mustJSON(resp.Backup), id); err != nil {
		return nil, err
	}
	return resp.Backup, nil
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

// ---- replacing a computer --------------------------------------------------

// peerOnline reports whether p answered recently (the same 30 seconds the
// rest of llbox calls "online").
func (m *Mesh) peerOnline(p *Peer) bool {
	return p.LastSeen != nil && m.now().UnixMilli()-*p.LastSeen < 30_000
}

// InviteReplace makes a code for a computer that takes over from the offline
// computer id: same role, same name and prefix, and (unless withoutRestore)
// its backup. Joining with it revokes the old identity.
func (m *Mesh) InviteReplace(ctx context.Context, accountID, id string, withoutRestore bool) (code string, expires time.Time, old *Peer, err error) {
	if m.IsWorker() {
		return "", time.Time{}, nil, errors.New("a worker can't add computers to the mesh; make the code on one of your own computers")
	}
	old, err = m.Peer(ctx, id)
	if err != nil {
		return "", time.Time{}, nil, err
	}
	if old.RevokedAt != nil {
		return "", time.Time{}, old, ErrUnknownPeer
	}
	if m.peerOnline(old) {
		return "", time.Time{}, old, ErrStillOnline
	}
	if !withoutRestore {
		if _, err := m.BackupOf(ctx, id); err != nil {
			return "", time.Time{}, old, err
		}
	}
	port := 0
	for _, a := range old.Candidates() {
		if u, perr := url.Parse(a); perr == nil && u.Port() != "" {
			port, _ = strconv.Atoi(u.Port())
			break
		}
	}
	code, expires, err = m.InviteWith(ctx, accountID, InviteOpts{
		Worker: old.Role == RoleWorker, Name: old.Name, Port: port, Replace: id, NoRestore: withoutRestore,
	})
	return code, expires, old, err
}

// ReplaceInfo says what a joining computer took over from the one it replaces.
type ReplaceInfo struct {
	Node   string `json:"node"`   // the old computer's id
	Name   string `json:"name"`   // its name, now this computer's
	Prefix string `json:"prefix"` // its model prefix, now this computer's
	// Restore: fetch the old computer's backup from Inviter and apply it.
	Restore bool   `json:"restore"`
	Inviter string `json:"inviter"` // the node that made the code
}

// takeOver is how serveJoin lets a new computer replace an old one: the old
// identity is revoked (so it can never come back; a fresh code would be
// needed) and the new one is remembered as its successor. It returns the old
// peer, whose name and prefix the new computer takes.
func (m *Mesh) takeOver(ctx context.Context, oldID, newID string, role string) (*Peer, error) {
	old, err := m.Peer(ctx, oldID)
	if err != nil || old.RevokedAt != nil {
		return nil, errors.New("the computer this code replaces is already gone or replaced; make a new code")
	}
	if old.Role != role {
		return nil, errors.New("the code doesn't match the role of the computer it replaces")
	}
	if err := m.Remove(ctx, oldID); err != nil {
		return nil, err
	}
	if _, err := m.db.ExecContext(ctx, "DELETE FROM mesh_replaced WHERE at < ?", m.now().Add(-replaceWindow).UnixMilli()); err != nil {
		return nil, err
	}
	if _, err := m.db.ExecContext(ctx, "INSERT OR REPLACE INTO mesh_replaced (new_id, old_id, at) VALUES (?,?,?)", newID, oldID, m.now().UnixMilli()); err != nil {
		return nil, err
	}
	return old, nil
}

// Linked reports whether any other computer is currently in the mesh.
func (m *Mesh) Linked(ctx context.Context) bool { return m.linked(ctx) }

// HasOwnBackup reports whether this node holds its own published backup.
func (m *Mesh) HasOwnBackup(ctx context.Context) bool {
	var one int
	return m.db.QueryRowContext(ctx, "SELECT 1 FROM mesh_records WHERE kind = ? AND id = ? AND deleted = 0", KindBackup, m.ID.ID).Scan(&one) == nil
}
