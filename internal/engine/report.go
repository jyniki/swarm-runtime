package engine

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"github.com/jyniki/swarm-runtime/internal/plan"
)

func (res Result) hasWriteArtifacts() bool {
	return res.Patch != "" || res.Hash != "" || len(res.Files) != 0 || res.JcodeWriteCalls != 0 ||
		res.GitRef != "" || res.Commit != "" || res.Checkpoint != "" || res.Path != ""
}

func (r *Run) reportWorkers() (map[string]*Attempt, error) {
	if err := plan.Validate(r.Tasks, len(r.Tasks)); err != nil {
		return nil, err
	}
	if err := plan.ValidateSelection(r.Tasks, r.Selections, true); err != nil {
		return nil, err
	}
	workers := make(map[string]*Attempt, len(r.Tasks))
	ids := map[string]bool{}
	var planned, selected *Attempt
	for _, a := range r.Attempts {
		if a == nil || !safeID.MatchString(a.ID) || ids[a.ID] {
			return nil, errors.New("invalid report attempt identity")
		}
		ids[a.ID] = true
		if a.Revision != r.Revision || a.Status == "superseded" {
			continue
		}
		if a.Status != "done" || !a.Result.Passed || a.Result.hasWriteArtifacts() || a.Epoch != r.Epoch || a.ReusedFrom != "" || !safeID.MatchString(a.Node) {
			return nil, errors.New("invalid report receipt")
		}
		switch a.Kind {
		case "plan":
			if planned != nil || a.Task != "@plan" || r.Request.Commander != "codex" {
				return nil, errors.New("conflicting report plan")
			}
			planned = a
			continue
		case "selection":
			if selected != nil || a.Task != "@selection" || r.Request.Commander != "codex" {
				return nil, errors.New("conflicting report selection")
			}
			selected = a
			continue
		case "worker":
			if workers[a.Task] != nil {
				return nil, errors.New("conflicting report attempt")
			}
		default:
			return nil, errors.New("unexpected report attempt")
		}
		workers[a.Task] = a
	}
	controller := r.Request.Commander == "codex"
	needsPlan := controller && (len(r.Request.Tasks) == 0 || r.Revision > 1)
	needsSelection := controller && len(r.Selections) > 0
	if needsPlan != (planned != nil) || needsSelection != (selected != nil) {
		return nil, errors.New("unexpected or missing controller receipt")
	}
	expected := r.Request.Tasks
	if planned != nil {
		expected = planned.Result.Plan
	}
	if selected != nil && selected.Result.Text != string(jsonBytes(r.Selections)) {
		return nil, errors.New("report selection changed")
	}
	if len(workers) != len(r.Tasks) || !bytes.Equal(jsonBytes(expected), jsonBytes(r.Tasks)) {
		return nil, errors.New("incomplete report plan")
	}
	return workers, nil
}

func (r *Run) assembleReport() error {
	g, p := r.Goal, r.Request.Policy
	if g == nil || p == nil || g.Endpoint != "report" || g.Autonomy != "L0" || p.Autonomy != "L0" || g.ID != p.GoalID || g.Accepted || r.Delivery != "" {
		return errors.New("invalid read-only endpoint")
	}
	if len(p.Criteria) != 1 || strings.TrimSpace(p.Criteria[0]) == "" || len(p.CriterionChecks) != 0 || !hashRE.MatchString(r.Request.Base) {
		return errors.New("invalid read-only report")
	}
	workers, err := r.reportWorkers()
	if err != nil {
		return err
	}
	criterion := p.Criteria[0]
	var report strings.Builder
	var sources []GoalEvidence
	for _, t := range r.Tasks {
		a := workers[t.ID]
		if a == nil || len(t.Write) != 0 || r.verifyWorkerInput(a, nil) != nil {
			return errors.New("missing or stale report source")
		}
		res := a.Result
		if strings.TrimSpace(res.Text) == "" {
			return errors.New("invalid read-only result")
		}
		if t.Candidate != "" && r.Selections[t.Candidate] != t.ID {
			continue
		}
		fmt.Fprintf(&report, "%s [%s @ %s] sha256=%s\n  %s\n", t.ID, a.ID, a.Node, digest([]byte(res.Text)), strings.ReplaceAll(res.Text, "\n", "\n  "))
		sources = append(sources, GoalEvidence{Criterion: criterion, CriterionID: digest([]byte(criterion)), Status: "sourced", Attempt: a.ID, GoalRevision: g.Revision, Revision: r.Revision, Base: r.Request.Base, Run: r.ID})
	}
	r.Summary = report.String()
	g.DeliveryHash = digest([]byte(r.Summary))
	for i := range sources {
		sources[i].Hash = g.DeliveryHash
	}
	g.Evidence = sources
	g.Verified = true
	r.State, r.Phase, r.Reason = "ready", "complete", ""
	return nil
}
