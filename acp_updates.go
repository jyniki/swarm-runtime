package main

import (
	"fmt"
	"strings"
)

// Ordered updates expose task names, execution nodes and status. Raw process
// arguments, repository patches and model traces are not copied into the UI.
func acpTaskUpdates(row Run) object {
	entries := make([]object, 0, len(row.Tasks))
	for _, task := range row.Tasks {
		label := task.ID + ": " + trim(task.Goal, 200)
		status := "pending"
		if a := row.latest(task.ID); a != nil {
			switch a.Status {
			case "running":
				status = "in_progress"
			case "done":
				status = "completed"
			default:
				label += " [" + a.Status + "]"
			}
		}
		entries = append(entries, object{"content": label, "priority": "medium", "status": status})
	}
	return object{"sessionUpdate": "plan", "entries": entries}
}
func acpAttemptUpdate(a Attempt, event string) object {
	if a.ID == "" || a.Task == "" {
		return nil
	}
	title := fmt.Sprintf("%s @ %s", a.Task, a.Node)
	if event == "attempt.started" {
		return object{"sessionUpdate": "tool_call", "toolCallId": a.ID, "kind": "other", "title": title, "status": "in_progress"}
	}
	status := "failed"
	if a.Status == "done" {
		status = "completed"
	}
	return object{"sessionUpdate": "tool_call_update", "toolCallId": a.ID, "title": title + " [" + a.Status + "]", "status": status}
}
func (r *acpRecord) remember(update object) {
	switch update["sessionUpdate"] {
	case "plan":
		r.planDigest = digest(jsonBytes(update))
	case "tool_call", "tool_call_update":
		id, _ := update["toolCallId"].(string)
		status, _ := update["status"].(string)
		r.toolStatus[id] = status
	}
}
func (s *acpService) progress(r *acpRecord, v acpView) error {
	if r.toolStatus == nil {
		r.toolStatus = make(map[string]string)
		for _, entry := range r.History {
			r.remember(entry)
		}
	}
	updates := v.Updates
	for _, update := range updates {
		r.remember(update)
	}
	// Crash recovery and reconciliation can finish an attempt without a
	// corresponding attempt.done event. Close only already-visible calls.
	for _, a := range v.Attempts {
		if a == nil || a.Status == "running" || r.toolStatus[a.ID] == "" {
			continue
		}
		if u := acpAttemptUpdate(*a, ""); u != nil && r.toolStatus[a.ID] != u["status"] {
			updates = append(updates, u)
			r.remember(u)
		}
	}
	if s.demo {
		state := "pending"
		if v.State == "running" {
			state = "in_progress"
		}
		if v.Verified {
			state = "completed"
		}
		v.Plan = object{"sessionUpdate": "plan", "entries": []object{{"priority": "medium", "content": "Verify synthetic interval union and integration", "status": state}}}
	}
	if v.Plan != nil && digest(jsonBytes(v.Plan)) != r.planDigest {
		updates = append(updates, v.Plan)
		r.remember(v.Plan)
	}
	for len(v.Events) > 0 {
		n := min(len(v.Events), acpLegacyPageSize)
		updates = append(updates, acpText("agent", fmt.Sprintf("[%s] %s\n", v.Phase, strings.Join(v.Events[:n], ", "))))
		v.Events = v.Events[n:]
	}
	if len(updates) == 0 {
		return nil
	}
	r.Cursor = v.Cursor
	r.History = append(r.History, updates...)
	if e := s.save(r); e != nil {
		return e
	}
	for _, update := range updates {
		s.notify(r.ID, update)
	}
	return nil
}
