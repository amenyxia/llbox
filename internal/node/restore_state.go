package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/amenyxia/llbox/internal/api"
	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/store"
)

// After a computer is replaced, its engines are reinstalled one by one in the
// background. What became of each is kept here (one local setting, never
// replicated) so a failure hours later is shown on the computer's page, can be
// retried, and survives a restart.

const restoreKey = "restore.report"

const missedTurn = "it wasn't reinstalled (llbox was restarted before its turn)"

// restoreState is the stored form of the last restore.
type restoreState struct {
	At     int64                `json:"at"`
	Report RestoreReport        `json:"report"`
	Specs  map[string]retrySpec `json:"specs,omitempty"`
}

// retrySpec is what it takes to start one engine's install again: its recipe
// and the (non-secret) choices from the backup.
type retrySpec struct {
	RecipeID      string         `json:"recipe_id,omitempty"`
	Source        string         `json:"source,omitempty"`
	Catalog       string         `json:"catalog,omitempty"`
	CatalogSHA256 string         `json:"catalog_sha256,omitempty"`
	Library       string         `json:"library,omitempty"`
	Inputs        map[string]any `json:"inputs,omitempty"`
}

func retrySpecOf(ref installer.Ref, inputs map[string]any) retrySpec {
	return retrySpec{RecipeID: ref.RecipeID, Source: string(ref.Source), Catalog: ref.Catalog, CatalogSHA256: ref.CatalogSHA256, Library: ref.Library, Inputs: inputs}
}

func (s retrySpec) ref() installer.Ref {
	r := installer.Ref{RecipeID: s.RecipeID, Catalog: s.Catalog, CatalogSHA256: s.CatalogSHA256, Library: s.Library}
	if s.Source != "" {
		r.Source = []byte(s.Source)
	}
	return r
}

// queuedInstall is one engine waiting for, or in, its reinstall.
type queuedInstall struct {
	id   string
	task string
	spec retrySpec
}

var restoreMu sync.Mutex // guards read-modify-write of the stored state

func (n *Node) loadRestoreState(ctx context.Context) *restoreState {
	v, _ := n.db.Setting(ctx, restoreKey)
	if v == "" {
		return nil
	}
	var st restoreState
	if json.Unmarshal([]byte(v), &st) != nil {
		return nil
	}
	return &st
}

func (n *Node) storeRestoreState(ctx context.Context, st *restoreState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return n.db.SetSetting(ctx, restoreKey, string(b))
}

// saveRestoreState keeps a fresh restore's report (a copy: the caller goes on
// to hand rep to the person).
func (n *Node) saveRestoreState(ctx context.Context, rep *RestoreReport, specs map[string]retrySpec) error {
	restoreMu.Lock()
	defer restoreMu.Unlock()
	cp := *rep
	cp.Installs = append([]RestoredInstall(nil), rep.Installs...)
	st := &restoreState{At: store.Now(), Report: cp, Specs: specs}
	err := n.storeRestoreState(ctx, st)
	n.events.Publish("restore.changed", nil)
	return err
}

// setRestoreInstall records what happened to one engine.
func (n *Node) setRestoreInstall(ctx context.Context, id, state, msg string) {
	restoreMu.Lock()
	defer restoreMu.Unlock()
	st := n.loadRestoreState(ctx)
	if st == nil {
		return // dismissed
	}
	for i := range st.Report.Installs {
		if st.Report.Installs[i].ID == id {
			st.Report.Installs[i].State, st.Report.Installs[i].Message = state, msg
		}
	}
	if state == "done" {
		delete(st.Specs, id)
	}
	if err := n.storeRestoreState(ctx, st); err != nil {
		n.Log.Warn("restore: couldn't keep the report", "err", err)
	}
	n.events.Publish("restore.changed", nil)
}

// runRestoreInstalls waits for the engine already started, then starts and
// waits for each of the others in turn.
func (n *Node) runRestoreInstalls(first *queuedInstall, rest []*queuedInstall) {
	defer n.restoreBusy.Add(-1)
	ctx := n.bgContext()
	n.setRestoreInstall(ctx, first.id, "installing", "reinstalling; watch it in Activity")
	n.finishRestoreInstall(ctx, first)
	for _, q := range rest {
		if ctx.Err() != nil {
			return
		}
		n.setRestoreInstall(ctx, q.id, "installing", "reinstalling; watch it in Activity")
		t, err := n.startInstall(ctx, q.spec.ref(), q.spec.Inputs, q.id)
		if err != nil {
			n.Log.Warn("restore: couldn't reinstall an engine", "engine", q.id, "err", plainInstallError(err))
			n.setRestoreInstall(ctx, q.id, "failed", plainInstallError(err))
			continue
		}
		if t != nil {
			q.task = t.ID
		}
		n.finishRestoreInstall(ctx, q)
	}
}

