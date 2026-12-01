package sched

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/amenyxia/llbox/internal/expr"
)

// Loaded describes one live instance for planning.
type Loaded struct {
	ID        string    `json:"id"` // engine instance id
	InstallID string    `json:"install_id"`
	ModelID   string    `json:"model_id,omitempty"`
	Kind      string    `json:"kind"`      // runner | service
	Claims    Resources `json:"claims"`    // what it holds while not freed
	Freed     bool      `json:"freed"`     // free action ran: holds ~nothing
	CanFree   bool      `json:"can_free"`  // recipe defines a free action
	Prefer    string    `json:"prefer"`    // recipe preference: free | stop
	LastUsed  time.Time `json:"last_used"` // last request (or start)
	Starting  bool      `json:"starting,omitempty"`
}

func (l *Loaded) names() []string { return names(l.InstallID, l.ModelID) }

func names(installID, modelID string) []string {
	if modelID == "" {
		return []string{installID}
	}
	return []string{modelID, installID, installID + "/" + modelID}
}

// Target is what is about to load.
type Target struct {
	ID        string    `json:"id"` // engine instance id it will have
	InstallID string    `json:"install_id"`
	ModelID   string    `json:"model_id,omitempty"`
	Kind      string    `json:"kind"`
	Claims    Resources `json:"claims"`
}

func (t *Target) names() []string { return names(t.InstallID, t.ModelID) }

// Eviction is one step of a plan.
type Eviction struct {
	ID     string `json:"id"`
	Via    string `json:"via"`    // free | stop
	Reason string `json:"reason"` // human explanation
}

// Plan is the planner's decision for one load.
type Plan struct {
	Target   Target     `json:"target"`
	Loaded   bool       `json:"already_loaded"` // nothing to do
	Evict    []Eviction `json:"evict"`
	Fits     bool       `json:"fits"` // resources suffice after the evictions
	Capacity Resources  `json:"capacity"`
	Used     Resources  `json:"used_after"` // claims held after evictions, before the target
	Notes    []string   `json:"notes"`      // why things happened or couldn't
	Summary  string     `json:"summary"`    // one sentence for the UI
}

// planner holds working state for one Plan call.
type planner struct {
	p       *Policy
	t       Target
	loaded  []*Loaded
	victims map[string]*Eviction
	order   []string
	plan    *Plan
}

func (pl *planner) persistent(l *Loaded) bool {
	for _, g := range pl.p.GroupsOf(l.names()...) {
		if pl.p.Groups[g].Mode == ModePersistent {
			return true
		}
	}
	return false
}

// via resolves how to evict l: the rule's via, else the policy's
// preference, else the recipe's; free needs a free action.
func (pl *planner) via(l *Loaded, ruleVia string) string {
	v := ruleVia
	if v == "" {
		v = pl.p.PreferOf(l.names()...)
	}
	if v == "" {
		v = l.Prefer
	}
	if v == ViaFree && !l.CanFree {
		v = ViaStop
	}
	if v != ViaFree {
		v = ViaStop
	}
	return v
}

// evict schedules l for eviction unless it's persistent or already freed
// (for a free). A later, stronger mode (stop) upgrades an earlier free.
func (pl *planner) evict(l *Loaded, via, reason string) bool {
	if pl.persistent(l) {
		pl.note(fmt.Sprintf("%s is persistent, so it stays loaded (%s)", l.ID, reason))
		return false
	}
	if via == ViaFree && l.Freed {
		return false
	}
	if e, ok := pl.victims[l.ID]; ok {
		if e.Via == ViaFree && via == ViaStop {
			e.Via = ViaStop
		}
		return true
	}
	pl.victims[l.ID] = &Eviction{ID: l.ID, Via: via, Reason: reason}
	pl.order = append(pl.order, l.ID)
	return true
}

func (pl *planner) note(s string) { pl.plan.Notes = append(pl.plan.Notes, s) }

// remaining reports whether l still holds its claims after the planned
// evictions.
func (pl *planner) holding(l *Loaded) bool {
	if l.Freed {
		return false
	}
	if e, ok := pl.victims[l.ID]; ok {
		_ = e
		return false // free and stop both release the claims
	}
	return true
}

// alive reports whether l still counts as loaded (freed processes count;
// only stops remove them).
func (pl *planner) alive(l *Loaded) bool {
	if e, ok := pl.victims[l.ID]; ok && e.Via == ViaStop {
		return false
	}
	return true
}

