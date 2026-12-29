package engine

import (
	"bytes"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jyniki/swarm-runtime/internal/plan"
)

func (r *Run) archivePlan(cause string) {
	g := r.Goal
	hash := g.DeliveryHash
	if a := r.latest("@integration"); hash == "" && a != nil {
		hash = a.Result.Hash
	}
	g.History = append(g.History, GoalRevision{Run: r.ID, GoalRevision: g.Revision, Revision: r.Revision, Epoch: r.Epoch, Cause: cause, Time: now(), PlanHash: digest(jsonBytes(r.Tasks)), DeliveryHash: hash, Verified: g.Verified, Accepted: g.Accepted, Evidence: slices.Clone(g.Evidence)})
}

func (r *Run) faultClass(a *Attempt) string {
	switch {
	case a.Status == "unknown":
		return "unknown_outcome"
	case a.Kind == "review" && one(a.FailureClass, "review_timeout", "run_deadline"):
		return a.FailureClass
	case a.Kind == "review" && a.Error == "review rejected":
		return "review_rejected"
	case r.goalRetryable(a):
		if a.Kind == "integration" {
			return "check_failed"
		}
		return "worker_failed"
	case strings.Contains(a.Error, "budget") || strings.Contains(a.Error, "deadline"):
		return "limit"
	case strings.Contains(a.Error, "scope") || strings.Contains(a.Error, "grant") || strings.Contains(a.Error, "unauthorized"):
		return "authority"
	default:
		return "execution_failed"
	}
}

func (r *Run) gapKey(a *Attempt) string {
	// Rephrasing the same review or assigning a fresh task ID is not progress.
	// The signature survives restart and detects A → B → A cycles.
	content := a.Result.Hash
	task := r.task(a.Task)
	detail := ""
	switch a.Kind {
	case "review":
		if integrated := r.latest("@integration"); integrated != nil {
			content = integrated.Result.Hash
		}
	case "integration":
		detail, _, _ = strings.Cut(a.Error, " failed:")
	case "worker":
		detail = digest(jsonBytes([]any{task.Action, task.Write, task.Depends, task.Goal}))
	}
	return digest(jsonBytes([]string{r.faultClass(a), detail, content}))
}

func (r *Run) planContext() string {
	return digest(jsonBytes([]any{
		r.ID, r.Goal.ID, r.Goal.Revision, r.Epoch, r.Revision, r.Request, r.Origin,
		r.ModelPolicy, r.WorkerModel, r.WorkerProtocol, r.Goal.CheckManifest,
		append([]string(nil), r.Instructions...),
	}))
}

func (r *Run) previousVerifiedPlan() *Run {
	g := r.Goal
	if g == nil || !one(g.Autonomy, "L3", "L4") || g.Endpoint != "worktree" || r.Request.Commander != "codex" || r.Request.Policy == nil || len(g.History) == 0 || len(r.Instructions) == 0 {
		return nil
	}
	h := g.History[len(g.History)-1]
	if h.Cause != "user_revision" || h.Run != r.ID || !h.Verified || h.Accepted || h.GoalRevision+1 != g.Revision || h.Revision+1 != r.Revision || h.Epoch+1 != r.Epoch {
		return nil
	}
	old := r.archivedPlan(h)
	if old == nil || old.latest("@plan").ContextHash != old.planContext() {
		return nil
	}
	integration := old.latest("@integration")
	if integration == nil {
		return nil
	}
	old.Delivery = integration.Result.Path
	if old.validateAcceptance() != nil {
		return nil
	}
	return old
}

// Reuse only a plan's independent verified writers after a rejected review.
// A changed goal or an unchanged plan must not silently reuse the failed work.
func (r *Run) rejectedPlan(h GoalRevision) *Run {
	g := r.Goal
	if h.Run != r.ID || h.Revision+1 != r.Revision || h.GoalRevision != g.Revision || h.Cause != "review_rejected" {
		return nil
	}
	old := r.archivedPlan(h)
	if old == nil {
		return nil
	}
	integration := old.latest("@integration")
	if integration == nil || integration.Result.Hash != h.DeliveryHash || old.checkIntegration(integration) != nil {
		return nil
	}
	return old
}

