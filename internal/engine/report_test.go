package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestReportSourceIntegrity(t *testing.T) {
	c, _ := goalDemo(t)
	c.DefaultChecks = map[string][]string{"sample": {"pair"}}
	en := start(t, c)
	q := makeRun(task("first", "noop"), task("second", "noop"))
	q.Policy = &GoalPolicy{Autonomy: "L0"}
	r, err := en.create(context.Background(), q, uid())
	must(t, err)
	r = waitFor(t, en, r.ID, "ready")
	out := evidenceFor(r)
	if out.DeliveryHash == "" || out.DeliveryHash != digest([]byte(r.Summary)) || out.ChecksPassed || len(r.Goal.Evidence) != 2 {
		t.Fatalf("missing read-only report provenance: %+v", out)
	}
	for i, source := range r.Goal.Evidence {
		a := r.latest(r.Tasks[i].ID)
		if source.Attempt != a.ID || source.Status != "sourced" || source.Hash != out.DeliveryHash || len(source.Checks) != 0 || !strings.Contains(r.Summary, a.ID) || !strings.Contains(r.Summary, digest([]byte(a.Result.Text))) {
			t.Fatal("unbound report source", source)
		}
	}
	if _, err = en.command(r.ID, Command{Op: "accept", Value: out.DeliveryHash, Revision: r.Revision, Epoch: r.Epoch}, uid()); err == nil {
		t.Fatal("read-only report accepted as code delivery")
	}
	var partial Run
	must(t, json.Unmarshal(jsonBytes(r), &partial))
	partial.Tasks = partial.Tasks[1:]
	partial.Attempts = []*Attempt{partial.latest("second")}
	if partial.assembleReport() == nil {
		t.Fatal("accepted partial plan before export")
	}
	partial.Request.Commander = "codex"
	partial.Attempts = append(partial.Attempts, &Attempt{ID: uid(), Kind: "plan", Task: "@plan", Node: "local", Status: "done", Revision: partial.Revision, Epoch: partial.Epoch, Result: Result{Passed: true, Plan: partial.Tasks}})
	if partial.assembleReport() == nil {
		t.Error("explicit task list overridden by extra plan")
	}
	for name, edit := range map[string]func(*Run){
		"blocked": func(x *Run) { x.State = "blocked" },
		"spurious choice": func(x *Run) {
			x.Request.Commander = "codex"
			x.Attempts = append(x.Attempts, &Attempt{ID: uid(), Kind: "selection", Task: "@selection", Node: "local", Status: "done", Revision: x.Revision, Epoch: x.Epoch, Result: Result{Passed: true, Text: string(jsonBytes(x.Selections))}})
		},
		"stale plan": func(x *Run) { x.Request.Tasks[0].Goal = "replacement" },
		"unresolved plan": func(x *Run) {
			x.Attempts = append(x.Attempts, &Attempt{ID: uid(), Kind: "plan", Task: "@plan", Status: "unknown", Revision: x.Revision, Epoch: x.Epoch})
		},
		"missing task":       func(x *Run) { x.Tasks = x.Tasks[1:] },
		"missing attempt":    func(x *Run) { x.Attempts = x.Attempts[1:] },
		"conflicting result": func(x *Run) { a := *x.Attempts[0]; a.ID = uid(); x.Attempts = append([]*Attempt{&a}, x.Attempts...) },
		"changed text":       func(x *Run) { x.latest("first").Result.Text += "!" },
		"summary":            func(x *Run) { x.Summary += "!" },
		"stale epoch":        func(x *Run) { x.latest("second").Epoch++ },
		"changed input":      func(x *Run) { x.Tasks[1].Goal += "!" },
		"missing evidence":   func(x *Run) { x.Goal.Evidence = x.Goal.Evidence[1:] },
		"write":              func(x *Run) { x.latest("first").Result.Files = []string{"README"} },
		"delivery":           func(x *Run) { x.Delivery = "unexpected" },
		"wrong baseline":     func(x *Run) { x.Request.Base = strings.Repeat("b", 40) },
		"wrong goal":         func(x *Run) { x.Goal.ID = uid() },
	} {
		t.Run(name, func(t *testing.T) {
			var x Run
			must(t, json.Unmarshal(jsonBytes(r), &x))
			edit(&x)
			if evidenceFor(&x).DeliveryHash != "" {
				t.Fatal("invalid report exported")
			}
		})
	}
}

func TestReportSelectedCandidate(t *testing.T) {
	c, _ := goalDemo(t)
	en := start(t, c)
	q := makeRun(task("alpha", "noop"), task("beta", "noop"))
	q.Tasks[0].Candidate, q.Tasks[1].Candidate = "choice", "choice"
	q.Policy = &GoalPolicy{Autonomy: "L0"}
	r, err := en.create(context.Background(), q, uid())
	must(t, err)
	r = waitFor(t, en, r.ID, "choosing")
	_, err = en.command(r.ID, Command{Op: "select", Value: "beta", Revision: r.Revision, Epoch: r.Epoch}, uid())
	must(t, err)
	r = waitFor(t, en, r.ID, "ready")
	if len(r.Goal.Evidence) != 1 || r.Goal.Evidence[0].Attempt != r.latest("beta").ID || strings.Contains(r.Summary, r.latest("alpha").ID) || evidenceFor(r).DeliveryHash == "" {
		t.Fatal("unexpected candidate report")
	}
	r.Request.Commander = "codex"
	r.Request.Tasks = nil
	plan := &Attempt{ID: uid(), Kind: "plan", Task: "@plan", Node: "local", Status: "done", Revision: r.Revision, Epoch: r.Epoch, Result: Result{Passed: true, Plan: r.Tasks}}
	choice := &Attempt{ID: uid(), Kind: "selection", Task: "@selection", Node: "local", Status: "done", Revision: r.Revision, Epoch: r.Epoch, Result: Result{Passed: true, Text: string(jsonBytes(r.Selections))}}
	r.Attempts = append(r.Attempts, plan, choice)
	must(t, r.validateAcceptance())
	for _, a := range []*Attempt{plan, choice} {
		a.Result.Files = []string{"extra"}
		if r.validateAcceptance() == nil {
			t.Error("unexpected write in", a.Kind)
		}
		a.Result.Files = nil
	}
	choice.Result.Text = `{"choice":"alpha"}`
	if r.assembleReport() == nil {
		t.Fatal("selection disagrees with controller receipt")
	}
	choice.Result.Text = string(jsonBytes(r.Selections))
	r.Selections["choice"] = "alpha"
	if evidenceFor(r).DeliveryHash != "" {
		t.Fatal("changed selection exported")
	}
}
