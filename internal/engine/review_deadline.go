package engine

import (
	"context"
	"errors"
	"net/http"

	"github.com/jyniki/swarm-runtime/internal/lifecycle"
)

func (a *Attempt) reviewTimedOut() bool {
	if len(a.Result.Routes) == 0 {
		return false
	}
	route := a.Result.Routes[len(a.Result.Routes)-1]
	switch route.Status {
	case http.StatusOK:
		return a.FailureClass == "review_timeout" && a.modelFailure() == "response_truncated"
	case http.StatusRequestTimeout:
		return a.FailureClass == "execution_failed" && a.modelFailure() == "gateway_rejected"
	}
	return false
}

func (en *Engine) retryReview(ctx context.Context, r *Run, cmd Command) error {
	a := r.blockingAttempt()
	g := r.Goal
	if g == nil || g.Verified || g.Accepted || g.Endpoint != "worktree" || r.Request.Commander != "codex" || r.Phase != "review" || r.working() || r.hasUnknown() || r.CancelRequested || r.currentQuotaFailure() != nil ||
		a == nil || a.ID != cmd.Task || a.Task != "@review" || a.Kind != "review" || a.Node != "local" || !a.reviewTimedOut() || a.Result.Passed {
		return errors.New("expected the current timed-out Codex review")
	}
	route := a.Result.Routes[len(a.Result.Routes)-1]
	policy, err := checkRoutes(ctx, en.c)
	if err != nil || policy.Fingerprint != r.ModelPolicy || route.PolicyFingerprint != r.ModelPolicy ||
		route.Kind != "controller" || route.Agent != "codex" || route.Provider != policy.Controller.Provider ||
		route.Protocol != policy.Controller.Protocol || route.Model != policy.Controller.Model || route.Routed != route.Model {
		return errors.New("review provider evidence changed")
	}
	integration := r.latest("@integration")
	if integration == nil || integration.Result.Hash != cmd.Value || !r.checksMatch(en.c) {
		return errors.New("review input changed")
	}
	if err := checkProject(ctx, en.c, r); err != nil {
		return err
	}
	if err := verifyDelivery(ctx, r); err != nil {
		return err
	}
	if r.expired() || !lifecycle.Allows(g.Budget.MaxAttempts, g.AttemptsUsed, 1) || !lifecycle.Allows(g.Budget.MaxRepairs, g.Repairs, 1) || max(r.Requests, countRequests(r.ID)) >= requestCeiling(goalRequestLimit(g, en.c.MaxRequests)) {
		return errGoalBudgetExhausted
	}
	r.recordRepair(a, "review_timeout", r.gapKey(a), "retry_review", r.passedChecks(a))
	g.Repairs++
	a.Status = "superseded"
	r.State = "queued"
	r.Reason = ""
	return nil
}
