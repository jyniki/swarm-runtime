package engine

import (
	"errors"
	"net/http"
	"slices"
	"strconv"

	"github.com/jyniki/swarm-runtime/internal/lifecycle"
	"github.com/jyniki/swarm-runtime/pkg/protocol"
)

func (r *Run) blockingAttempt() *Attempt {
	if r.State == "blocked" {
		for _, a := range r.Attempts {
			if a.Status == "failed" && a.Epoch == r.Epoch && a.Revision == r.Revision && r.Reason == a.Task+": "+a.Error && r.latest(a.Task) == a {
				return a
			}
		}
	}
	return nil
}

func (a *Attempt) modelFailure() string {
	if a == nil || len(a.Result.Routes) == 0 {
		return ""
	}
	failure := a.Result.Routes[len(a.Result.Routes)-1].Failure
	switch failure {
	case "", "effort_unsupported", "responses_required", "quota_exhausted", "rate_limited", "limit_unspecified",
		"response_truncated", "response_invalid", "response_incomplete", "response_failed", "response_empty":
		return failure
	case "gateway rejected":
		return "gateway_rejected"
	case "gateway unavailable":
		return "gateway_unavailable"
	default:
		return "unresolved"
	}
}

func scopedSnapshot(s *Grant, snap runSnapshot) object {
	r := snap.Run
	attempts := []object{}
	for _, a := range r.Attempts {
		routes := slices.Clone(a.Result.Routes)
		for i := range routes {
			routes[i].Request, routes[i].Response = "", ""
		}
		result := object{"passed": a.Result.Passed, "files": a.Result.Files, "routes": routes}
		if s.Client == "studio" && a.Kind == "worker" && a.ReusedFrom == "" && one(a.Result.Engine, "git", "layerfs") {
			result["engine"] = a.Result.Engine
			if a.Result.Engine == "layerfs" && (len(a.Result.Files) > 0 || a.Revision == r.Revision && len(r.task(a.Task).Write) > 0 && a.Status == "failed") {
				result["checkpoint_recorded"] = layerCommitID.MatchString(a.Result.Checkpoint)
			}
		}
		if s.Client == "studio" && one(a.Kind, "worker", "reuse") && a.Status == "done" && a.Result.Passed && len(a.Result.Files) > 0 && len(a.Result.Hash) == 64 && hashRE.MatchString(a.Result.Hash) {
			result["sha256"] = a.Result.Hash
		}
		// Only expose the checked candidate, never a pending publication or a local path.
		if a.Kind == "worker" && a.Node != "local" && a.Status == "done" && a.Result.Passed &&
			a.Result.GitRef == candidateRef(r, a) && hashRE.MatchString(a.Result.Commit) {
			result["git_ref"], result["commit"] = a.Result.GitRef, a.Result.Commit
		}
		attempts = append(attempts, object{"id": a.ID, "task": a.Task, "failure_class": a.FailureClass, "reused_from": a.ReusedFrom, "kind": a.Kind, "node": a.Node, "status": a.Status, "revision": a.Revision, "epoch": a.Epoch, "started": a.Started, "ended": a.Ended, "result": result})
	}
	view := object{"id": r.ID, "request": object{"goal": r.Request.Goal, "project": r.Request.Project, "base": r.Request.Base, "source": r.Request.Source, "mode": r.Request.Mode, "acceptance": r.Request.Acceptance, "commander": r.Request.Commander, "policy": r.Request.Policy}, "state": r.State, "phase": r.Phase, "reason": trim(r.Reason, 400), "summary": trim(r.Summary, 4000), "created": r.Created, "updated": r.Updated, "epoch": r.Epoch, "revision": r.Revision, "tasks": r.Tasks, "attempts": attempts, "inference_requests": max(r.Requests, countRequests(r.ID)), "event_cursor": snap.EventCursor, "goal": r.Goal, "allowed_actions": s.actions(r)}
	if a := r.blockingAttempt(); a != nil {
		view["blocking_attempt"] = a.ID
		if code := a.modelFailure(); code != "" {
			view["model_failure"] = code
		}
	}
	return view
}
func (en *Engine) clientAPI(grants []*Grant) http.Handler {
	principal := grants[0]
	for _, g := range grants {
		if g.Control {
			principal = g
			break
		}
	}
	m := http.NewServeMux()
	deny := func(w http.ResponseWriter) { problem(w, protocol.CodeAuthorizationDenied) }
	conflict := func(w http.ResponseWriter) { problem(w, protocol.CodeConflict) }
	snapshot := func(w http.ResponseWriter, q *http.Request, id string) (runSnapshot, *Grant, bool) {
		r, e := en.store.snapshot(id)
		if e == nil {
			g := en.c.grant(principal.Client, r.Request.Project)
			if g != nil && g.matches(r.Run) && g.valid(q.Context(), en.c) {
				return r, g, true
			}
		}
		deny(w)
		return runSnapshot{}, nil, false
	}
	respond := func(w http.ResponseWriter, q *http.Request, id string) {
		if r, g, ok := snapshot(w, q, id); ok {
			body := scopedSnapshot(g, r)
			if g.Questions && g.Control && en.questionAvailable(r) {
				body["allowed_actions"] = append(body["allowed_actions"].([]string), "ask")
			}
			if principal.Client == "studio" && (q.Method == "POST" || q.PathValue("key") != "") {
				key := q.PathValue("key")
				if key == "" {
					key = q.Header.Get("Idempotency-Key")
				}
				rec, err := en.store.db.Receipt(g.key(key))
				if err != nil || rec.RunID != id || !g.Control || rec.OperationID != key {
					conflict(w)
					return
				}
				body["receipt"] = rec
			}
			reply(w, 200, body)
		}
	}
	m.HandleFunc("GET /v1/projects", func(w http.ResponseWriter, q *http.Request) {
		out := []object{}
		for _, g := range grants {
			if g.valid(q.Context(), en.c) {
				project := object{"id": g.Project, "base": g.Base, "control": g.Control}
				if g.ExecutionMode != "" {
					names, _ := en.c.workerPolicy(g.Project)
					project["execution_mode"], project["worker_nodes"] = g.ExecutionMode, names
					access := make(map[string]string, len(names))
					for _, name := range names {
						access[name] = en.c.Nodes[name].modelAccess()
					}
					project["node_access"] = access
				}
				out = append(out, project)
			}
		}
		reply(w, 200, out)
	})
	validGrants := func(q *http.Request) []Grant {
		valid := []Grant{}
		for _, g := range grants {
			if g.valid(q.Context(), en.c) {
				valid = append(valid, *g)
			}
		}
		return valid
	}
	if principal.Client == "studio" {
		m.HandleFunc("GET /v1/projects/{project}/nodes/{node}", en.projectNodeHandler(grants))
		en.registerQuestions(m, principal)
		m.HandleFunc("GET /v1/runs/{id}/turns", func(w http.ResponseWriter, q *http.Request) {
			if _, grant, ok := snapshot(w, q, q.PathValue("id")); ok {
				en.turnsFor(w, q, grant)
			}
		})
		m.HandleFunc("GET /v1/inbox", func(w http.ResponseWriter, q *http.Request) {
			offset, snapshot, ok := inboxCursor(q)
			if !ok {
				problem(w, protocol.CodeBadRequest)
				return
			}
			page, err := en.inbox(q.Context(), validGrants(q), offset, snapshot)
			if err != nil {
				conflict(w)
				return
			}
			reply(w, http.StatusOK, page)
		})
	}
	m.HandleFunc("GET /v1/runs", func(w http.ResponseWriter, q *http.Request) {
		rows, e := en.store.db.VisibleRuns(jsonBytes(validGrants(q)))
		if e != nil {
			conflict(w)
			return
		}
		reply(w, 200, rows)
	})
	m.HandleFunc("GET /v1/runs/{id}", func(w http.ResponseWriter, q *http.Request) { respond(w, q, q.PathValue("id")) })
	m.HandleFunc("GET /v1/runs/{id}/events", func(w http.ResponseWriter, q *http.Request) {
		if _, s, ok := snapshot(w, q, q.PathValue("id")); ok {
			en.eventsPage(w, q, s)
		}
	})
	m.HandleFunc("GET /v1/runs/{id}/delivery", func(w http.ResponseWriter, q *http.Request) {
		r, _, ok := snapshot(w, q, q.PathValue("id"))
		if !ok {
			return
		}
		if q.URL.Query().Get("revision") != strconv.Itoa(r.Revision) {
			problem(w, protocol.CodeStaleRevision)
			return
		}
		if r.Goal == nil || !r.Goal.Verified || r.Goal.Endpoint != "worktree" || !r.checksMatch(en.c) || r.validateAcceptance() != nil {
			problem(w, protocol.CodeDeliveryUnverified)
			return
		}
		view, e := deliveryView(q.Context(), r.Run, q)
		if e != nil {
			problem(w, protocol.CodeDeliveryUnverified)
			return
		}
		reply(w, 200, view)
	})
	if principal.Control {
		m.HandleFunc("GET /v1/receipts/{key}", func(w http.ResponseWriter, q *http.Request) {
			id, e := en.store.db.ReceiptID(principal.key(q.PathValue("key")))
			if e != nil {
				problem(w, protocol.CodeUnknownReceipt)
				return
			}
			respond(w, q, id)
		})
		m.HandleFunc("POST /v1/runs", func(w http.ResponseWriter, q *http.Request) {
			var req Request
			if readBody(w, q, &req) != nil {
				deny(w)
				return
			}
			s := en.c.grant(principal.Client, req.Project)
			if s == nil || !s.Control || !s.valid(q.Context(), en.c) || req.Base != s.Base || req.Commander != "" || req.Mode != "" || len(req.Checks)+len(req.Tasks) != 0 || req.Source != "" || req.Reference != "" || validateContext(req.Context) != nil {
				deny(w)
				return
			}
			req.Source = s.Client
			if s.Client == "multica" {
				req.Reference = digest([]byte(q.Header.Get("Idempotency-Key")))
			}
			req.Commander = "codex"
			req.Mode = "local"
			if s.ExecutionMode != "" {
				req.Mode = s.ExecutionMode
			}
			if req.Policy == nil {
				req.Policy = &GoalPolicy{}
			}
			if req.Policy.GoalID != "" {
				deny(w)
				return
			}
			if en.c.StudioDemo {
				if req.Project != "demo" || req.Goal != "区间规范化与序列化" || req.Policy.Autonomy == "L0" {
					deny(w)
					return
				}
				req.Commander = "manual"
				req.Tasks = []Task{{ID: "normalize", Goal: "区间规范化", Action: "normalize", Write: []string{"intervals.py"}}, {ID: "serialize", Goal: "区间序列化", Action: "serialize", Write: []string{"serialize.py"}}}
			}
			r, e := en.create(q.Context(), req, s.key(q.Header.Get("Idempotency-Key")))
			if errors.Is(e, errGoalBudgetExhausted) {
				problem(w, protocol.CodeBudgetExhausted)
				return
			}
			if e != nil {
				conflict(w)
				return
			}
			respond(w, q, r.ID)
		})
		m.HandleFunc("POST /v1/runs/{id}/commands", func(w http.ResponseWriter, q *http.Request) {
			snap, s, ok := snapshot(w, q, q.PathValue("id"))
			if !ok {
				return
			}
			var cmd Command
			if !s.Control || readBody(w, q, &cmd) != nil || cmd.Source != "" || cmd.Reference != "" || cmd.Epoch < 1 || cmd.Revision < 1 || !one(cmd.Op, "decide", "message", "accept", "pause", "resume", "cancel") {
				deny(w)
				return
			}
			key := s.key(q.Header.Get("Idempotency-Key"))
			if _, err := en.store.db.ReceiptID(key); err != nil {
				if !one(cmd.Op, s.actions(snap.Run)...) {
					deny(w)
					return
				}
				if cmd.Op == "message" && cmd.Task != "" && (snap.Goal == nil || cmd.Task != snap.Goal.DeliveryHash || verifyDelivery(q.Context(), snap.Run) != nil) {
					conflict(w)
					return
				}
			}
			r, e := en.commandContext(q.Context(), snap.ID, cmd, key)
			if errors.Is(e, lifecycle.ErrStaleRevision) {
				problem(w, protocol.CodeStaleRevision)
				return
			}
			if e != nil {
				conflict(w)
				return
			}
			respond(w, q, r.ID)
		})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Method == "GET" && q.URL.Path == "/v1/health" {
			reply(w, 200, object{"protocol": Protocol, "version": Version, "instance": en.c.Instance, "client": principal.Client, "capabilities": principal.caps(), "demo": en.c.StudioDemo, "routing_policy": en.c.Providers.Policy(), "adapters": en.c.bindings(), "coordinator": en.coordinator})
			return
		}
		if q.Method == "POST" && principal.Client != "studio" && q.URL.Path != "/v1/runs" {
			deny(w)
			return
		}
		if q.Method == "POST" && (!principal.Control || !safeID.MatchString(q.Header.Get("Idempotency-Key"))) {
			deny(w)
			return
		}

		m.ServeHTTP(w, q)
	})
}
