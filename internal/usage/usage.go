// Package usage meters inference and mount traffic per API key: it enforces
// rate, concurrency and quota limits on the hot path without touching the
// database (after a per-key warm-up), records usage in daily buckets, and
// prices usage per target (DESIGN.md section 8 and 12.3).
package usage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/amenyxia/llbox/internal/costs"
	"github.com/amenyxia/llbox/internal/store"
)

// Usage units. "cost" is money in the owner's currency.
const (
	UnitRequests  = "requests"
	UnitTokensIn  = "tokens_in"
	UnitTokensOut = "tokens_out"
	// UnitTokensCached counts prompt tokens the engine reused from its
	// prompt cache. They are not counted in UnitTokensIn.
	UnitTokensCached = "tokens_cached"
	UnitImages       = "images"
	UnitAudioSeconds = "audio_seconds"
	UnitGPUSeconds   = "gpu_seconds"
	UnitCost         = "cost"
)

var knownUnits = map[string]bool{
	UnitRequests: true, UnitTokensIn: true, UnitTokensOut: true, UnitTokensCached: true,
	UnitImages: true, UnitAudioSeconds: true, UnitGPUSeconds: true, UnitCost: true,
}

// Units maps a unit name to an amount.
type Units map[string]float64

// Quota caps one unit over a UTC calendar period.
type Quota struct {
	Unit   string  `json:"unit"`             // a usage unit or "cost"
	Period string  `json:"period"`           // day | month (UTC calendar)
	Max    float64 `json:"max"`              // refuse new requests once usage is at or over this
	Target string  `json:"target,omitempty"` // glob over targets; "" = all
}

// Limits is the per-key limit set. The zero value means unlimited.
type Limits struct {
	RPM        int     `json:"rpm,omitempty"`        // requests per rolling minute
	Concurrent int     `json:"concurrent,omitempty"` // in-flight requests
	Quotas     []Quota `json:"quotas,omitempty"`     // spend caps are quotas on unit "cost"
	WarnAt     float64 `json:"warn_at,omitempty"`    // 0..1 fraction of a quota that triggers a warning
}

func (l Limits) isZero() bool {
	return l.RPM == 0 && l.Concurrent == 0 && len(l.Quotas) == 0 && l.WarnAt == 0
}

func (l Limits) clone() Limits {
	l.Quotas = append([]Quota(nil), l.Quotas...)
	return l
}

// Validate checks the limits for sanity.
func (l *Limits) Validate() error {
	if l.RPM < 0 {
		return errors.New("rpm must not be negative")
	}
	if l.Concurrent < 0 {
		return errors.New("concurrent must not be negative")
	}
	if math.IsNaN(l.WarnAt) || l.WarnAt < 0 || l.WarnAt > 1 {
		return errors.New("warn_at must be between 0 and 1")
	}
	for i, q := range l.Quotas {
		if !knownUnits[q.Unit] {
			return fmt.Errorf("quota %d: unknown unit %q", i+1, q.Unit)
		}
		if q.Period != "day" && q.Period != "month" {
			return fmt.Errorf("quota %d: period must be \"day\" or \"month\"", i+1)
		}
		if math.IsNaN(q.Max) || math.IsInf(q.Max, 0) || q.Max <= 0 {
			return fmt.Errorf("quota %d: max must be a positive number", i+1)
		}
		if q.Target != "" {
			if _, err := path.Match(q.Target, ""); err != nil {
				return fmt.Errorf("quota %d: bad target pattern %q", i+1, q.Target)
			}
		}
	}
	return nil
}

// glob matches target against pattern. Unlike path.Match alone, "*" also
// matches across "/" so model ids such as "org/name" work with "org/*" and "*".
func glob(pattern, target string) bool {
	if pattern == "" {
		return true
	}
	ok, err := path.Match(strings.ReplaceAll(pattern, "/", "\x00"), strings.ReplaceAll(target, "/", "\x00"))
	return err == nil && ok
}

