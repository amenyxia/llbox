package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/amenyxia/llbox/internal/engine"
)

// Errors.
var (
	// ErrWontFit means the target needs more memory than can be freed.
	ErrWontFit = errors.New("not enough memory to load this, even after unloading everything allowed")
	// ErrFailed means the target started but never became ready.
	ErrFailed = errors.New("failed to start")
)

// Engine is the part of engine.Manager the scheduler drives.
type Engine interface {
	List() []engine.Instance
	Get(id string) (*engine.Instance, error)
	Evict(ctx context.Context, id, mode string) error
	Unfree(id string) error
	Meta(id string) (canFree bool, prefer string, err error)
}

// Publisher receives scheduler events.
type Publisher interface{ Publish(typ string, data any) }

// Options configure a Scheduler.
type Options struct {
	Engine Engine
	// Capacity returns the node's resources ("gpu0", "ram" → bytes).
	Capacity func(ctx context.Context) Resources
	// Claims returns what a live instance holds when the policy declares
	// nothing for it (an estimate; nil = unknown, never evicted for room).
	Claims func(ctx context.Context, x *engine.Instance) Resources
	// Drain waits for an instance's in-flight requests before eviction
	// (the gateway provides it). Optional.
	Drain func(ctx context.Context, id string) error
	// InFlight reports the number of active requests on an instance so
	// idle reaping never evicts an instance mid-request. Optional.
	InFlight func(id string) int
	Events   Publisher
	Log      *slog.Logger
	// Poll is how often Ensure checks readiness (default 250ms).
	Poll time.Duration
}

// Scheduler executes plans, one load at a time per node.
type Scheduler struct {
	o Options

	switchMu sync.Mutex // the per-node switch queue

	mu       sync.Mutex
	policy   *Policy
	lastUsed map[string]time.Time
}

