package engine

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jyniki/swarm-runtime/internal/modelkit"
	"github.com/jyniki/swarm-runtime/internal/routing"
	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

// Evidence is a local projection of completed attempts, never a feedback loop.
// It deliberately excludes prompts, repo paths, replies and raw request IDs.
type evidenceRow struct {
	modelkit.Evidence
	Reason         string   `json:"effort_reason"`
	Kind           string   `json:"kind"`
	Node           string   `json:"node"`
	Turn           int      `json:"turn"`
	Sequence       int      `json:"request_index"`
	Retry          int      `json:"attempt_for_task"`
	Routed         string   `json:"sent_model"`
	Failure        string   `json:"failure,omitempty"`
	Task           int      `json:"task_index"`
	Attempt        int      `json:"attempt_index"`
	Revision       int      `json:"revision"`
	Result         string   `json:"attempt_status"`
	Duration       *int64   `json:"attempt_ms"`
	Policy         string   `json:"policy_fingerprint"`
	Agent          string   `json:"agent"`
	Provider       string   `json:"provider"`
	Protocol       string   `json:"protocol"`
	RequestedModel string   `json:"requested_model"`
	Model          string   `json:"served_model"`
	Requested      string   `json:"requested_effort"`
	Target         string   `json:"target_effort"`
	Sent           string   `json:"sent_effort"`
	HTTP           int      `json:"http_status"`
	Tokens         *int     `json:"reported_tokens"`
	Cost           *float64 `json:"reported_usd"`
}

type evidenceReport struct {
	Schema       string        `json:"schema"`
	GoalID       string        `json:"goal_id"`
	GoalRevision int           `json:"goal_revision"`
	Base         string        `json:"base"`
	DeliveryHash string        `json:"delivery_hash"`
	Run          string        `json:"run_id"`
	State        string        `json:"state"`
	Revision     int           `json:"revision"`
	ChecksPassed bool          `json:"configured_checks_passed"`
	Rows         []evidenceRow `json:"calls"`
}

func known(x string) string {
	if x == "" {
		return "unknown"
	}
	return x
}
func evidenceFor(r *Run) evidenceReport {
	out := evidenceReport{Schema: Protocol, Base: r.Request.Base, Run: r.ID, Revision: r.Revision, State: r.State, Rows: []evidenceRow{}}
	if g := r.Goal; g != nil {
		out.GoalID, out.GoalRevision = g.ID, g.Revision
		if g.Verified && r.validateAcceptance() == nil {
			out.DeliveryHash = g.DeliveryHash
		}
	}
	if i := r.latest("@integration"); i != nil {
		out.ChecksPassed = len(r.Request.Checks) > 0 && i.Status == "done" && i.Result.Passed && (r.Goal == nil || r.checkIntegration(i) == nil)
	}
	tasks := map[string]int{}
	retries := map[string]int{}
	for i, a := range r.Attempts {
		retries[a.Task]++
		if _, ok := tasks[a.Task]; !ok {
			tasks[a.Task] = len(tasks) + 1
		}
		start, e1 := time.Parse(time.RFC3339Nano, a.Started)
		end, e2 := time.Parse(time.RFC3339Nano, a.Ended)
		var duration *int64
		if e1 == nil && e2 == nil && !end.Before(start) {
			d := end.Sub(start).Milliseconds()
			duration = &d
		}
		for seq, route := range a.Result.Routes {
			v := evidenceRow{Evidence: route.Evidence, Kind: known(route.Kind), Node: known(a.Node), Turn: route.Turn, Sequence: seq + 1, Retry: retries[a.Task], Routed: known(route.Routed), Failure: route.Failure, Task: tasks[a.Task], Attempt: i + 1, Revision: a.Revision, Result: a.Status, Duration: duration, Policy: known(route.PolicyFingerprint), Agent: known(route.Agent), Provider: known(route.Provider), Protocol: known(route.Protocol), RequestedModel: known(route.Model), Model: known(route.Served), Requested: known(route.Requested), Target: known(route.Target), Sent: known(route.Sent), HTTP: route.Status}
			if route.Tokens > 0 {
				v.Tokens = &route.Tokens
			}
			if route.CostKnown {
				v.Cost = &route.Estimate
			}
			v.Reason = route.Reason
			out.Rows = append(out.Rows, v)
		}
	}
	return out
}
func evidenceCLI(ctx context.Context, args []string) error {
	if len(args) < 1 || len(args) > 2 || !safeID.MatchString(args[0]) || len(args) == 2 && args[1] != "--summary" {
		return errors.New("usage: swarmctl evidence RUN_ID [--summary]")
	}
	r, e := current(ctx, args[0])
	if e != nil {
		return e
	}
	if r.working() {
		return errors.New("in-flight attempts: wait for receipts before export")
	}
	for _, a := range r.Attempts {
		for _, route := range a.Result.Routes {
			if !route.validReasoningEvidence() {
				return errors.New("invalid reasoning evidence")
			}
		}
	}
	report := evidenceFor(&r)
	if len(args) == 2 {
		printJSON(summarize(&r, report))
	} else {
		printJSON(report)
	}
	return nil
}