// ModelPrices maps model (or mount) patterns to a price per unit.
type ModelPrices map[string]Units

// ComputerPricing is what one computer costs to run and what it charges.
type ComputerPricing struct {
	// Hourly is what an hour of the computer costs (DESIGN §8).
	Hourly *costs.Hourly `json:"hourly,omitempty"`
	// Models are its prices per unit, by model pattern.
	Models ModelPrices `json:"models,omitempty"`
}

// Pricing is the group's pricing, keyed by computer (node id; prefixes can
// change, ids can't). The same model can cost differently on two computers.
type Pricing struct {
	Computers map[string]ComputerPricing `json:"computers,omitempty"`
}

// Empty reports whether nothing is priced.
func (p Pricing) Empty() bool { return len(p.Computers) == 0 }

// Cost prices u for target as served by computer.
func (p Pricing) Cost(computer, target string, u Units) float64 {
	return p.Computers[computer].Models.Cost(target, u)
}

// Lookup returns the prices of the most specific pattern matching target:
// an exact target beats a glob, a glob with more literal characters beats a
// shorter one, ties go to the lexically first pattern.
func (p ModelPrices) Lookup(target string) (Units, bool) {
	best, bestScore := "", -1
	for pat := range p {
		if pat != target && !glob(pat, target) {
			continue
		}
		score := 0
		if pat == target {
			score = 1 << 30
		} else {
			for _, r := range pat {
				if !strings.ContainsRune("*?[]\\", r) {
					score++
				}
			}
		}
		if score > bestScore || (score == bestScore && pat < best) {
			best, bestScore = pat, score
		}
	}
	if bestScore < 0 {
		return nil, false
	}
	return p[best], true
}

// Cost prices u for target using the most specific matching pattern (see
// Lookup). The "cost" unit is ignored.
func (p ModelPrices) Cost(target string, u Units) float64 {
	prices, ok := p.Lookup(target)
	if !ok {
		return 0
	}
	var total float64
	for unit, price := range prices {
		if unit == UnitCost {
			continue
		}
		total += price * u[unit]
	}
	return total
}

// LimitError is returned by Admit when a request is refused.
type LimitError struct {
	Limit   string    // "rpm" | "concurrent" | "quota:<unit>/<period>[:<target>]"
	Reset   time.Time // when it frees up (zero if unknown)
	Message string    // plain English
}

func (e *LimitError) Error() string { return e.Message }

// Row is one daily usage row.
type Row struct {
	KeyID, Target, Unit string
	Day                 time.Time // UTC midnight
	Amount              float64
	// Node is the computer that counted it (its node id).
	Node string
}

// RemoteRow is one other computer's usage of one key, target, unit and day.
type RemoteRow struct {
	Node, KeyID, Target, Unit string
	Day                       int // yyyymmdd, UTC
	Amount                    float64
}

// RemoteRows lists other computers' usage with from <= day <= to (yyyymmdd);
// keyID "*" means every key.
type RemoteRows func(ctx context.Context, keyID string, from, to int) ([]RemoteRow, error)

type pkey struct {
	key, target, unit string
	day               int
}

type keyState struct {
	mu       sync.Mutex
	loaded   bool
	limits   Limits
	dayNum   int              // yyyymmdd of the loaded day totals
	monthNum int              // yyyymm
	day      map[string]Units // target -> totals
	month    map[string]Units
	stamps   []time.Time // request times within the last minute (only when RPM > 0)
	inflight int
}

// Meter enforces limits and records usage. Safe for concurrent use.
type Meter struct {
	db  *store.DB
	now func() time.Time

	mu   sync.Mutex
	keys map[string]*keyState

	pmu     sync.Mutex
	pending map[pkey]float64

	flushMu sync.Mutex

	remote   RemoteUsage        // other mesh nodes' usage; nil = single node
	rows     RemoteRows         // the same, per computer, for the usage pages
	self     string             // this computer's node id (Row.Node of its own usage)
	onChange func(keyID string) // limits written locally (mesh capture)
}

