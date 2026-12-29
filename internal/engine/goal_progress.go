package engine

import (
	"slices"
	"strings"

	"github.com/jyniki/swarm-runtime/internal/lifecycle"
)

func (r *Run) failedCheck(a *Attempt, passed int) string {
	if passed >= len(r.Request.Checks) {
		return ""
	}
	check := r.Request.Checks[passed]
	if !strings.HasPrefix(a.Error, "check "+check+" failed: ") {
		return ""
	}
	return check
}

func (r *Run) recordRepair(a *Attempt, kind, key, action string, passed int) {
	g := r.Goal
	item := GoalRepair{Run: r.ID, GoalRevision: g.Revision, Revision: r.Revision, Task: a.Task, Attempt: a.ID, Kind: kind, Key: key, Action: action, Time: now(), PassedChecks: passed, Tests: a.Tests}
	d := lifecycle.GoalDefect{Actual: kind}
	source := a
	switch kind {
	case "worker_failed":
		d.Expected, d.Owner = "worker_success", a.Task
	case "check_failed":
		d.Expected, d.Check = "check_passed", r.failedCheck(a, passed)
	case "review_rejected", "review_timeout":
		d.Expected = "review_accepted"
		if kind == "review_timeout" {
			d.Expected = "review_decision"
		}
		if integration := r.latest("@integration"); integration != nil {
			source = integration
		}
	case "reconciled_inactive":
		d.Expected = "confirmed_outcome"
	}
	if len(source.Result.Hash) == 64 {
		d.Artifacts = []string{source.Result.Hash}
	}
	d.Evidence = digest(jsonBytes([]any{g.ID, g.Revision, r.ID, a.Epoch, a.Revision, r.Request.Base, a.Task, a.ID, key, kind, a.Error, a.Result.Text, source.ID, d.Artifacts, g.CheckManifest, source.Checks, source.Outputs, a.Tests}))
	item.Defect = d
	reason, split := repairReason(g.RepairLog, item)
	item.Decide(reason, split)
	g.RepairLog = append(g.RepairLog, item)
}

func repairReason(log []GoalRepair, next GoalRepair) (string, bool) {
	switch next.Action {
	case "stop_budget":
		return "budget_exhausted", false
	case "retry_review":
		return "review_timeout", false
	case "explicit_retry":
		return "confirmed_inactive", false
	}
	var previous *GoalRepair
	for i := len(log) - 1; i >= 0; i-- {
		old := &log[i]
		if old.Run != next.Run || old.GoalRevision != next.GoalRevision || old.Action != next.Action {
			continue
		}
		if next.Action == "retry_worker" && (next.Task != old.Task || next.Revision != old.Revision) {
			continue
		}
		if previous != nil {
			if sameFailure(*old, next) {
				return "cycle", false
			}
			continue
		}
		previous = old
		if sameFailure(*old, next) {
			return "same_gap", old.Strategy == "diagnose"
		}
	}
	if previous == nil {
		return "first_observation", false
	}
	switch {
	case previous.PassedChecks < next.PassedChecks:
		return "checks_advanced", false
	case previous.PassedChecks > next.PassedChecks:
		return "checks_lost", false
	}
	before, after := previous.Tests, next.Tests
	if before.Valid() && after.Valid() && before.Suite == after.Suite && before.Total == after.Total {
		switch {
		case strictSubset(after.Failed, before.Failed):
			return "tests_reduced", false
		case strictSubset(before.Failed, after.Failed):
			return "tests_added", false
		}
	}
	return "incomparable", false
}

func sameFailure(a, b GoalRepair) bool {
	if a.Key != b.Key || a.PassedChecks != b.PassedChecks {
		return false
	}
	if a.Tests == nil || b.Tests == nil {
		return a.Tests == b.Tests
	}
	return a.Tests.Suite == b.Tests.Suite && a.Tests.Total == b.Tests.Total && slices.Equal(a.Tests.Failed, b.Tests.Failed)
}

func strictSubset(subset, set []int) bool {
	if len(subset) >= len(set) {
		return false
	}
	for _, id := range subset {
		if _, found := slices.BinarySearch(set, id); !found {
			return false
		}
	}
	return true
}