func sameModel(expected, observed string) bool {
	_, name, ok := strings.Cut(expected, "/")
	if !ok || observed == "" || observed == "unknown" {
		return false
	}
	return observed == expected || observed == name
}
func (r Route) completedReceipt() bool {
	return r.Status == 200 && r.Failure == "" && adapter.ValidModel(r.Routed) && sameModel(r.Routed, r.Served)
}

func (r Route) validReasoningEvidence() bool {
	if !adapter.ValidModel(r.Model) || r.Provider != adapter.ModelProvider(r.Model) {
		return false
	}
	agent, err := adapter.Executor(r.Agent)
	if err != nil || !adapter.ValidBinding(agent.Name, r.Model, r.Protocol) || r.Kind != agent.Stage && !(agent.Name == adapter.Codex && r.Kind == "question") {
		return false
	}
	if !routing.ValidAssessment(r.Target, r.Reason) {
		return false
	}
	if r.Protocol == "messages" && (r.Reported != "unknown" || r.Issue == "invalid_report" || r.Issue == "conflicting_reports") {
		return false
	}
	if r.Mapped != "unknown" {
		profile, err := modelkit.Resolve(r.Model)
		if err != nil {
			return false
		}
		expected, err := profile.Effort(r.Target)
		if err != nil || expected != r.Mapped {
			return false
		}
	}
	if r.Sent == "unknown" {
		if r.Routed != "unknown" || r.Status != 0 {
			return false
		}
	} else if r.Routed != r.Model || r.Status == 0 {
		return false
	}
	unsupported := r.Failure == "effort_unsupported"
	if unsupported && r.Status != 400 && r.Status != 422 {
		return false
	}
	return r.Evidence.Valid(r.Sent, r.Tokens, r.completedReceipt(), unsupported)
}

func verifyRoutes(rows []Route, model, protocol string) error {
	if len(rows) == 0 {
		return errors.New("missing provider receipt")
	}
	first := rows[0]
	for _, r := range rows {
		if r.Failure != "" || r.Status != 200 {
			return errors.New("failed provider request in attempt")
		}
		if r.Protocol != protocol || !sameModel(model, r.Served) || r.Routed != model {
			return errors.New("unverified upstream model")
		}
		if !r.validReasoningEvidence() {
			return errors.New("invalid reasoning evidence")
		}
		if r.Turn != 1 || r.Kind != first.Kind || r.Model != first.Model || r.PolicyFingerprint != first.PolicyFingerprint || r.Reason != first.Reason {
			return errors.New("inconsistent provider turn")
		}
		if r.Sent == "unknown" || r.Target != first.Target {
			return errors.New("unverified routing decision")
		}
	}
	return nil
}

type effortGroup struct {
	Model         string         `json:"requested_model"`
	Protocol      string         `json:"protocol"`
	Target        string         `json:"target_effort"`
	Sent          string         `json:"sent_effort"`
	Calls         int            `json:"calls"`
	Verifications map[string]int `json:"verifications"`
	Issues        map[string]int `json:"issues"`
	Attempts      map[string]int `json:"attempt_statuses"`
	UsageSamples  int            `json:"reasoning_usage_samples"`
	Zeros         int            `json:"zero_reasoning_samples"`
}

type effortSummary struct {
	Run          string         `json:"run_id"`
	State        string         `json:"state"`
	ChecksPassed bool           `json:"configured_checks_passed"`
	DeliveryHash string         `json:"delivery_hash"`
	Groups       []*effortGroup `json:"groups"`
}

func summarize(r *Run, report evidenceReport) effortSummary {
	out := effortSummary{report.Run, report.State, report.ChecksPassed, report.DeliveryHash, []*effortGroup{}}
	groups := map[[4]string]*effortGroup{}
	lastAttempt := map[*effortGroup]int{}
	for _, row := range report.Rows {
		if r.Attempts[row.Attempt-1].ReusedFrom != "" {
			continue
		}
		k := [4]string{row.RequestedModel, row.Protocol, row.Target, row.Sent}
		g := groups[k]
		if g == nil {
			g = &effortGroup{Model: row.RequestedModel, Protocol: row.Protocol, Target: row.Target, Sent: row.Sent, Verifications: map[string]int{}, Issues: map[string]int{}, Attempts: map[string]int{}}
			groups[k] = g
			out.Groups = append(out.Groups, g)
		}
		g.Calls++
		g.Verifications[row.Verification]++
		if row.Issue != "none" {
			g.Issues[row.Issue]++
		}
		if lastAttempt[g] != row.Attempt {
			g.Attempts[row.Result]++
			lastAttempt[g] = row.Attempt
		}
		if row.ReasoningTokens != nil {
			g.UsageSamples++
			if *row.ReasoningTokens == 0 {
				g.Zeros++
			}
		}
	}
	return out
}