// SetOnChange registers a hook called after a key's limits are written.
func (m *Meter) SetOnChange(f func(keyID string)) { m.onChange = f }

// RemoteUsage returns other nodes' usage of keyID per target since day
// fromDay (yyyymmdd, UTC), split into today and this month.
type RemoteUsage func(ctx context.Context, keyID string, today int) (day, month map[string]Units, err error)

// SetRemote makes quotas count usage on the other nodes of the mesh too
// (DESIGN §15: per-node G-counters, enforced on the mesh-wide sum). Set it
// before serving.
func (m *Meter) SetRemote(f RemoteUsage) { m.remote = f }

// SetMesh makes the usage pages show the whole group: other computers' rows
// come from rows. self is this computer's node id. Set it before serving.
func (m *Meter) SetMesh(self string, rows RemoteRows) { m.self, m.rows = self, rows }

// Prune forgets daily usage older than keepDays days.
func (m *Meter) Prune(ctx context.Context, keepDays int) error {
	_, err := m.db.ExecContext(ctx, "DELETE FROM usage_daily WHERE day < ?", dayNum(m.now().AddDate(0, 0, -keepDays)))
	return err
}

// ReloadLimits re-reads a key's limits after they changed elsewhere (mesh
// replication). Usage totals are kept.
func (m *Meter) ReloadLimits(ctx context.Context, keyID string) error {
	ks := m.state(keyID)
	ks.mu.Lock()
	defer ks.mu.Unlock()
	if !ks.loaded {
		return nil // loaded fresh on first use
	}
	var lim Limits
	var raw string
	err := m.db.QueryRowContext(ctx, "SELECT limits FROM key_limits WHERE key_id = ?", keyID).Scan(&raw)
	switch {
	case err == sql.ErrNoRows:
	case err != nil:
		return err
	default:
		if err := json.Unmarshal([]byte(raw), &lim); err != nil {
			return err
		}
	}
	ks.limits = lim
	if lim.RPM == 0 {
		ks.stamps = nil
	}
	return nil
}

// NewMeter creates a Meter. A nil now means time.Now.
func NewMeter(db *store.DB, now func() time.Time) *Meter {
	if now == nil {
		now = time.Now
	}
	return &Meter{db: db, now: func() time.Time { return now().UTC() }, keys: map[string]*keyState{}, pending: map[pkey]float64{}}
}

func dayNum(t time.Time) int {
	y, mo, d := t.UTC().Date()
	return y*10000 + int(mo)*100 + d
}

func dayTime(n int) time.Time {
	return time.Date(n/10000, time.Month(n/100%100), n%100, 0, 0, 0, 0, time.UTC)
}

func (m *Meter) state(keyID string) *keyState {
	m.mu.Lock()
	defer m.mu.Unlock()
	ks := m.keys[keyID]
	if ks == nil {
		ks = &keyState{}
		m.keys[keyID] = ks
	}
	return ks
}

