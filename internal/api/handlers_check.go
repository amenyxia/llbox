package api

import (
	"net/http"
	"strings"

	yaml "gopkg.in/yaml.v3"

	"github.com/amenyxia/llbox/internal/auth"
	"github.com/amenyxia/llbox/internal/httpx"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/problem"
	"github.com/amenyxia/llbox/internal/recipe"
	"github.com/amenyxia/llbox/internal/sched"
)

// checkRoutes registers the editors' as-you-type checks. They only read what
// they're given: nothing is saved, started or imported.
func (a *API) checkRoutes() {
	a.handle("POST /api/v2/check/recipe", "check.recipe", auth.InstallsRead, a.checkRecipeText)
	a.handle("POST /api/v2/check/ini", "check.ini", auth.ModelsRead, a.checkINIText)
	a.handle("POST /api/v2/check/policy", "check.policy", auth.ModelsRead, a.checkPolicyText)
}

type checkInput struct {
	Text string `json:"text"`
	// ID is the id the recipe must keep (editing one in the shared library);
	// New says it is a new recipe, whose id must be free.
	ID  string `json:"id"`
	New bool   `json:"new"`
}

type checkResult struct {
	OK       bool              `json:"ok"` // no errors (warnings don't count)
	Problems []problem.Problem `json:"problems"`
	Models   []string          `json:"models,omitempty"` // ini: the models the file describes
}

func hasError(probs []problem.Problem) bool {
	for _, p := range probs {
		if p.Severity == problem.Error {
			return true
		}
	}
	return false
}

func writeCheck(w http.ResponseWriter, probs []problem.Problem, ids []string) {
	if probs == nil {
		probs = []problem.Problem{}
	}
	ok := true
	for _, p := range probs {
		if p.Severity == problem.Error {
			ok = false
		}
	}
	httpx.WriteJSON(w, http.StatusOK, checkResult{OK: ok, Problems: probs, Models: ids})
}

func (a *API) readCheck(w http.ResponseWriter, r *http.Request) (checkInput, bool) {
	var in checkInput
	if httpx.DecodeJSON(w, r, &in, maxLibBody) != nil {
		return in, false
	}
	return in, true
}

func (a *API) checkRecipeText(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	in, ok := a.readCheck(w, r)
	if !ok {
		return
	}
	probs := recipe.Check([]byte(in.Text))
	if len(probs) == 0 && strings.TrimSpace(in.Text) != "" {
		var doc yaml.Node
		_ = yaml.Unmarshal([]byte(in.Text), &doc)
		line, col := problem.At(&doc, "id")
		rec, _ := recipe.Parse([]byte(in.Text))
		switch {
		case rec == nil:
		case !in.New && in.ID != "" && rec.ID != in.ID:
			probs = append(probs, problem.Err(line, col, "A recipe keeps its id ("+in.ID+"). Save it as a new recipe to use another."))
		case in.New && a.libraryOn() && a.d.Library.Reserved != nil && a.d.Library.Reserved(rec.ID):
			probs = append(probs, problem.Err(line, col, "\""+rec.ID+"\" is the id of a built-in recipe. Give your copy its own id."))
		}
	}
	// A recipe that is written correctly may still not work here. These are
	// warnings (they never block saving) found by planning it on this
	// computer: pure evaluation, nothing is fetched, written or run. Only done
	// with what has already been detected, so checking never probes hardware.
	if !hasError(probs) && strings.TrimSpace(in.Text) != "" && a.d.Facts != nil {
		if f := a.d.Facts.Cached(); f != nil {
			probs = append(probs, recipe.CheckPlan([]byte(in.Text), f.Env())...)
		}
	}
	writeCheck(w, probs, nil)
}

func (a *API) checkINIText(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	in, ok := a.readCheck(w, r)
	if !ok {
		return
	}
	ids, probs := models.CheckINIProblems([]byte(in.Text))
	if strings.TrimSpace(in.Text) != "" && len(ids) == 0 {
		probs = append(probs, problem.Err(0, 0, "No [model name] sections: this doesn't look like a models.ini."))
	}
	writeCheck(w, probs, ids)
}

func (a *API) checkPolicyText(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	in, ok := a.readCheck(w, r)
	if !ok {
		return
	}
	writeCheck(w, sched.CheckPolicy([]byte(in.Text)), nil)
}
