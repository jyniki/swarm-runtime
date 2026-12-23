package engine

import (
	"context"
	"encoding/csv"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
)

// Evidence is a local projection of completed attempts, never a feedback loop.
// It deliberately excludes prompts, repo paths, replies and raw request IDs.
type evidenceRow struct {
	Kind      string   `json:"kind"`
	Node      string   `json:"node"`
	Turn      int      `json:"turn"`
	Sequence  int      `json:"request_index"`
	Retry     int      `json:"attempt_for_task"`
	Effective string   `json:"effective_effort"`
	Routed    string   `json:"sent_model"`
	Failure   string   `json:"failure,omitempty"`
	Task      int      `json:"task_index"`
	Attempt   int      `json:"attempt_index"`
	Revision  int      `json:"revision"`
	Result    string   `json:"attempt_status"`
	Duration  *int64   `json:"attempt_ms"`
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
		out.ChecksPassed = len(r.Request.Checks) > 0 && i.Status == "done" && i.Result.Passed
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
			v := evidenceRow{Kind: known(route.Kind), Node: known(a.Node), Turn: route.Turn, Sequence: seq + 1, Retry: retries[a.Task], Routed: known(route.Routed), Effective: known(route.Effective), Failure: route.Failure, Task: tasks[a.Task], Attempt: i + 1, Revision: a.Revision, Result: a.Status, Duration: duration, Policy: known(route.PolicyFingerprint), Group: known(route.Model), Model: known(route.Served), Requested: known(route.Requested), Target: known(route.Target), Sent: known(route.Sent), HTTP: route.Status}
			if route.Tokens > 0 {
				v.Tokens = &route.Tokens
			}
			if route.CostKnown {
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

func sameModel(expected, observed string) bool {
	_, name, _ := strings.Cut(expected, "/")
	return observed == expected || observed == name
}
func observedEffort(s string) string {
	if one(s, "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent") {
		return s
	}
	return "unknown"
}
func verifyRoutes(rows []Route, model string) error {
	if len(rows) == 0 {
		return errors.New("missing Magpie request receipt")
	}
	for _, r := range rows {
		if r.Failure != "" || r.Status != 200 {
			return errors.New("failed Magpie request in attempt")
		}
		for _, observed := range []string{r.Routed, r.Served} {
			if known(observed) != "unknown" && !sameModel(model, observed) {
				return errors.New("unexpected Magpie model")
			}
		}
	}
	return nil
}

func enrich(ctx context.Context, c Config, rows []Route) {
	if len(rows) == 0 {
		return
	}
	// Usage can lag a completed stream. Retry only the read, once, when an
	// identified successful request is missing a receipt. Never retry inference.
	sub, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	fetch := func() ([]byte, error) {
		read, stop := context.WithTimeout(sub, 4*time.Second)
		defer stop()
		return magpieRead(read, c, "usage", "--csv", "--last", "2h")
	}
	data, err := fetch()
	var pending []int
	if err == nil {
		pending = mergeUsage(rows, string(data))
	} else {
		for i, r := range rows {
			if needsReceipt(r) {
				pending = append(pending, i)
			}
		}
	}
	if len(pending) == 0 {
		return
	}
	select {
	case <-sub.Done():
		return
	case <-time.After(200 * time.Millisecond):
	}
	data, err = fetch()
	if err != nil {
		return
	}
	// Do not revisit an earlier ambiguous or already matched receipt.
	late := make([]Route, len(pending))
	for i, index := range pending {
		late[i] = rows[index]
	}
	mergeUsage(late, string(data))
	for i, index := range pending {
		rows[index] = late[i]
	}
}

func needsReceipt(r Route) bool {
	return r.Status == 200 && r.Failure == "" && (r.Request != "" || r.Response != "") && known(r.Served) == "unknown"
}

// In Magpie usage CSV, effort describes the individual upstream try (checked
// against the isolated replay fixture), not the classifier or provider result.
// Never infer the served model from the group or a neighboring CSV row.
// Return indices with missing, potentially late rows, never ambiguous ones.
func mergeUsage(rows []Route, raw string) []int {
	var pending []int
	data, err := csv.NewReader(strings.NewReader(raw)).ReadAll()
	if err != nil || len(data) == 0 {
		return nil
	}
	columns := map[string]int{}
	for i, name := range data[0] {
		if _, ok := columns[name]; ok {
			return nil
		}
		columns[name] = i
	}
routes:
	for i, r := range rows {
		if r.Response == "" && r.Request == "" {
			continue
		}
		var match []string
		get := func(record []string, name string) string {
			if k, ok := columns[name]; ok {
				return record[k]
			}
			return ""
		}
		for _, record := range data[1:] {
			if get(record, "requested_model") != r.Model {
				continue
			}
			req, res := get(record, "request_id"), get(record, "response_id")
			if r.Request != "" && req != "" && r.Request != req || r.Response != "" && res != "" && r.Response != res {
				continue
			}
			if !(req != "" && req == r.Request || res != "" && res == r.Response) {
				continue
			}
			if match != nil {
				continue routes
			}
			match = record
		}
		if match == nil {
			if needsReceipt(r) {
				pending = append(pending, i)
			}
			continue
		}
		if v := get(match, "served_model"); v != "" && v != r.Model {
			if known(r.Served) != "unknown" && r.Served != v && !sameModel(v, r.Served) && !sameModel(r.Served, v) {
				rows[i].Failure = "conflicting served models"
			} else {
				rows[i].Served = v
			}
		}
		if sent := get(match, "sent_model"); sent != "" {
			rows[i].Routed = sent
		}
		if eff := observedEffort(get(match, "effort")); eff != "unknown" && known(rows[i].Sent) == "unknown" {
			rows[i].Sent = eff
		}
		for k, ptr := range map[string]*string{"classifier_effort": &rows[i].Target, "sent_effort": &rows[i].Sent, "effective_effort": &rows[i].Effective} {
			if value := observedEffort(get(match, k)); value != "unknown" {
				if known(*ptr) != "unknown" && *ptr != value {
					rows[i].Failure = "conflicting effort evidence"
				} else {
					*ptr = value
				}
			}
		}
		if v, err := strconv.ParseFloat(get(match, "cost_usd"), 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 {
			rows[i].Estimate = v
			rows[i].CostKnown = true
		}
	}
	return pending
}