// ensure loads limits and current-month totals on first use and rolls the
// period counters over. Caller holds ks.mu.
func (m *Meter) ensure(ctx context.Context, keyID string, ks *keyState, now time.Time) error {
	if !ks.loaded {
		var lim Limits
		var raw string
		err := m.db.QueryRowContext(ctx, "SELECT limits FROM key_limits WHERE key_id = ?", keyID).Scan(&raw)
		switch {
		case err == sql.ErrNoRows:
		case err != nil:
			return err
		default:
			if err := json.Unmarshal([]byte(raw), &lim); err != nil {
				return fmt.Errorf("stored limits for key are corrupt: %w", err)
			}
		}
		today := dayNum(now)
		first := today - today%100 + 1
		rows, err := m.db.QueryContext(ctx,
			"SELECT target, unit, day, amount FROM usage_daily WHERE key_id = ? AND day >= ? AND day <= ?",
			keyID, first, first+30)
		if err != nil {
			return err
		}
		day, month := map[string]Units{}, map[string]Units{}
		for rows.Next() {
			var target, unit string
			var d int
			var amt float64
			if err := rows.Scan(&target, &unit, &d, &amt); err != nil {
				rows.Close()
				return err
			}
			addTo(month, target, unit, amt)
			if d == today {
				addTo(day, target, unit, amt)
			}
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		ks.limits, ks.day, ks.month = lim, day, month
		ks.dayNum, ks.monthNum = today, today/100
		ks.loaded = true
		return nil
	}
	if today := dayNum(now); today != ks.dayNum {
		ks.dayNum, ks.day = today, map[string]Units{}
		if today/100 != ks.monthNum {
			ks.monthNum, ks.month = today/100, map[string]Units{}
		}
	}
	return nil
}

func addTo(m map[string]Units, target, unit string, amt float64) {
	u := m[target]
	if u == nil {
		u = Units{}
		m[target] = u
	}
	u[unit] += amt
}

func sumTargets(m map[string]Units, unit, pattern string) float64 {
	var s float64
	for t, u := range m {
		if glob(pattern, t) {
			s += u[unit]
		}
	}
	return s
}

// Limits returns the key's limits (zero Limits if unset).
func (m *Meter) Limits(ctx context.Context, keyID string) (Limits, error) {
	ks := m.state(keyID)
	ks.mu.Lock()
	defer ks.mu.Unlock()
	if err := m.ensure(ctx, keyID, ks, m.now()); err != nil {
		return Limits{}, err
	}
	return ks.limits.clone(), nil
}

// SetLimits stores the key's limits; the zero value deletes them. The change
// takes effect immediately for new requests.
func (m *Meter) SetLimits(ctx context.Context, keyID string, l Limits) error {
	if err := m.setLimits(ctx, keyID, l); err != nil {
		return err
	}
	if m.onChange != nil {
		m.onChange(keyID)
	}
	return nil
}

func (m *Meter) setLimits(ctx context.Context, keyID string, l Limits) error {
	if err := l.Validate(); err != nil {
		return err
	}
	ks := m.state(keyID)
	ks.mu.Lock()
	defer ks.mu.Unlock()
	if err := m.ensure(ctx, keyID, ks, m.now()); err != nil {
		return err
	}
	if l.isZero() {
		if _, err := m.db.ExecContext(ctx, "DELETE FROM key_limits WHERE key_id = ?", keyID); err != nil {
			return err
		}
		ks.limits, ks.stamps = Limits{}, nil
		return nil
	}
	raw, err := json.Marshal(l)
	if err != nil {
		return err
	}
	if _, err := m.db.ExecContext(ctx,
		"INSERT INTO key_limits(key_id, limits, updated_at) VALUES(?, ?, ?) ON CONFLICT(key_id) DO UPDATE SET limits = excluded.limits, updated_at = excluded.updated_at",
		keyID, string(raw), store.Now()); err != nil {
		return err
	}
	ks.limits = l.clone()
	if l.RPM == 0 {
		ks.stamps = nil
	}
	return nil
}

// DeleteKey removes the key's limits (usage history is kept).
func (m *Meter) DeleteKey(ctx context.Context, keyID string) error {
	return m.SetLimits(ctx, keyID, Limits{})
}

// Admission is a granted request slot.
type Admission struct {
	// Warnings lists quotas that are past the key's WarnAt threshold.
	Warnings []string

	m      *Meter
	ks     *keyState
	keyID  string
	target string
	mu     sync.Mutex
	done   bool
}

var unitNames = map[string]string{
	UnitRequests: "requests", UnitTokensIn: "input tokens", UnitTokensOut: "output tokens",
	UnitTokensCached: "cached input tokens",
	UnitImages:       "images", UnitAudioSeconds: "seconds of audio", UnitGPUSeconds: "seconds of GPU time",
}

func fmtAmount(v float64) string {
	var s string
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		s = strconv.FormatInt(int64(v), 10)
	} else {
		s = strconv.FormatFloat(v, 'f', 2, 64)
	}
	intPart, frac, _ := strings.Cut(s, ".")
	neg := strings.HasPrefix(intPart, "-")
	intPart = strings.TrimPrefix(intPart, "-")
	var b strings.Builder
	for i, r := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	out := b.String()
	if neg {
		out = "-" + out
	}
	if frac != "" {
		out += "." + frac
	}
	return out
}