func (pl *planner) selects(s Selector, l *Loaded) bool {
	if s.Kind != "" && s.Kind != l.Kind {
		return false
	}
	if s.Target != "" && !match(s.Target, l.names()...) {
		return false
	}
	if s.Group != "" {
		in := false
		for _, g := range pl.p.GroupsOf(l.names()...) {
			if g == s.Group {
				in = true
			}
		}
		if !in {
			return false
		}
	}
	return true
}

// candidates returns evictable instances not yet chosen, lowest priority
// first, then least recently used.
func (pl *planner) candidates(filter func(*Loaded) bool) []*Loaded {
	var out []*Loaded
	for _, l := range pl.loaded {
		if pl.persistent(l) || (filter != nil && !filter(l)) {
			continue
		}
		out = append(out, l)
	}
	sort.SliceStable(out, func(i, j int) bool {
		pi, pj := pl.p.PriorityOf(out[i].names()...), pl.p.PriorityOf(out[j].names()...)
		if pi != pj {
			return pi < pj
		}
		if !out[i].LastUsed.Equal(out[j].LastUsed) {
			return out[i].LastUsed.Before(out[j].LastUsed)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (pl *planner) env() expr.Env {
	groups := []any{}
	for _, g := range pl.p.GroupsOf(pl.t.names()...) {
		groups = append(groups, g)
	}
	loaded := []any{}
	for _, l := range pl.loaded {
		lg := []any{}
		for _, g := range pl.p.GroupsOf(l.names()...) {
			lg = append(lg, g)
		}
		loaded = append(loaded, map[string]any{
			"id": l.ID, "model": l.ModelID, "install": l.InstallID, "kind": l.Kind, "groups": lg, "freed": l.Freed,
		})
	}
	id := pl.t.ModelID
	if id == "" {
		id = pl.t.InstallID
	}
	return expr.Env{
		"loading": map[string]any{"id": id, "model": pl.t.ModelID, "install": pl.t.InstallID, "kind": pl.t.Kind, "groups": groups},
		"loaded":  loaded,
	}
}

// Plan decides what must be evicted for t to load, given the instances
// currently up and the node's capacity (resources missing from capacity are
// not checked). It never evicts t itself or persistent instances.
func (p *Policy) Plan(capacity Resources, current []Loaded, t Target) Plan {
	plan := Plan{Target: t, Capacity: capacity, Evict: []Eviction{}, Notes: []string{}, Used: Resources{}}
	pl := &planner{p: p, t: t, victims: map[string]*Eviction{}, plan: &plan}
	for i := range current {
		l := &current[i]
		if l.ID == t.ID {
			if !l.Freed {
				plan.Loaded, plan.Fits = true, true
				plan.Summary = t.ID + " is already loaded."
				return plan
			}
			continue // a freed target reclaims its memory: plan as a load
		}
		pl.loaded = append(pl.loaded, l)
	}

	// 1. Groups.
	tGroups := p.GroupsOf(t.names()...)
	inGroup := func(l *Loaded, g string) bool {
		for _, lg := range p.GroupsOf(l.names()...) {
			if lg == g {
				return true
			}
		}
		return false
	}
	for _, g := range tGroups {
		switch p.Groups[g].Mode {
		case ModeSwap:
			for _, l := range pl.loaded {
				if inGroup(l, g) {
					pl.evict(l, pl.via(l, ""), fmt.Sprintf("only one of group %q runs at a time", g))
				}
			}
		case ModeExclusive:
			for _, l := range pl.loaded {
				if !inGroup(l, g) {
					pl.evict(l, pl.via(l, ""), fmt.Sprintf("group %q runs alone", g))
				}
			}
		}
	}
	// Loaded members of an exclusive group the target isn't in must go.
	for _, l := range pl.loaded {
		for _, g := range p.GroupsOf(l.names()...) {
			if p.Groups[g].Mode != ModeExclusive {
				continue
			}
			in := false
			for _, tg := range tGroups {
				in = in || tg == g
			}
			if !in {
				pl.evict(l, pl.via(l, ""), fmt.Sprintf("group %q runs alone", g))
			}
		}
	}

	// 2. Rules: the first matching evict rule applies; max_loaded caps.
	env := pl.env()
	evictDone := false
	maxLoaded := 0
	for i, r := range p.Rules {
		if r.Idle != nil {
			continue
		}
		ok, err := evalWhen(r.When, env)
		if err != nil {
			pl.note(fmt.Sprintf("rule %d skipped: %v", i+1, err))
			continue
		}
		if !ok {
			continue
		}
		if r.Evict != nil && !evictDone {
			evictDone = true
			for _, l := range pl.loaded {
				if pl.selects(r.Evict.Selector, l) {
					pl.evict(l, pl.via(l, r.Evict.Via), fmt.Sprintf("rule %d", i+1))
				}
			}
		}
		if r.MaxLoaded > 0 && (maxLoaded == 0 || r.MaxLoaded < maxLoaded) {
			maxLoaded = r.MaxLoaded
		}
	}
	if maxLoaded > 0 {
		count := 1 // the target
		for _, l := range pl.loaded {
			if pl.alive(l) {
				count++
			}
		}
		for _, l := range pl.candidates(pl.alive) {
			if count <= maxLoaded {
				break
			}
			if pl.evict(l, ViaStop, fmt.Sprintf("at most %d loaded at once", maxLoaded)) {
				count--
			}
		}
		if count > maxLoaded {
			pl.note(fmt.Sprintf("can't get under %d loaded: the rest are persistent", maxLoaded))
		}
	}

	// 3. Resources.
	need := func() map[string]Bytes {
		over := map[string]Bytes{}
		used := Resources{}
		for _, l := range pl.loaded {
			if pl.holding(l) {
				for r, b := range l.Claims {
					used[r] += b
				}
			}
		}
		for r, b := range t.Claims {
			c, ok := capacity[r]
			if !ok {
				continue
			}
			avail := c - p.Reserve[r] - used[r]
			if b > avail {
				over[r] = b - avail
			}
		}
		plan.Used = used
		return over
	}
	over := need()
	for len(over) > 0 {
		var pick *Loaded
		for _, l := range pl.candidates(pl.holding) {
			for r := range over {
				if l.Claims[r] > 0 {
					pick = l
					break
				}
			}
			if pick != nil {
				break
			}
		}
		if pick == nil {
			break
		}
		var res []string
		for r := range over {
			if pick.Claims[r] > 0 {
				res = append(res, r)
			}
		}
		sort.Strings(res)
		pl.evict(pick, pl.via(pick, ""), "needs room on "+strings.Join(res, ", "))
		over = need()
	}
	plan.Fits = len(over) == 0
	if !plan.Fits {
		var parts []string
		for r, b := range over {
			parts = append(parts, fmt.Sprintf("%s short by %s", r, b))
		}
		sort.Strings(parts)
		pl.note("not enough memory even after evicting everything allowed: " + strings.Join(parts, "; "))
	}

	for _, id := range pl.order {
		plan.Evict = append(plan.Evict, *pl.victims[id])
	}
	plan.Summary = summarize(&plan)
	return plan
}

func summarize(p *Plan) string {
	what := p.Target.ModelID
	if what == "" {
		what = p.Target.InstallID
	}
	if len(p.Evict) == 0 {
		if p.Fits {
			return "Loading " + what + " needs nothing else unloaded."
		}
		return "Loading " + what + " won't fit, and nothing can be unloaded to make room."
	}
	var frees, stops []string
	for _, e := range p.Evict {
		if e.Via == ViaFree {
			frees = append(frees, e.ID)
		} else {
			stops = append(stops, e.ID)
		}
	}
	var parts []string
	if len(frees) > 0 {
		parts = append(parts, "free "+joinAnd(frees)+" memory")
	}
	if len(stops) > 0 {
		parts = append(parts, "stop "+joinAnd(stops))
	}
	s := "Loading " + what + " will " + strings.Join(parts, " and ") + "."
	if !p.Fits {
		s += " It still may not fit."
	}
	return s
}

func joinAnd(s []string) string {
	switch len(s) {
	case 1:
		return s[0]
	case 2:
		return s[0] + " and " + s[1]
	}
	return strings.Join(s[:len(s)-1], ", ") + " and " + s[len(s)-1]
}

// IdleVictims returns the instances idle rules want unloaded at now. The
// first idle rule selecting an instance decides; persistent groups are
// exempt; freed instances only get stopped (a free would do nothing).
func (p *Policy) IdleVictims(current []Loaded, now time.Time) []Eviction {
	pl := &planner{p: p, victims: map[string]*Eviction{}, plan: &Plan{}}
	var out []Eviction
	for i := range current {
		l := &current[i]
		if l.Starting || pl.persistent(l) {
			continue
		}
		for _, r := range p.Rules {
			if r.Idle == nil || !pl.selects(r.Idle.Selector, l) {
				continue
			}
			if idle := now.Sub(l.LastUsed); idle >= r.Idle.After.Duration {
				v := pl.via(l, r.Idle.Via)
				if v == ViaFree && l.Freed {
					break
				}
				out = append(out, Eviction{ID: l.ID, Via: v, Reason: fmt.Sprintf("idle for %s", idle.Truncate(time.Minute))})
			}
			break
		}
	}
	return out
}
