package mesh

import (
	"context"
	"math"
	"net/http"
	"strconv"
	"time"
)

// Shared state: usage counters and hourly request rollups (DESIGN §15).
//
// Both are append-only per origin node, and every member re-serves what it
// holds for *all* origins, so a node's numbers reach every other member along
// any path: if C is offline, A still has C's last counts through B. A peer
// pulls by a cursor (seq) of the serving node's own change order, so a sync
// only carries what is new. Merging is idempotent and commutative (counters:
// max; rollups: insert once). Members only: workers send none and nothing
// from a worker is taken.

const (
	// CounterRetentionDays is how long usage counters are kept.
	CounterRetentionDays = 400
	// RollupRetentionDays is how long hourly rollups are kept.
	RollupRetentionDays = 90

	gossipPage = 2000
)

type gossipCursor struct{ c, r int64 }

func (m *Mesh) gossipCursor(peer string) gossipCursor {
	v, _ := m.gossipCur.Load(peer)
	gc, _ := v.(gossipCursor)
	return gc
}

func dayOf(t time.Time) int {
	y, mo, d := t.UTC().Date()
	return y*10000 + int(mo)*100 + d
}

// workerIDs are the peers that are workers: their numbers are never kept or
// passed on (members count worker traffic themselves).
func (m *Mesh) workerIDs(ctx context.Context) map[string]bool {
	out := map[string]bool{}
	rows, err := m.db.QueryContext(ctx, "SELECT id FROM mesh_peers WHERE role = ?", RoleWorker)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			out[id] = true
		}
	}
	return out
}

// nextSeq returns the next change number of table (caller holds gossipMu).
func (m *Mesh) maxSeq(ctx context.Context, table string) int64 {
	var n int64
	m.db.QueryRowContext(ctx, "SELECT COALESCE(MAX(seq), 0) FROM "+table).Scan(&n)
	return n
}

// ---- counters -------------------------------------------------------------

// mirrorOwnCounters copies this node's own usage into mesh_counters, where it
// is handed on like everyone else's. Once per run it takes everything kept;
// afterwards only the last few days can have changed.
func (m *Mesh) mirrorOwnCounters(ctx context.Context) {
	if m.d.LocalCounters == nil {
		return
	}
	now := m.now()
	from := dayOf(now.AddDate(0, 0, -3))
	full := !m.ownFull.Load()
	if full {
		from = dayOf(now.AddDate(0, 0, -CounterRetentionDays))
	}
	rows, err := m.d.LocalCounters(ctx, from)
	if err != nil {
		m.log.Warn("mesh: reading own counters", "err", err)
		return
	}
	for i := range rows {
		rows[i].Node = m.ID.ID
	}
	if err := m.putCounters(ctx, rows, nil); err != nil {
		m.log.Warn("mesh: mirroring own counters", "err", err)
		return
	}
	if full {
		m.ownFull.Store(true)
	}
}