// finishRestoreInstall waits for q's install task and records how it ended.
func (n *Node) finishRestoreInstall(ctx context.Context, q *queuedInstall) {
	if q.task == "" {
		n.setRestoreInstall(ctx, q.id, "done", "reinstalled")
		return
	}
	n.tasks.Wait(q.task)
	if ctx.Err() != nil {
		return // llbox is shutting down; it stays "not reinstalled" for next time
	}
	t, err := n.tasks.Get(ctx, q.task)
	switch {
	case err != nil:
		n.setRestoreInstall(ctx, q.id, "failed", "couldn't tell how it ended: "+err.Error())
	case t.Status == "done":
		n.setRestoreInstall(ctx, q.id, "done", "reinstalled")
	case t.Error != "":
		n.Log.Warn("restore: an engine didn't reinstall", "engine", q.id, "err", t.Error)
		n.setRestoreInstall(ctx, q.id, "failed", t.Error)
	default:
		n.setRestoreInstall(ctx, q.id, "failed", "the install was stopped before it finished")
	}
}

// RestoreNotice is what the last restore still needs from the person: the
// engines that didn't come back (with a plain reason) and the to-do list. Nil
// when there is nothing to show.
func (n *Node) RestoreNotice(ctx context.Context) *api.RestoreNotice {
	st := n.loadRestoreState(ctx)
	if st == nil {
		return nil
	}
	busy := n.restoreBusy.Load() > 0
	out := &api.RestoreNotice{From: st.Report.From, At: st.At, Failed: []api.RestoreProblem{}, Attention: append([]string{}, st.Report.Attention...)}
	for _, in := range st.Report.Installs {
		_, canRetry := st.Specs[in.ID]
		switch in.State {
		case "failed":
			out.Failed = append(out.Failed, api.RestoreProblem{ID: in.ID, Reason: in.Message, CanRetry: canRetry})
		case "queued", "installing":
			if busy {
				out.Pending++
			} else {
				// Still queued when llbox last stopped: it never ran.
				out.Failed = append(out.Failed, api.RestoreProblem{ID: in.ID, Reason: missedTurn, CanRetry: canRetry, NotReinstalled: true})
			}
		case "missed":
			out.Failed = append(out.Failed, api.RestoreProblem{ID: in.ID, Reason: in.Message, CanRetry: canRetry, NotReinstalled: true})
		}
	}
	if len(out.Failed) == 0 && len(out.Attention) == 0 && out.Pending == 0 {
		return nil
	}
	return out
}

// RestoreRetry starts the reinstall of one engine that failed or never ran.
func (n *Node) RestoreRetry(ctx context.Context, id string) error {
	restoreMu.Lock()
	st := n.loadRestoreState(ctx)
	if st == nil {
		restoreMu.Unlock()
		return api.ErrRestoreUnknown
	}
	var cur *RestoredInstall
	for i := range st.Report.Installs {
		if st.Report.Installs[i].ID == id {
			cur = &st.Report.Installs[i]
		}
	}
	busy := n.restoreBusy.Load() > 0
	spec, ok := st.Specs[id]
	switch {
	case cur == nil:
		restoreMu.Unlock()
		return api.ErrRestoreUnknown
	case cur.State == "done" || cur.State == "kept":
		restoreMu.Unlock()
		return fmt.Errorf("%w: it is already installed", api.ErrRestoreBusy)
	case (cur.State == "queued" || cur.State == "installing") && busy:
		restoreMu.Unlock()
		return fmt.Errorf("%w: it is still being reinstalled", api.ErrRestoreBusy)
	case !ok:
		restoreMu.Unlock()
		return api.ErrRestoreNoRetry
	}
	if !busy {
		// Anything still "queued" is left over from before a restart. Say so
		// now: once this retry runs, it would look like it was on its way.
		for i := range st.Report.Installs {
			if in := &st.Report.Installs[i]; in.State == "queued" || in.State == "installing" {
				in.State, in.Message = "missed", missedTurn
			}
		}
	}
	cur.State, cur.Message = "installing", "reinstalling; watch it in Activity"
	err := n.storeRestoreState(ctx, st)
	if err != nil {
		restoreMu.Unlock()
		return err
	}
	n.restoreBusy.Add(1) // under the lock, so another retry sees this one
	restoreMu.Unlock()
	n.events.Publish("restore.changed", nil)

	bg := n.bgContext()
	t, err := n.startInstall(bg, spec.ref(), spec.Inputs, id)
	if err != nil {
		defer n.restoreBusy.Add(-1)
		msg := plainInstallError(err)
		if errors.Is(err, installer.ErrExists) {
			n.setRestoreInstall(bg, id, "done", "already installed")
			return nil
		}
		n.setRestoreInstall(bg, id, "failed", msg)
		return errors.New(msg)
	}
	q := &queuedInstall{id: id, spec: spec}
	if t != nil {
		q.task = t.ID
	}
	go func() {
		defer n.restoreBusy.Add(-1)
		n.finishRestoreInstall(bg, q)
	}()
	return nil
}

// RestoreDismiss forgets the last restore's report.
func (n *Node) RestoreDismiss(ctx context.Context) error {
	restoreMu.Lock()
	defer restoreMu.Unlock()
	err := n.db.SetSetting(ctx, restoreKey, "")
	n.events.Publish("restore.changed", nil)
	return err
}
