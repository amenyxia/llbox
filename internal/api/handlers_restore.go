package api

import (
	"errors"
	"net/http"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/httpx"
)

// What is left to do after this computer took over from another (see the
// replace flow): shown on its Home page, so it also reaches a worker, which has
// no page of its own, through the computer switcher.

var (
	ErrRestoreUnknown = errors.New("there is nothing like that to try again")
	ErrRestoreBusy    = errors.New("it is already being done")
	ErrRestoreNoRetry = errors.New("llbox doesn't have what it needs to try this one again; install it again by hand")
)

// RestoreNotice is the answer of GET /api/v2/restore.
type RestoreNotice struct {
	// From is the computer this one replaced; At when its settings were put back (ms).
	From string `json:"from"`
	At   int64  `json:"at"`
	// Failed lists the engines that didn't come back.
	Failed []RestoreProblem `json:"failed"`
	// Pending counts engines still waiting or being reinstalled.
	Pending int `json:"pending"`
	// Attention is what the person still has to do.
	Attention []string `json:"attention"`
}

// RestoreProblem is one engine that didn't come back.
type RestoreProblem struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
	// CanRetry says whether "Try again" can work for it.
	CanRetry bool `json:"can_retry"`
	// NotReinstalled marks one that never got its turn (llbox restarted).
	NotReinstalled bool `json:"not_reinstalled,omitempty"`
}

func (a *API) restoreRoutes() {
	if a.d.RestoreNotice == nil {
		return
	}
	a.handle("GET /api/v2/restore", "restore.get", auth.InstallsRead, a.getRestore)
	a.handle("POST /api/v2/restore/retry", "restore.retry", auth.InstallsManage, a.retryRestore)
	a.handle("DELETE /api/v2/restore", "restore.dismiss", auth.InstallsManage, a.dismissRestore)
}

func (a *API) getRestore(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"notice": a.d.RestoreNotice(r.Context())})
}

func (a *API) retryRestore(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var in struct {
		ID string `json:"id"`
	}
	if httpx.DecodeJSON(w, r, &in, 4<<10) != nil {
		return
	}
	err := a.d.RestoreRetry(r.Context(), in.ID)
	switch {
	case err == nil:
		httpx.SetSummary(r, "tried reinstalling "+in.ID+" again")
		a.getRestore(w, r, nil)
	case errors.Is(err, ErrRestoreUnknown):
		httpx.WriteError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, ErrRestoreBusy), errors.Is(err, ErrRestoreNoRetry):
		httpx.WriteError(w, http.StatusConflict, "conflict", err.Error())
	default:
		httpx.WriteError(w, http.StatusBadRequest, "install_failed", err.Error())
	}
}

func (a *API) dismissRestore(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	if err := a.d.RestoreDismiss(r.Context()); err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	httpx.SetSummary(r, "dismissed the notice about the restore")
	w.WriteHeader(http.StatusNoContent)
}