func (r *Run) reusableSources(checkPatch bool) map[string]*Attempt {
	g := r.Goal
	if g == nil || len(g.History) == 0 || g.Autonomy == "L1" || g.Autonomy == "L2" {
		return nil
	}
	h := g.History[len(g.History)-1]
	var old *Run
	var preserve []string
	if h.Cause == "user_revision" {
		current := r.latest("@plan")
		if current == nil || current.Kind != "plan" || current.Status != "done" || !current.Result.Passed || current.Epoch != r.Epoch ||
			len(current.Result.Preserve) == 0 || current.ContextHash != r.planContext() || !bytes.Equal(jsonBytes(r.Tasks), jsonBytes(current.Result.Plan)) {
			return nil
		}
		preserve = current.Result.Preserve
		old = r.previousVerifiedPlan()
	} else {
		old = r.rejectedPlan(h)
	}
	if old == nil {
		return nil
	}
	writers := reusableWriters(old.Tasks, r.Tasks, func(t Task) bool {
		if preserve != nil && !slices.Contains(preserve, t.ID) {
			return false
		}
		a := old.latest(t.ID)
		if a == nil || !one(a.Kind, "worker", "reuse") || a.Node != "local" && preserve == nil || a.Epoch != old.Epoch || a.Status != "done" || !a.Result.Passed ||
			len(a.ContextHash) != 64 || !hashRE.MatchString(a.ContextHash) || len(a.Result.Hash) != 64 || len(a.Result.Files) == 0 || a.Result.Patch == "" {
			return false
		}
		if checkPatch {
			_, err := loadPatch(a.Result.Patch, a.Result.Hash)
			return err == nil
		}
		return true
	})
	sources := make(map[string]*Attempt, len(writers))
	for _, t := range writers {
		sources[t.ID] = old.latest(t.ID)
	}
	return sources
}

func (a *Attempt) replays(source *Attempt) bool {
	return a.Kind == "reuse" && source != nil && a.ReusedFrom == source.ID && a.Revision == source.Revision+1 && a.Epoch == source.Epoch+1 &&
		a.Node == source.Node && a.Task == source.Task && a.ContextHash == source.ContextHash &&
		a.Result.GitRef == "" && a.Result.Commit == "" && a.Result.JcodeWriteCalls == 0 && len(a.Result.Routes) == 0 &&
		a.Result.Hash == source.Result.Hash && a.Result.Text == source.Result.Text && a.Result.Patch == source.Result.Patch && slices.Equal(a.Result.Files, source.Result.Files)
}

func (r *Run) verifyReusedInputs(inputs []*Attempt) error {
	var sources map[string]*Attempt
	for _, a := range inputs {
		if a.Kind != "reuse" {
			continue
		}
		if sources == nil {
			sources = r.reusableSources(false)
		}
		if !a.replays(sources[a.Task]) || a.Epoch != r.Epoch || a.Status != "done" || !a.Result.Passed {
			return errors.New("reused worker context changed")
		}
		for _, id := range r.task(a.Task).Depends {
			if dep := r.latest(id); dep == nil || !dep.replays(sources[id]) {
				return errors.New("reused worker dependency changed")
			}
		}
	}
	return nil
}

func (r *Run) reuseIndependent() {
	sources := r.reusableSources(true)
	for _, t := range r.Tasks {
		a := sources[t.ID]
		if a == nil {
			continue
		}
		// A reuse record references the immutable candidate, not its model calls.
		// applyInputs verifies the original hash before every replay. All checks
		// and controller review run again on the new combined tree.
		res := Result{Passed: true, Text: a.Result.Text, Hash: a.Result.Hash, Patch: a.Result.Patch, Files: slices.Clone(a.Result.Files)}
		stamp := now()
		r.Attempts = append(r.Attempts, &Attempt{ID: uid(), Kind: "reuse", ReusedFrom: a.ID, ContextHash: a.ContextHash, Node: a.Node, Task: t.ID, Epoch: r.Epoch, Revision: r.Revision, Status: "done", Started: stamp, Ended: stamp, Result: res})
	}
}

func (r *Run) checkIntegration(a *Attempt) error {
	if a.Status != "done" || !a.Result.Passed || len(a.Result.Hash) != 64 || len(a.Result.Files) == 0 || a.Result.Path == "" || len(r.Request.Checks) == 0 || a.Epoch != r.Epoch || a.Revision != r.Revision {
		return errors.New("missing verified worktree evidence")
	}
	if passed := r.passedChecks(a); passed < len(r.Request.Checks) {
		return errors.New("missing check evidence: " + r.Request.Checks[passed])
	}
	return nil
}

func reusableWriters(previous, next []Task, eligible func(Task) bool) []Task {
	prior := make(map[string]Task, len(previous))
	for _, t := range previous {
		prior[t.ID] = t
	}
	var scopes []string
	changed := false
	keep := map[string]bool{}
	for _, t := range next {
		old, exists := prior[t.ID]
		delete(prior, t.ID)
		if !exists || !bytes.Equal(jsonBytes(old), jsonBytes(t)) {
			changed = true
			scopes = append(scopes, old.Write...)
		} else if t.Candidate == "" && len(t.Write) > 0 && eligible(t) {
			keep[t.ID] = true
			continue
		}
		scopes = append(scopes, t.Write...)
	}
	if !changed && len(prior) == 0 {
		return nil
	}
	for _, removed := range prior {
		scopes = append(scopes, removed.Write...)
	}
	for {
		count := len(keep)
		for _, t := range next {
			if keep[t.ID] && (plan.Overlap(t.Write, scopes) || slices.ContainsFunc(t.Depends, func(id string) bool { return !keep[id] })) {
				delete(keep, t.ID)
				scopes = append(scopes, t.Write...)
			}
		}
		if len(keep) == count {
			break
		}
	}
	var writers []Task
	for _, t := range next {
		if keep[t.ID] {
			writers = append(writers, t)
		}
	}
	return writers
}

