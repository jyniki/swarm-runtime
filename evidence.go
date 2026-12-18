package main

import (
	"context"
	"errors"
	"time"
)

// Evidence is a local projection of completed attempts, never a feedback loop.
// It deliberately excludes prompts, repo paths, replies and raw request IDs.
type evidenceRow struct {
	Task      int      `json:"task_index"`
	Attempt   int      `json:"attempt_index"`
	Revision  int      `json:"revision"`
	Result    string   `json:"worker_status"`
	Duration  *int64   `json:"worker_ms"`
	Policy    string   `json:"policy_fingerprint"`
	Group     string   `json:"requested_model"`
	Model     string   `json:"served_model"`
	Requested string   `json:"requested_effort"`
	Target    string   `json:"target_effort"`
	Sent      string   `json:"sent_effort"`
	HTTP      int      `json:"http_status"`
	Tokens    *int     `json:"reported_tokens"`
	Cost      *float64 `json:"reported_usd"`
}

type evidenceReport struct {
	Schema       int           `json:"schema"`
	Run          string        `json:"run_id"`
	State        string        `json:"state"`
	Revision     int           `json:"revision"`
	ChecksPassed bool          `json:"configured_checks_passed"`
	Rows         []evidenceRow `json:"worker_calls"`
}

func policyFingerprint(c Config) string {
	// An externally managed group may change without this process knowing.
	if c.Policy == nil {
		return "unknown"
	}
	return digest(jsonBytes([]any{"swarm-isolated-v1", c.Group, c.Policy, "order", "turn", "effort=auto"}))
}
func known(x string) string {
	if x == "" {
		return "unknown"
	}
	return x
}
func evidenceFor(r *Run) evidenceReport {
	out := evidenceReport{Schema: 1, Run: r.ID, Revision: r.Revision, State: r.State, Rows: []evidenceRow{}}
	if i := r.latest("@integration"); i != nil {
		out.ChecksPassed = len(r.Request.Checks) > 0 && i.Status == "done" && i.Result.Passed
	}
	tasks := map[string]int{}
	for i, a := range r.Attempts {
		if a.Kind != "worker" {
			continue
		}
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
		for _, route := range a.Result.Routes {
			v := evidenceRow{Task: tasks[a.Task], Attempt: i + 1, Revision: a.Revision, Result: a.Status, Duration: duration, Policy: known(route.PolicyFingerprint), Group: known(route.Model), Model: known(route.Served), Requested: known(route.Requested), Target: known(route.Target), Sent: known(route.Sent), HTTP: route.Status}
			if route.Tokens > 0 {
				v.Tokens = &route.Tokens
			}
			if route.Estimate > 0 {
				v.Cost = &route.Estimate
			}
			out.Rows = append(out.Rows, v)
		}
	}
	return out
}
func evidenceCLI(ctx context.Context, args []string) error {
	if len(args) != 1 || !safeID.MatchString(args[0]) {
		return errors.New("usage: swarmctl evidence RUN_ID")
	}
	r, e := current(ctx, args[0])
	if e != nil {
		return e
	}
	if r.working() {
		return errors.New("in-flight attempts: wait for receipts before export")
	}
	printJSON(evidenceFor(&r))
	return nil
}
