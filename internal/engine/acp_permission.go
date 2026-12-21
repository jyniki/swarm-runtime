package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// Permission replies are client responses to our JSON-RPC requests, not new
// commands. Late or duplicated responses never apply to a different turn.
func (s *acpService) permissionReply(q acpRequest) {
	var id string
	if json.Unmarshal(q.ID, &id) != nil {
		return
	}
	s.permitMu.Lock()
	ch := s.permits[id]
	delete(s.permits, id)
	s.permitMu.Unlock()
	if ch == nil {
		return
	}
	var decision struct {
		Outcome struct{ Outcome, OptionID string }
	}
	ch <- len(q.Error) == 0 && json.Unmarshal(q.Result, &decision) == nil && decision.Outcome.Outcome == "selected" && decision.Outcome.OptionID == "allow-once"
}
func (s *acpService) authorize(ctx context.Context, r *acpRecord, p *acpPending) bool {
	id := "permit-" + uid()
	ch := make(chan bool, 1)
	s.permitMu.Lock()
	s.permits[id] = ch
	s.permitMu.Unlock()
	defer func() { s.permitMu.Lock(); delete(s.permits, id); s.permitMu.Unlock() }()
	title := fmt.Sprintf("Swarm %s in %s: may send project context to configured model providers and run configured local actions and checks", p.Op, s.root)
	request := object{"toolCallId": id, "kind": "execute", "title": title, "status": "pending", "rawInput": object{"operation": p.Op, "project": s.project, "goal": p.Text, "run": r.RunID, "revision": p.Revision}}
	choices := []object{{"optionId": "allow-once", "name": "Allow this request", "kind": "allow_once"}, {"optionId": "reject-once", "name": "Reject", "kind": "reject_once"}}
	s.send(object{"jsonrpc": "2.0", "id": id, "method": "session/request_permission", "params": object{"sessionId": r.ID, "toolCall": request, "options": choices}})
	t := time.NewTimer(min(s.wait, 2*time.Minute))
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return false
	case yes := <-ch:
		return yes && ctx.Err() == nil
	}
}
