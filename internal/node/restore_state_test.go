package node

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amenyxia/llbox/internal/api"
	"github.com/amenyxia/llbox/internal/installer"
	"github.com/amenyxia/llbox/internal/mesh"
	"github.com/amenyxia/llbox/internal/tasks"
)

// restoreFixture restores the seeded backup (engines "eng" and "keyed") into a
// fresh node whose installs end as outcome says, per engine.
func restoreFixture(t *testing.T, outcome func(id string, attempt int) error) (*Node, *RestoreReport) {
	t.Helper()
	return restoreInto(t, openOnly(t, "b"), outcome)
}

func restoreInto(t *testing.T, dst *Node, outcome func(id string, attempt int) error) (*Node, *RestoreReport) {
	t.Helper()
	src := openOnly(t, "a")
	seedConfiguration(t, src)
	_, gz, err := src.buildBundle(context.Background(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	attempts := map[string]int{}
	dst.installFn = func(_ context.Context, _ installer.Ref, _ map[string]any, id string) (*tasks.Task, error) {
		mu.Lock()
		attempts[id]++
		n := attempts[id]
		mu.Unlock()
		return dst.tasks.Start("install", id, id, func(r *tasks.Run) error { return outcome(id, n) }), nil
	}
	rep, err := dst.restoreBackup(context.Background(), &mesh.Backup{Data: gz}, &mesh.ReplaceInfo{Node: src.mesh.ID.ID, Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	return dst, rep
}

func noticeFailed(n *Node) map[string]string {
	out := map[string]string{}
	if nt := n.RestoreNotice(context.Background()); nt != nil {
		for _, f := range nt.Failed {
			out[f.ID] = f.Reason
		}
	}
	return out
}

// An engine that fails after the restore returned is kept in the report with
// its reason, can be tried again, and goes away once it works.
func TestRestoreFailureIsKeptAndRetried(t *testing.T) {
	ctx := context.Background()
	dst, _ := restoreFixture(t, func(id string, attempt int) error {
		if id == "keyed" && attempt == 1 {
			return errors.New("the download was refused")
		}
		return nil
	})
	eventually(t, "keyed to be reported failed", func() bool { return noticeFailed(dst)["keyed"] != "" })
	nt := dst.RestoreNotice(ctx)
	if got := noticeFailed(dst); len(got) != 1 || !strings.Contains(got["keyed"], "refused") {
		t.Fatalf("failed: %v", got)
	}
	if !nt.Failed[0].CanRetry || nt.Failed[0].NotReinstalled || nt.Pending != 0 || len(nt.Attention) == 0 {
		t.Fatalf("notice: %+v", nt)
	}
	if err := dst.RestoreRetry(ctx, "keyed"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the retry to work", func() bool { return len(noticeFailed(dst)) == 0 && dst.restoreBusy.Load() == 0 })
	// Nothing to retry now.
	if err := dst.RestoreRetry(ctx, "keyed"); !errors.Is(err, api.ErrRestoreBusy) {
		t.Fatalf("retrying a finished one: %v", err)
	}
	if err := dst.RestoreRetry(ctx, "nope"); err == nil {
		t.Fatal("an engine not in the report was retried")
	}
	// The to-do list stays until dismissed.
	if nt := dst.RestoreNotice(ctx); nt == nil || len(nt.Attention) == 0 {
		t.Fatalf("attention gone: %+v", nt)
	}
	if err := dst.RestoreDismiss(ctx); err != nil {
		t.Fatal(err)
	}
	if dst.RestoreNotice(ctx) != nil {
		t.Fatal("still shown after dismissing")
	}
}

// A failed retry reports the reason at once and stays listed.
func TestRestoreRetryThatFailsToStart(t *testing.T) {
	ctx := context.Background()
	dst, _ := restoreFixture(t, func(id string, _ int) error {
		if id == "keyed" {
			return errors.New("no space left")
		}
		return nil
	})
	eventually(t, "keyed failed", func() bool { return noticeFailed(dst)["keyed"] != "" })
	dst.installFn = func(context.Context, installer.Ref, map[string]any, string) (*tasks.Task, error) {
		return nil, errors.New("this computer doesn't have enough memory")
	}
	err := dst.RestoreRetry(ctx, "keyed")
	if err == nil || !strings.Contains(err.Error(), "enough memory") {
		t.Fatalf("retry: %v", err)
	}
	if got := noticeFailed(dst)["keyed"]; !strings.Contains(got, "enough memory") {
		t.Fatalf("reason now: %q", got)
	}
}

// After a restart, trying one engine again leaves the other listed, and it can
// be tried while the first is still going.
func TestRestoreRetryKeepsOtherLeftovers(t *testing.T) {
	ctx := context.Background()
	dst, rep := restoreFixture(t, func(string, int) error { return nil })
	eventually(t, "restore to end", func() bool { return dst.restoreBusy.Load() == 0 })
	st := dst.loadRestoreState(ctx)
	st.Specs = map[string]retrySpec{}
	for i := range st.Report.Installs {
		st.Report.Installs[i].State = "queued"
		st.Specs[st.Report.Installs[i].ID] = retrySpec{RecipeID: "x"}
	}
	if err := dst.storeRestoreState(ctx, st); err != nil {
		t.Fatal(err)
	}
	a, b := rep.Installs[0].ID, rep.Installs[1].ID
	inner := dst.installFn
	dst.installFn = func(c context.Context, r installer.Ref, in map[string]any, id string) (*tasks.Task, error) {
		if id == a {
			nt := dst.RestoreNotice(ctx)
			if nt.Pending != 1 || len(nt.Failed) != 1 || nt.Failed[0].ID != b || !nt.Failed[0].NotReinstalled {
				t.Errorf("while retrying %s: %+v", a, nt)
			}
			if err := dst.RestoreRetry(ctx, b); err != nil {
				t.Errorf("retrying %s meanwhile: %v", b, err)
			}
		}
		return inner(c, r, in, id)
	}
	if err := dst.RestoreRetry(ctx, a); err != nil {
		t.Fatal(err)
	}
	eventually(t, "both to finish", func() bool { return len(noticeFailed(dst)) == 0 && dst.restoreBusy.Load() == 0 })
}

// What was still waiting when llbox stopped is shown as not reinstalled.
func TestRestoreQueuedAtRestartIsNotReinstalled(t *testing.T) {
	ctx := context.Background()
	release := make(chan struct{})
	dst, rep := restoreFixture(t, func(string, int) error { <-release; return nil })
	if len(rep.Installs) != 2 {
		t.Fatalf("report: %+v", rep.Installs)
	}
	// While it runs, the engines are pending, not failed.
	nt := dst.RestoreNotice(ctx)
	if nt == nil || nt.Pending != 2 || len(nt.Failed) != 0 {
		t.Fatalf("while running: %+v", nt)
	}
	// "Restart": the stored report stays, nothing is running any more.
	dst.restoreBusy.Store(0)
	nt = dst.RestoreNotice(ctx)
	if len(nt.Failed) != 2 || !nt.Failed[0].NotReinstalled || !nt.Failed[0].CanRetry || nt.Pending != 0 {
		t.Fatalf("after restart: %+v", nt)
	}
	close(release)
}

// A worker's own recipe is refused without a way to try again.
func TestRestoreWorkerRefusalHasNoRetry(t *testing.T) {
	ctx := context.Background()
	dst := openOnly(t, "b")
	rep := &RestoreReport{From: "a", Installs: []RestoredInstall{{ID: "x", State: "failed", Message: "install it again by hand"}}}
	if err := dst.saveRestoreState(ctx, rep, nil); err != nil {
		t.Fatal(err)
	}
	nt := dst.RestoreNotice(ctx)
	if nt == nil || len(nt.Failed) != 1 || nt.Failed[0].CanRetry {
		t.Fatalf("notice: %+v", nt)
	}
	if err := dst.RestoreRetry(ctx, "x"); err == nil {
		t.Fatal("retry of an engine with nothing to retry")
	}
}

// The notice is served at /api/v2/restore, and Try again and dismissing work through it.
func TestRestoreNoticeRoutes(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a node")
	}
	dst, _ := restoreInto(t, startMeshNode(t, "alpha", "alice").n, func(id string, attempt int) error {
		if id == "eng" && attempt == 1 {
			return errors.New("broke")
		}
		return nil
	})
	eventually(t, "eng failed", func() bool { return noticeFailed(dst)["eng"] != "" })
	st, out := console(dst, "GET", "/api/v2/restore", "")
	var got struct {
		Notice struct {
			Failed []struct {
				ID       string `json:"id"`
				CanRetry bool   `json:"can_retry"`
			}
		}
	}
	if err := json.Unmarshal([]byte(out), &got); st != 200 || err != nil || len(got.Notice.Failed) != 1 || got.Notice.Failed[0].ID != "eng" || !got.Notice.Failed[0].CanRetry {
		t.Fatalf("get: %d %s", st, out)
	}
	if st, out := console(dst, "POST", "/api/v2/restore/retry", `{"id":"eng"}`); st != 200 {
		t.Fatalf("retry: %d %s", st, out)
	}
	eventually(t, "retry to end", func() bool { return len(noticeFailed(dst)) == 0 && dst.restoreBusy.Load() == 0 })
	if st, _ := console(dst, "POST", "/api/v2/restore/retry", `{"id":"nope"}`); st != 404 {
		t.Fatalf("unknown: %d", st)
	}
	if st, _ := console(dst, "DELETE", "/api/v2/restore", ""); st != 204 {
		t.Fatalf("dismiss: %d", st)
	}
	if _, out := console(dst, "GET", "/api/v2/restore", ""); !strings.Contains(out, `"notice":null`) {
		t.Fatalf("after dismiss: %s", out)
	}
}