func (r *Run) archivedPlan(h GoalRevision) *Run {
	old, state := *r, *r.Goal
	old.Goal, old.Revision, old.Epoch = &state, h.Revision, h.Epoch
	state.Revision, state.DeliveryHash, state.Evidence = h.GoalRevision, h.DeliveryHash, h.Evidence
	if r.Request.Commander == "manual" {
		old.Tasks = r.Request.Tasks
	} else {
		planAttempt := old.latest("@plan")
		if planAttempt == nil || planAttempt.Kind != "plan" || planAttempt.Epoch != h.Epoch || planAttempt.Status != "done" || !planAttempt.Result.Passed {
			return nil
		}
		old.Tasks = planAttempt.Result.Plan
		added := r.Goal.Revision - h.GoalRevision
		if added < 0 || added > len(r.Instructions) {
			return nil
		}
		old.Instructions = r.Instructions[:len(r.Instructions)-added]
		old.Selections = map[string]string{}
		if selection := old.latest("@selection"); selection != nil {
			if selection.Kind != "selection" || selection.Status != "done" || selection.Epoch != h.Epoch || !selection.Result.Passed || decode([]byte(selection.Result.Text), &old.Selections) != nil {
				return nil
			}
		}
	}
	if digest(jsonBytes(old.Tasks)) != h.PlanHash || plan.ValidateSelection(old.Tasks, old.Selections, true) != nil {
		return nil
	}
	return &old
}

func (r *Run) receivedCandidate(t Task, a *Attempt) bool {
	v := a.Result
	if !one(r.Request.Mode, "auto", "hybrid", "remote") || r.Origin == "" || !safeID.MatchString(a.Node) || !one(t.Node, "", "auto", a.Node) ||
		!safeID.MatchString(a.ID) || v.GitRef != candidateRef(r, a) || !hashRE.MatchString(v.Commit) || len(v.Commit) != len(r.Request.Base) ||
		v.Patch != filepath.Join(attemptDir(r, a), "candidate.patch") || len(v.Hash) != 64 || !hashRE.MatchString(v.Hash) || len(v.Files) == 0 {
		return false
	}
	for _, file := range v.Files {
		if !plan.ValidPath(file) || !plan.Within(file, t.Write) {
			return false
		}
	}
	return true
}

func (r *Run) artifactDigest() string {
	if len(r.Tasks) == 0 {
		return ""
	}
	type version struct {
		ID, Source, Node, Task, Kind, Hash, Report, Context string
		Epoch, Revision, Writes                             int
		Files                                               []string
		GitRef, Commit                                      string `json:",omitempty"`
	}
	var inputs []version
	byID := make(map[string]*Attempt, len(r.Attempts))
	for _, a := range r.Attempts {
		if _, exists := byID[a.ID]; exists {
			byID[a.ID] = nil
		} else {
			byID[a.ID] = a
		}
	}
	for _, t := range r.Tasks {
		a := r.latest(t.ID)
		if a == nil || a.Epoch != r.Epoch {
			return ""
		}
		for {
			if byID[a.ID] != a || a.Status != "done" || !a.Result.Passed || a.Task != t.ID {
				return ""
			}
			v := a.Result
			inputs = append(inputs, version{a.ID, a.ReusedFrom, a.Node, a.Task, a.Kind, v.Hash, digest([]byte(v.Text)), a.ContextHash, a.Epoch, a.Revision, v.JcodeWriteCalls, v.Files, v.GitRef, v.Commit})
			if a.Kind == "worker" && a.ReusedFrom == "" {
				if a.Node != "local" && len(t.Write) > 0 && !r.receivedCandidate(t, a) {
					return ""
				}
				break
			}
			source := byID[a.ReusedFrom]
			if !a.replays(source) {
				return ""
			}
			a = source
		}
	}
	binding := []any{r.Origin, r.Request.Project, r.ModelPolicy, r.WorkerModel, r.WorkerProtocol, append([]string(nil), r.Instructions...), r.Tasks, r.Selections, inputs}
	if planner := r.latest("@plan"); planner != nil && planner.ContextHash != "" {
		binding = append(binding, planner.ID, planner.ContextHash, planner.Result.Preserve)
	}
	return digest(jsonBytes(binding))
}