func resetTime(q Quota, now time.Time) time.Time {
	y, mo, d := now.UTC().Date()
	if q.Period == "month" {
		return time.Date(y, mo+1, 1, 0, 0, 0, 0, time.UTC)
	}
	return time.Date(y, mo, d+1, 0, 0, 0, 0, time.UTC)
}

func fmtReset(t time.Time) string {
	return t.UTC().Format("15:04") + " UTC on " + strconv.Itoa(t.UTC().Day()) + t.UTC().Format(" January 2006")
}

func quotaWhat(q Quota) string {
	period := "daily"
	if q.Period == "month" {
		period = "monthly"
	}
	var what string
	if q.Unit == UnitCost {
		what = period + " spending limit of " + fmtAmount(q.Max)
	} else {
		name := unitNames[q.Unit]
		if name == "" {
			name = q.Unit
		}
		what = period + " allowance of " + fmtAmount(q.Max) + " " + name
	}
	if q.Target != "" {
		what += " for " + q.Target
	}
	return what
}

func quotaID(q Quota) string {
	s := "quota:" + q.Unit + "/" + q.Period
	if q.Target != "" {
		s += ":" + q.Target
	}
	return s
}

// Admit checks rpm, concurrency and quotas for a request by keyID to target
// and, if allowed, reserves a concurrency slot and counts the request for the
// rate limit. A quota is refused once usage is already at or over its Max;
// a request's own size is unknown in advance, so the last request may
// overshoot. keyID "" (signed-in accounts) is always admitted. After the
// key's first use Admit does not touch the database. Refusals are
// *LimitError values.
func (m *Meter) Admit(ctx context.Context, keyID, target string) (*Admission, error) {
	ks := m.state(keyID)
	ks.mu.Lock()
	defer ks.mu.Unlock()
	now := m.now()
	if err := m.ensure(ctx, keyID, ks, now); err != nil {
		if keyID == "" {
			return &Admission{m: m, ks: ks, keyID: keyID, target: target}, nil
		}
		return nil, err
	}
	adm := &Admission{m: m, ks: ks, keyID: keyID, target: target}
	if keyID == "" {
		ks.inflight++
		return adm, nil
	}
	l := ks.limits
	if l.RPM > 0 {
		cut := now.Add(-time.Minute)
		i := 0
		for i < len(ks.stamps) && !ks.stamps[i].After(cut) {
			i++
		}
		ks.stamps = ks.stamps[i:]
		if len(ks.stamps) >= l.RPM {
			reset := ks.stamps[len(ks.stamps)-l.RPM].Add(time.Minute)
			wait := int(math.Ceil(reset.Sub(now).Seconds()))
			if wait < 1 {
				wait = 1
			}
			return nil, &LimitError{Limit: "rpm", Reset: reset, Message: fmt.Sprintf(
				"This key is limited to %s requests per minute and has used them all. Please try again in %d seconds.", fmtAmount(float64(l.RPM)), wait)}
		}
	}
	if l.Concurrent > 0 && ks.inflight >= l.Concurrent {
		return nil, &LimitError{Limit: "concurrent", Message: fmt.Sprintf(
			"This key can only run %s at a time and that many are already running. Please wait for one to finish and try again.",
			plural(l.Concurrent, "request"))}
	}
	var rDay, rMonth map[string]Units
	if m.remote != nil && len(l.Quotas) > 0 {
		// Best effort: if the mesh view is unavailable, enforce on local
		// usage rather than refusing service.
		rDay, rMonth, _ = m.remote(ctx, keyID, dayNum(now))
	}
	for _, q := range l.Quotas {
		if !glob(q.Target, target) {
			continue
		}
		tot, rtot := ks.day, rDay
		if q.Period == "month" {
			tot, rtot = ks.month, rMonth
		}
		used := sumTargets(tot, q.Unit, q.Target) + sumTargets(rtot, q.Unit, q.Target)
		reset := resetTime(q, now)
		if used >= q.Max {
			return nil, &LimitError{Limit: quotaID(q), Reset: reset, Message: fmt.Sprintf(
				"This key has used up its %s. It resets at %s.", quotaWhat(q), fmtReset(reset))}
		}
		if l.WarnAt > 0 && used >= l.WarnAt*q.Max {
			adm.Warnings = append(adm.Warnings, fmt.Sprintf(
				"This key has used %d%% of its %s. It resets at %s.", int(used/q.Max*100), quotaWhat(q), fmtReset(reset)))
		}
	}
	if l.RPM > 0 {
		ks.stamps = append(ks.stamps, now)
	}
	ks.inflight++
	return adm, nil
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmtAmount(float64(n)) + " " + word + "s"
}