// New returns a Scheduler using policy p (nil = empty policy).
func New(o Options, p *Policy) *Scheduler {
	if p == nil {
		p = &Policy{}
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.Poll <= 0 {
		o.Poll = 250 * time.Millisecond
	}
	return &Scheduler{o: o, policy: p, lastUsed: map[string]time.Time{}}
}

// Policy returns the current policy (do not modify it).
func (s *Scheduler) Policy() *Policy {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.policy
}

// SetPolicy replaces the policy (already validated).
func (s *Scheduler) SetPolicy(p *Policy) {
	s.mu.Lock()
	s.policy = p
	s.mu.Unlock()
}

// Touch records use of an instance (LRU and idle rules).
func (s *Scheduler) Touch(id string) {
	s.mu.Lock()
	s.lastUsed[id] = time.Now()
	s.mu.Unlock()
}

// Snapshot describes the live instances for planning.
func (s *Scheduler) Snapshot(ctx context.Context) []Loaded {
	p := s.Policy()
	var out []Loaded
	for _, x := range s.o.Engine.List() {
		if x.State != engine.StateStarting && x.State != engine.StateReady {
			continue
		}
		l := Loaded{ID: x.ID, InstallID: x.InstallID, Kind: x.Kind, Freed: x.Freed,
			Starting: x.State == engine.StateStarting}
		if x.Model != nil {
			l.ModelID = x.Model.ID
		}
		l.CanFree, l.Prefer, _ = s.o.Engine.Meta(x.ID)
		l.Claims = p.ClaimsOf(l.names()...)
		if l.Claims == nil && s.o.Claims != nil {
			l.Claims = s.o.Claims(ctx, &x)
		}
		s.mu.Lock()
		l.LastUsed = s.lastUsed[x.ID]
		s.mu.Unlock()
		if l.LastUsed.IsZero() {
			l.LastUsed = x.Started
		}
		out = append(out, l)
	}
	return out
}

// Capacity returns the node's resources as the scheduler sees them.
func (s *Scheduler) Capacity(ctx context.Context) Resources { return s.capacity(ctx) }

func (s *Scheduler) capacity(ctx context.Context) Resources {
	if s.o.Capacity == nil {
		return Resources{}
	}
	return s.o.Capacity(ctx)
}

// fill completes a target's id and claims (policy first).
func (s *Scheduler) fill(t Target) Target {
	if t.ID == "" {
		t.ID = engine.InstanceID(t.InstallID, t.ModelID)
	}
	if c := s.Policy().ClaimsOf(t.names()...); c != nil {
		t.Claims = c
	}
	return t
}

// DryRun returns the plan Ensure would execute now.
func (s *Scheduler) DryRun(ctx context.Context, t Target) Plan {
	t = s.fill(t)
	return s.Policy().Plan(s.capacity(ctx), s.Snapshot(ctx), t)
}

// Ensure makes t loaded and ready: it plans, evicts, starts (via start, which
// should call engine.Start) and waits for readiness. Loads are serialized;
// waiting for readiness is not, so concurrent requests for a loading target
// all wait for the same start. With force, a plan that doesn't fit runs
// anyway (the claims may be pessimistic).
func (s *Scheduler) Ensure(ctx context.Context, t Target, force bool, start func(ctx context.Context) error) (Plan, error) {
	t = s.fill(t)
	s.switchMu.Lock()
	plan := s.Policy().Plan(s.capacity(ctx), s.Snapshot(ctx), t)
	if plan.Loaded {
		s.switchMu.Unlock()
		return plan, s.waitReady(ctx, t.ID)
	}
	if !plan.Fits && !force {
		s.switchMu.Unlock()
		return plan, ErrWontFit
	}
	err := s.execute(ctx, plan, start)
	s.switchMu.Unlock()
	if err != nil {
		return plan, err
	}
	return plan, s.waitReady(ctx, t.ID)
}

func (s *Scheduler) execute(ctx context.Context, plan Plan, start func(ctx context.Context) error) error {
	s.publish("sched.plan", plan)
	for _, e := range plan.Evict {
		if s.o.Drain != nil {
			if err := s.o.Drain(ctx, e.ID); err != nil {
				return fmt.Errorf("waiting for %s to finish its requests: %w", e.ID, err)
			}
		}
		s.o.Log.Info("evicting", "instance", e.ID, "via", e.Via, "reason", e.Reason, "for", plan.Target.ID)
		// engine.Evict falls back from free to stop when there's no free action.
		if err := s.o.Engine.Evict(ctx, e.ID, e.Via); err != nil && !errors.Is(err, engine.ErrNotFound) {
			if e.Via == ViaFree {
				// A failed free must not leave memory held: stop instead.
				s.o.Log.Warn("free failed, stopping instead", "instance", e.ID, "err", err)
				err = s.o.Engine.Evict(ctx, e.ID, ViaStop)
			}
			if err != nil && !errors.Is(err, engine.ErrNotFound) {
				return fmt.Errorf("unloading %s: %w", e.ID, err)
			}
		}
	}
	// A freed target only needs its memory accounted for again.
	if x, err := s.o.Engine.Get(plan.Target.ID); err == nil && x.Freed &&
		(x.State == engine.StateReady || x.State == engine.StateStarting) {
		return s.o.Engine.Unfree(plan.Target.ID)
	}
	if err := start(ctx); err != nil && !errors.Is(err, engine.ErrRunning) {
		return err
	}
	s.Touch(plan.Target.ID)
	return nil
}

func (s *Scheduler) waitReady(ctx context.Context, id string) error {
	t := time.NewTicker(s.o.Poll)
	defer t.Stop()
	for {
		x, err := s.o.Engine.Get(id)
		if err != nil {
			return err
		}
		switch x.State {
		case engine.StateReady:
			s.Touch(id)
			return nil
		case engine.StateFailed, engine.StateStopped, engine.StateStopping:
			msg := x.Error
			if msg == "" {
				msg = x.State
			}
			return fmt.Errorf("%w: %s", ErrFailed, msg)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

// ReapIdle applies idle rules once.
func (s *Scheduler) ReapIdle(ctx context.Context) {
	if !s.switchMu.TryLock() {
		return // a load is in progress; try again next tick
	}
	defer s.switchMu.Unlock()
	for _, e := range s.Policy().IdleVictims(s.Snapshot(ctx), time.Now()) {
		if s.o.InFlight != nil && s.o.InFlight(e.ID) > 0 {
			s.Touch(e.ID) // still actively serving a request
			continue
		}
		s.o.Log.Info("unloading idle instance", "instance", e.ID, "via", e.Via, "reason", e.Reason)
		err := s.o.Engine.Evict(ctx, e.ID, e.Via)
		if err != nil && !errors.Is(err, engine.ErrNotFound) && e.Via == ViaFree {
			s.o.Log.Warn("idle free failed, stopping instead", "instance", e.ID, "err", err)
			err = s.o.Engine.Evict(ctx, e.ID, ViaStop)
		}
		if err != nil && !errors.Is(err, engine.ErrNotFound) {
			s.o.Log.Warn("idle unload failed", "instance", e.ID, "err", err)
			continue
		}
		s.publish("sched.idle", e)
	}
}

// Run applies idle rules every interval until ctx ends.
func (s *Scheduler) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.ReapIdle(ctx)
		}
	}
}

// Forget drops usage data for instances that no longer exist.
func (s *Scheduler) Forget(id string) {
	s.mu.Lock()
	delete(s.lastUsed, id)
	s.mu.Unlock()
}

func (s *Scheduler) publish(typ string, data any) {
	if s.o.Events != nil {
		s.o.Events.Publish(typ, data)
	}
}