// putCounters stores rows (max wins). A row of an excluded node is skipped.
func (m *Mesh) putCounters(ctx context.Context, rows []CounterRow, skip map[string]bool) error {
	if len(rows) == 0 {
		return nil
	}
	oldest := dayOf(m.now().AddDate(0, 0, -CounterRetentionDays))
	m.gossipMu.Lock()
	defer m.gossipMu.Unlock()
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var seq int64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(seq), 0) FROM mesh_counters").Scan(&seq); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO mesh_counters (node_id, key_id, target, unit, day, amount, seq) VALUES (?,?,?,?,?,?,?)
		ON CONFLICT(node_id, key_id, target, unit, day) DO UPDATE SET amount = excluded.amount, seq = excluded.seq
		WHERE excluded.amount > mesh_counters.amount`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, c := range rows {
		if c.Node == "" || skip[c.Node] || c.Amount < 0 || math.IsNaN(c.Amount) || math.IsInf(c.Amount, 0) ||
			c.Day < oldest || c.Day > 99991231 {
			continue
		}
		seq++
		if _, err := stmt.ExecContext(ctx, c.Node, c.KeyID, c.Target, c.Unit, c.Day, c.Amount, seq); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// fillGossip adds the counters and rollups a peer has not seen yet (after its
// cursors cs and rs) to a sync answer. Called for members only.
func (m *Mesh) fillGossip(ctx context.Context, r *http.Request, c *Caller, resp *syncResponse) {
	cs, _ := strconv.ParseInt(r.URL.Query().Get("cs"), 10, 64)
	rs, _ := strconv.ParseInt(r.URL.Query().Get("rs"), 10, 64)
	m.mirrorOwnCounters(ctx)
	workers := m.workerIDs(ctx)

	m.gossipMu.Lock()
	if cs > m.maxSeq(ctx, "mesh_counters") {
		cs = 0 // this node's numbering restarted: send it all again
	}
	if rs > m.maxSeq(ctx, "request_rollups") {
		rs = 0
	}
	m.gossipMu.Unlock()

	crows, cnext, cmore := m.countersSince(ctx, cs, c.Node, workers)
	rrows, rnext, rmore := m.rollupsSince(ctx, rs, c.Node, workers)
	resp.Counters, resp.CNext, resp.Rollups, resp.RNext = crows, cnext, rrows, rnext
	if cmore || rmore {
		resp.More = true
		return
	}
	resp.Origins = m.counterOrigins(ctx, workers)
}

func (m *Mesh) countersSince(ctx context.Context, since int64, except string, workers map[string]bool) ([]CounterRow, int64, bool) {
	rows, err := m.db.QueryContext(ctx, `SELECT node_id, key_id, target, unit, day, amount, seq FROM mesh_counters
		WHERE seq > ? AND node_id <> ? ORDER BY seq LIMIT ?`, since, except, gossipPage*2)
	if err != nil {
		return nil, since, false
	}
	defer rows.Close()
	var out []CounterRow
	next := since
	scanned := 0
	for rows.Next() {
		var c CounterRow
		if rows.Scan(&c.Node, &c.KeyID, &c.Target, &c.Unit, &c.Day, &c.Amount, &next) != nil {
			break
		}
		scanned++
		if workers[c.Node] {
			continue
		}
		out = append(out, c)
		if len(out) >= gossipPage {
			return out, next, true
		}
	}
	return out, next, scanned >= gossipPage*2
}

// counterOrigins is how fresh each node's counters are here. This node's own
// are as of now.
func (m *Mesh) counterOrigins(ctx context.Context, workers map[string]bool) map[string]int64 {
	out := map[string]int64{m.ID.ID: m.now().UnixMilli()}
	rows, err := m.db.QueryContext(ctx, "SELECT node_id, as_of FROM mesh_counter_origins")
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var at int64
		if rows.Scan(&id, &at) == nil && id != m.ID.ID && !workers[id] {
			out[id] = at
		}
	}
	return out
}

// takeGossip stores the counters, rollups and freshness a member sent, and
// moves this node's cursors on. A worker's own numbers are never taken (the
// caller only calls it for members), and neither is anything that claims to
// be this node's or a worker's.
func (m *Mesh) takeGossip(ctx context.Context, p *Peer, resp *syncResponse, gc *gossipCursor) {
	workers := m.workerIDs(ctx)
	skip := map[string]bool{m.ID.ID: true}
	for id := range workers {
		skip[id] = true
	}
	for i := range resp.Counters {
		if resp.Counters[i].Node == "" {
			resp.Counters[i].Node = p.ID
		}
	}
	if err := m.putCounters(ctx, resp.Counters, skip); err != nil {
		m.log.Warn("mesh: counters", "peer", p.Name, "err", err)
		return
	}
	if err := m.putRollups(ctx, resp.Rollups, skip); err != nil {
		m.log.Warn("mesh: rollups", "peer", p.Name, "err", err)
		return
	}
	if resp.CNext > gc.c {
		gc.c = resp.CNext
	}
	if resp.RNext > gc.r {
		gc.r = resp.RNext
	}
	m.gossipCur.Store(p.ID, *gc)
	if resp.More || resp.Origins == nil {
		return
	}
	now := m.now().UnixMilli()
	for id, at := range resp.Origins {
		if skip[id] || id == "" {
			continue
		}
		if at > now {
			at = now
		}
		m.db.ExecContext(ctx, `INSERT INTO mesh_counter_origins (node_id, as_of) VALUES (?, ?)
			ON CONFLICT(node_id) DO UPDATE SET as_of = MAX(as_of, excluded.as_of)`, id, at)
	}
}

// RemoteUsage sums other nodes' usage of keyID from day fromDay on, for
// mesh-wide quota enforcement. Revoked nodes still count; workers have none.
func (m *Mesh) RemoteUsage(ctx context.Context, keyID string, fromDay int) ([]CounterRow, error) {
	rows, err := m.db.QueryContext(ctx,
		"SELECT target, unit, day, SUM(amount) FROM mesh_counters WHERE key_id = ? AND day >= ? AND node_id <> ? GROUP BY target, unit, day",
		keyID, fromDay, m.ID.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CounterRow
	for rows.Next() {
		c := CounterRow{KeyID: keyID}
		if err := rows.Scan(&c.Target, &c.Unit, &c.Day, &c.Amount); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// RemoteUsageRows lists other nodes' usage, per node, with fromDay <= day <=
// toDay. keyID "*" means every key.
func (m *Mesh) RemoteUsageRows(ctx context.Context, keyID string, fromDay, toDay int) ([]CounterRow, error) {
	q := "SELECT node_id, key_id, target, unit, day, amount FROM mesh_counters WHERE day >= ? AND day <= ? AND node_id <> ?"
	args := []any{fromDay, toDay, m.ID.ID}
	if keyID != "*" {
		q += " AND key_id = ?"
		args = append(args, keyID)
	}
	q += " ORDER BY day, node_id, key_id, target, unit"
	rows, err := m.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CounterRow
	for rows.Next() {
		var c CounterRow
		if err := rows.Scan(&c.Node, &c.KeyID, &c.Target, &c.Unit, &c.Day, &c.Amount); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// CounterAsOf is when each node's counters were last current here (Unix ms),
// directly or through other nodes. This node is always current.
func (m *Mesh) CounterAsOf(ctx context.Context) map[string]int64 {
	return m.counterOrigins(ctx, m.workerIDs(ctx))
}

// ---- rollups --------------------------------------------------------------

// Rollup is what one member handled for one target in one closed hour,
// served by one computer. Sums and counts, so rollups of any hours and
// computers merge into correct averages.
type Rollup struct {
	Origin       string  `json:"origin"`
	Hour         int64   `json:"hour"` // Unix time / 3600
	Part         int64   `json:"part"`
	Computer     string  `json:"computer"`
	Target       string  `json:"target"`
	Requests     int64   `json:"requests"`
	Errors       int64   `json:"errors"`
	TokensIn     int64   `json:"tokens_in"`
	TokensOut    int64   `json:"tokens_out"`
	TokensCached int64   `json:"tokens_cached"`
	LatencyMS    float64 `json:"latency_ms"`
	LatencyN     int64   `json:"latency_n"`
	TTFTMS       float64 `json:"ttft_ms"`
	TTFTN        int64   `json:"ttft_n"`
	PPSum        float64 `json:"pp_sum"`
	PPN          int64   `json:"pp_n"`
	TGSum        float64 `json:"tg_sum"`
	TGN          int64   `json:"tg_n"`
	BusySeconds  float64 `json:"busy_seconds"`
}

// Add folds o into r (same hour or not: the sums just add up).
func (r *Rollup) Add(o Rollup) {
	r.Requests += o.Requests
	r.Errors += o.Errors
	r.TokensIn += o.TokensIn
	r.TokensOut += o.TokensOut
	r.TokensCached += o.TokensCached
	r.LatencyMS += o.LatencyMS
	r.LatencyN += o.LatencyN
	r.TTFTMS += o.TTFTMS
	r.TTFTN += o.TTFTN
	r.PPSum += o.PPSum
	r.PPN += o.PPN
	r.TGSum += o.TGSum
	r.TGN += o.TGN
	r.BusySeconds += o.BusySeconds
}

const rollupCols = `origin, hour, part, computer, target, requests, errors, tokens_in, tokens_out, tokens_cached,
	latency_ms, latency_n, ttft_ms, ttft_n, pp_sum, pp_n, tg_sum, tg_n, busy_seconds`

func (r *Rollup) args() []any {
	return []any{r.Origin, r.Hour, r.Part, r.Computer, r.Target, r.Requests, r.Errors, r.TokensIn, r.TokensOut, r.TokensCached,
		r.LatencyMS, r.LatencyN, r.TTFTMS, r.TTFTN, r.PPSum, r.PPN, r.TGSum, r.TGN, r.BusySeconds}
}

func (r *Rollup) valid() bool {
	for _, f := range []float64{r.LatencyMS, r.TTFTMS, r.PPSum, r.TGSum, r.BusySeconds} {
		if f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
			return false
		}
	}
	return r.Origin != "" && r.Computer != "" && r.Hour > 0 && r.Requests >= 0 && r.Errors >= 0 &&
		r.TokensIn >= 0 && r.TokensOut >= 0 && r.TokensCached >= 0 &&
		r.LatencyN >= 0 && r.TTFTN >= 0 && r.PPN >= 0 && r.TGN >= 0
}

// AddRollups writes this node's own closed hours. Rows are immutable: one
// that already exists is left as it is.
func (m *Mesh) AddRollups(ctx context.Context, rows []Rollup) error {
	for i := range rows {
		rows[i].Origin = m.ID.ID
	}
	return m.putRollups(ctx, rows, nil)
}

func (m *Mesh) putRollups(ctx context.Context, rows []Rollup, skip map[string]bool) error {
	if len(rows) == 0 {
		return nil
	}
	oldest := m.now().AddDate(0, 0, -RollupRetentionDays).Unix() / 3600
	m.gossipMu.Lock()
	defer m.gossipMu.Unlock()
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var seq int64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(seq), 0) FROM request_rollups").Scan(&seq); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO request_rollups (`+rollupCols+`, seq)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for i := range rows {
		r := &rows[i]
		if skip[r.Origin] || !r.valid() || r.Hour < oldest {
			continue
		}
		seq++
		if _, err := stmt.ExecContext(ctx, append(r.args(), seq)...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (m *Mesh) rollupsSince(ctx context.Context, since int64, except string, workers map[string]bool) ([]Rollup, int64, bool) {
	rows, err := m.db.QueryContext(ctx, `SELECT `+rollupCols+`, seq FROM request_rollups WHERE seq > ? AND origin <> ? ORDER BY seq LIMIT ?`,
		since, except, gossipPage*2)
	if err != nil {
		return nil, since, false
	}
	defer rows.Close()
	var out []Rollup
	next := since
	scanned := 0
	for rows.Next() {
		var r Rollup
		if scanRollup(rows, &r, &next) != nil {
			break
		}
		scanned++
		if workers[r.Origin] {
			continue
		}
		out = append(out, r)
		if len(out) >= gossipPage {
			return out, next, true
		}
	}
	return out, next, scanned >= gossipPage*2
}

func scanRollup(s scanner, r *Rollup, seq *int64) error {
	return s.Scan(&r.Origin, &r.Hour, &r.Part, &r.Computer, &r.Target, &r.Requests, &r.Errors, &r.TokensIn, &r.TokensOut, &r.TokensCached,
		&r.LatencyMS, &r.LatencyN, &r.TTFTMS, &r.TTFTN, &r.PPSum, &r.PPN, &r.TGSum, &r.TGN, &r.BusySeconds, seq)
}

// Rollups lists the stored rollups of the hours fromHour..toHour (Unix time /
// 3600, inclusive), from every member. computer "" means all computers.
func (m *Mesh) Rollups(ctx context.Context, fromHour, toHour int64, computer string) ([]Rollup, error) {
	q := `SELECT ` + rollupCols + `, seq FROM request_rollups WHERE hour >= ? AND hour <= ?`
	args := []any{fromHour, toHour}
	if computer != "" {
		q += " AND computer = ?"
		args = append(args, computer)
	}
	q += " ORDER BY hour, origin, computer, target, part"
	rows, err := m.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Rollup
	for rows.Next() {
		var r Rollup
		var seq int64
		if err := scanRollup(rows, &r, &seq); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Prune drops counters older than 400 days and rollups older than 90 days.
func (m *Mesh) Prune(ctx context.Context) error {
	m.gossipMu.Lock()
	defer m.gossipMu.Unlock()
	if _, err := m.db.ExecContext(ctx, "DELETE FROM mesh_counters WHERE day < ?", dayOf(m.now().AddDate(0, 0, -CounterRetentionDays))); err != nil {
		return err
	}
	_, err := m.db.ExecContext(ctx, "DELETE FROM request_rollups WHERE hour < ?", m.now().AddDate(0, 0, -RollupRetentionDays).Unix()/3600)
	return err
}