// Done records the request's units (plus "requests": 1, unless u already
// carries it, and "cost" when cost > 0) and releases the concurrency slot.
// It is idempotent; only the first call counts.
func (a *Admission) Done(u Units, cost float64) {
	if a == nil {
		return
	}
	a.mu.Lock()
	if a.done {
		a.mu.Unlock()
		return
	}
	a.done = true
	a.mu.Unlock()

	rec := make(Units, len(u)+2)
	for k, v := range u {
		if v != 0 && !math.IsNaN(v) && !math.IsInf(v, 0) {
			rec[k] = v
		}
	}
	if _, ok := rec[UnitRequests]; !ok {
		rec[UnitRequests] = 1
	}
	if cost > 0 && !math.IsInf(cost, 0) {
		rec[UnitCost] += cost
	}
	now := a.m.now()
	day := dayNum(now)

	a.ks.mu.Lock()
	if a.ks.inflight > 0 {
		a.ks.inflight--
	}
	if a.ks.loaded {
		if day != a.ks.dayNum {
			a.ks.dayNum, a.ks.day = day, map[string]Units{}
			if day/100 != a.ks.monthNum {
				a.ks.monthNum, a.ks.month = day/100, map[string]Units{}
			}
		}
		for unit, v := range rec {
			addTo(a.ks.day, a.target, unit, v)
			addTo(a.ks.month, a.target, unit, v)
		}
	}
	a.ks.mu.Unlock()

	a.m.pmu.Lock()
	for unit, v := range rec {
		a.m.pending[pkey{a.keyID, a.target, unit, day}] += v
	}
	a.m.pmu.Unlock()
}

// Flush writes buffered usage to the database in one transaction.
func (m *Meter) Flush(ctx context.Context) error {
	m.flushMu.Lock()
	defer m.flushMu.Unlock()
	m.pmu.Lock()
	batch := m.pending
	m.pending = map[pkey]float64{}
	m.pmu.Unlock()
	if len(batch) == 0 {
		return nil
	}
	err := m.write(ctx, batch)
	if err != nil {
		m.pmu.Lock()
		for k, v := range batch {
			m.pending[k] += v
		}
		m.pmu.Unlock()
	}
	return err
}

func (m *Meter) write(ctx context.Context, batch map[pkey]float64) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx,
		"INSERT INTO usage_daily(key_id, target, unit, day, amount) VALUES(?, ?, ?, ?, ?) ON CONFLICT(key_id, target, unit, day) DO UPDATE SET amount = amount + excluded.amount")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for k, v := range batch {
		if _, err := stmt.ExecContext(ctx, k.key, k.target, k.unit, k.day, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Run flushes every 5 seconds until ctx ends, then flushes once more.
func (m *Meter) Run(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			fctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			_ = m.Flush(fctx)
			cancel()
			return
		case <-t.C:
			_ = m.Flush(ctx)
		}
	}
}

// Usage returns daily rows for keyID ("*" = all keys) with from <= day <= to
// (UTC days), including usage not yet flushed. With a mesh it is the whole
// group's: one row per computer, so the rows add up to what limits enforce.
func (m *Meter) Usage(ctx context.Context, keyID string, from, to time.Time) ([]Row, error) {
	if err := m.Flush(ctx); err != nil {
		return nil, err
	}
	q := "SELECT key_id, target, unit, day, amount FROM usage_daily WHERE day >= ? AND day <= ?"
	args := []any{dayNum(from), dayNum(to)}
	if keyID != "*" {
		q += " AND key_id = ?"
		args = append(args, keyID)
	}
	q += " ORDER BY day, key_id, target, unit"
	rows, err := m.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		var r Row
		var d int
		if err := rows.Scan(&r.KeyID, &r.Target, &r.Unit, &d, &r.Amount); err != nil {
			return nil, err
		}
		r.Day = dayTime(d)
		r.Node = m.self
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if m.rows != nil {
		rem, err := m.rows(ctx, keyID, dayNum(from), dayNum(to))
		if err != nil {
			return nil, err
		}
		for _, c := range rem {
			out = append(out, Row{KeyID: c.KeyID, Target: c.Target, Unit: c.Unit, Day: dayTime(c.Day), Amount: c.Amount, Node: c.Node})
		}
		sort.SliceStable(out, func(i, j int) bool {
			a, b := out[i], out[j]
			if !a.Day.Equal(b.Day) {
				return a.Day.Before(b.Day)
			}
			if a.KeyID != b.KeyID {
				return a.KeyID < b.KeyID
			}
			if a.Target != b.Target {
				return a.Target < b.Target
			}
			if a.Unit != b.Unit {
				return a.Unit < b.Unit
			}
			return a.Node < b.Node
		})
	}
	return out, nil
}

// Totals returns the key's current-period totals: period ("day" | "month")
// to units, summed over all targets.
func (m *Meter) Totals(ctx context.Context, keyID string) (map[string]Units, error) {
	if err := m.Flush(ctx); err != nil {
		return nil, err
	}
	ks := m.state(keyID)
	ks.mu.Lock()
	defer ks.mu.Unlock()
	if err := m.ensure(ctx, keyID, ks, m.now()); err != nil {
		return nil, err
	}
	sum := func(src map[string]Units) Units {
		out := Units{}
		for _, u := range src {
			for k, v := range u {
				out[k] += v
			}
		}
		return out
	}
	day, month := sum(ks.day), sum(ks.month)
	if m.remote != nil && keyID != "" {
		// The same remote numbers a quota check adds (Admit), so what the
		// page shows is what is enforced.
		rDay, rMonth, err := m.remote(ctx, keyID, dayNum(m.now()))
		if err != nil {
			return nil, err
		}
		for _, u := range rDay {
			for k, v := range u {
				day[k] += v
			}
		}
		for _, u := range rMonth {
			for k, v := range u {
				month[k] += v
			}
		}
	}
	return map[string]Units{"day": day, "month": month}, nil
}

// ModelUnits are the units one finished model request used. tokensIn is the
// whole prompt; the part the engine served from its prompt cache is counted
// as its own unit (priced and limited separately), so tokens_in is only the
// prompt tokens that had to be worked out.
func ModelUnits(tokensIn, tokensOut, cached int64) Units {
	if cached < 0 {
		cached = 0
	}
	if cached > tokensIn {
		cached = tokensIn
	}
	u := Units{UnitTokensIn: float64(tokensIn - cached), UnitTokensOut: float64(tokensOut)}
	if cached > 0 {
		u[UnitTokensCached] = float64(cached)
	}
	return u
}
