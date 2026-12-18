package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// Grant is server-side. The client descriptor never contains an administrator token.
type Grant struct {
	Client  string `json:"client"`
	Project string `json:"project"`
	Root    string `json:"root"`
	Base    string `json:"base"`
	Origin  string `json:"origin"`
	Digest  string `json:"digest"`
	Control bool   `json:"control"`
}

func grantClient(ctx context.Context, client string, args []string) error {
	if len(args) < 2 || len(args) > 3 || args[0] != "grant" || (len(args) == 3 && args[2] != "--control") {
		return errors.New("expected grant PROJECT [--control]")
	}
	if _, err := config(); err != nil {
		return err
	}
	unlock, err := lockFile(ctx, filepath.Join(home(), "init.lock"))
	if err != nil {
		return err
	}
	defer unlock()
	c, err := config()
	if err != nil {
		return err
	}
	file := filepath.Join(home(), client+".json")
	if _, e := os.Lstat(file); !os.IsNotExist(e) || c.Studio != nil {
		return errors.New("refusing to replace a client grant")
	}
	project := args[1]
	root, err := resolve(ctx, c, project)
	if err != nil {
		return err
	}
	base, err := verifyBase(ctx, root, "")
	if err != nil {
		return err
	}
	token := uid() + uid()
	c.Studio = &Grant{Client: client, Project: project, Root: root, Base: base, Origin: origin(ctx, root), Digest: digest([]byte(token)), Control: len(args) == 3}
	descriptor := object{"client": client, "protocol": Protocol, "address": address(), "instance": c.Instance, "token": token}
	if err = atomicFile(file, jsonBytes(descriptor)); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err == nil {
		err = atomicFile(filepath.Join(home(), "config.json"), b)
	}
	if err != nil {
		os.Remove(file)
		return err
	}
	fmt.Println("restart swarmd to activate", file)
	return nil
}
func (s *Grant) valid(ctx context.Context, c Config) bool {
	root, e := resolve(ctx, c, s.Project)
	if e != nil || root != s.Root {
		return false
	}
	base, e := verifyBase(ctx, root, "")
	return e == nil && base == s.Base && origin(ctx, root) == s.Origin
}
func (s *Grant) matches(r *Run) bool {
	return r != nil && r.Request.Project == s.Project && r.Request.Base == s.Base && r.Path == s.Root && r.Origin == s.Origin
}
func (s *Grant) key(k string) string { return "scoped:" + s.Digest + ":" + k }
func (s *Grant) caps() []string {
	caps := []string{"projects", "runs", "events", "delivery"}
	if s.Control {
		caps = append(caps, "submit")
		if s.Client == "studio" {
			caps = append(caps, "commands")
		}
	}
	return caps
}
func (s *Grant) actions(r *Run) []string {
	out := []string{}
	if s.Client != "studio" || !s.Control || r.Goal == nil || r.CancelRequested {
		return out
	}
	if one(r.State, "queued", "running") {
		out = append(out, "pause")
	}
	if r.State == "paused" {
		out = append(out, "resume")
	}
	if one(r.State, "running", "queued", "waiting", "paused", "blocked", "ready") {
		if r.State != "ready" {
			out = append(out, "cancel")
		}
		uncertain := false
		for _, a := range r.Attempts {
			if a.Status == "unknown" {
				uncertain = true
			}
		}
		if uncertain {
			return []string{}
		}
		if r.Request.Commander == "codex" && !r.Goal.Accepted {
			out = append(out, "message")
		}
		for _, d := range r.Goal.Decisions {
			expiry, e := time.Parse(time.RFC3339Nano, d.Expires)
			if e == nil && time.Now().Before(expiry) && d.Status == "pending" && d.Revision == r.Revision && one(r.State, "running", "queued", "waiting") {
				out = append(out, "decide")
				break
			}
		}
		if r.State == "ready" && r.Goal.Endpoint == "worktree" && r.Goal.Verified && !r.Goal.Accepted && r.Goal.DeliveryHash != "" {
			out = append(out, "accept")
		}
	}
	return out
}
func scopedSnapshot(s *Grant, snap runSnapshot) object {
	r := snap.Run
	attempts := []object{}
	for _, a := range r.Attempts {
		attempts = append(attempts, object{"id": a.ID, "task": a.Task, "kind": a.Kind, "node": a.Node, "status": a.Status, "revision": a.Revision, "epoch": a.Epoch, "started": a.Started, "ended": a.Ended, "result": object{"passed": a.Result.Passed, "files": a.Result.Files, "routes": a.Result.Routes}})
	}
	return object{"id": r.ID, "request": object{"goal": r.Request.Goal, "project": r.Request.Project, "base": r.Request.Base, "source": r.Request.Source, "mode": r.Request.Mode, "acceptance": r.Request.Acceptance, "commander": r.Request.Commander, "policy": r.Request.Policy}, "state": r.State, "phase": r.Phase, "reason": trim(r.Reason, 400), "summary": trim(r.Summary, 4000), "created": r.Created, "updated": r.Updated, "epoch": r.Epoch, "revision": r.Revision, "tasks": r.Tasks, "attempts": attempts, "inference_requests": r.Requests, "event_cursor": snap.EventCursor, "goal": r.Goal, "allowed_actions": s.actions(r)}
}
func (en *Engine) studioAPI() http.Handler {
	s := en.c.Studio
	m := http.NewServeMux()
	deny := func(w http.ResponseWriter) { reply(w, 403, object{"error": "project or action unavailable"}) }
	conflict := func(w http.ResponseWriter) { reply(w, 409, object{"error": "state, revision or request conflict"}) }
	snapshot := func(w http.ResponseWriter, id string) (runSnapshot, bool) {
		r, e := en.store.snapshot(id)
		if e != nil || !s.matches(r.Run) {
			deny(w)
			return runSnapshot{}, false
		}
		return r, true
	}
	respond := func(w http.ResponseWriter, id string) {
		if r, ok := snapshot(w, id); ok {
			reply(w, 200, scopedSnapshot(s, r))
		}
	}
	m.HandleFunc("GET /v1/projects", func(w http.ResponseWriter, q *http.Request) {
		reply(w, 200, []object{{"id": s.Project, "base": s.Base}})
	})
	m.HandleFunc("GET /v1/runs", func(w http.ResponseWriter, q *http.Request) {
		rows, e := en.store.visibleRuns(s)
		if e != nil {
			conflict(w)
			return
		}
		reply(w, 200, rows)
	})
	m.HandleFunc("GET /v1/runs/{id}", func(w http.ResponseWriter, q *http.Request) { respond(w, q.PathValue("id")) })
	m.HandleFunc("GET /v1/runs/{id}/events", func(w http.ResponseWriter, q *http.Request) {
		if _, ok := snapshot(w, q.PathValue("id")); ok {
			en.eventsPage(w, q, true)
		}
	})
	m.HandleFunc("GET /v1/runs/{id}/delivery", func(w http.ResponseWriter, q *http.Request) {
		r, ok := snapshot(w, q.PathValue("id"))
		if !ok {
			return
		}
		if q.URL.Query().Get("revision") != strconv.Itoa(r.Revision) {
			conflict(w)
			return
		}
		if r.Goal == nil || !r.Goal.Verified || r.Goal.Endpoint != "worktree" || !r.checksMatch(en.c) || r.validateAcceptance() != nil {
			conflict(w)
			return
		}
		view, e := deliveryView(q.Context(), r.Run, q)
		if e != nil {
			conflict(w)
			return
		}
		reply(w, 200, view)
	})
	if s != nil && s.Control {
		m.HandleFunc("GET /v1/receipts/{key}", func(w http.ResponseWriter, q *http.Request) {
			id, e := en.store.receiptID(s.key(q.PathValue("key")))
			if e != nil {
				reply(w, 404, object{"error": "receipt not confirmed"})
				return
			}
			respond(w, id)
		})
		m.HandleFunc("POST /v1/runs", func(w http.ResponseWriter, q *http.Request) {
			var req Request
			if readBody(w, q, &req) != nil || req.Project != s.Project || req.Base != s.Base || req.Commander != "" || req.Mode != "" || len(req.Checks)+len(req.Tasks) != 0 || req.Source != "" || req.Reference != "" || req.Context != "" {
				deny(w)
				return
			}
			req.Source = s.Client
			if s.Client == "multica" {
				req.Reference = digest([]byte(q.Header.Get("Idempotency-Key")))
			}
			req.Commander = "codex"
			req.Mode = "local"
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
			if e != nil {
				conflict(w)
				return
			}
			respond(w, r.ID)
		})
		m.HandleFunc("POST /v1/runs/{id}/commands", func(w http.ResponseWriter, q *http.Request) {
			snap, ok := snapshot(w, q.PathValue("id"))
			if !ok {
				return
			}
			var cmd Command
			if readBody(w, q, &cmd) != nil || cmd.Source != "" || cmd.Reference != "" || cmd.Epoch < 1 || cmd.Revision < 1 || !one(cmd.Op, "decide", "message", "accept", "pause", "resume", "cancel") {
				deny(w)
				return
			}
			key := s.key(q.Header.Get("Idempotency-Key"))
			if _, err := en.store.receiptID(key); err != nil {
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
			if e != nil {
				conflict(w)
				return
			}
			respond(w, r.ID)
		})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if s == nil || s.Client == "orca" {
			deny(w)
			return
		}
		if q.Method == "GET" && q.URL.Path == "/v1/health" {
			reply(w, 200, object{"protocol": Protocol, "version": Version, "instance": en.c.Instance, "client": s.Client, "capabilities": s.caps(), "demo": en.c.StudioDemo})
			return
		}
		if q.Method == "POST" && s.Client != "studio" && q.URL.Path != "/v1/runs" {
			deny(w)
			return
		}
		if q.Method == "POST" && (!s.Control || !safeID.MatchString(q.Header.Get("Idempotency-Key"))) {
			deny(w)
			return
		}
		if !s.valid(q.Context(), en.c) {
			deny(w)
			return
		}
		m.ServeHTTP(w, q)
	})
}

func deliveryView(ctx context.Context, r *Run, q *http.Request) (object, error) {
	bad := errors.New("unverified or stale delivery")
	if verifyDelivery(ctx, r) != nil {
		return nil, bad
	}
	a := r.latest("@integration")
	if a == nil || a.Result.Hash == "" || len(a.Result.Files) == 0 {
		return nil, bad
	}
	// Render the bytes originally reviewed. Never accept a path from the client.
	b, err := os.ReadFile(a.Result.Patch)
	if err != nil || digest(b) != a.Result.Hash {
		return nil, bad
	}
	parts := bytes.Split(b, []byte("\ndiff --git "))
	if len(parts) != len(a.Result.Files) {
		return nil, bad
	}
	offset := 0
	if raw := q.URL.Query().Get("offset"); raw != "" {
		offset, err = strconv.Atoi(raw)
		if err != nil || offset < 0 || offset >= len(parts) {
			return nil, bad
		}
	}
	files := []object{}
	remaining := 2 << 20
	next := 0
	for i := offset; i < len(parts); i++ {
		part := parts[i]
		if i > 0 {
			part = append([]byte("diff --git "), part...)
		}
		binary := bytes.Contains(part, []byte("\nGIT binary patch\n"))
		omitted := len(part) > 512<<10
		if binary || omitted {
			part = nil
		}
		if len(part) > remaining || len(files) >= 100 {
			next = i
			break
		}
		remaining -= len(part)
		files = append(files, object{"path": a.Result.Files[i], "binary": binary, "diff": string(part), "omitted": omitted})
	}
	return object{"worktree": r.Delivery, "hash": a.Result.Hash, "revision": r.Revision, "epoch": r.Epoch, "files": files, "checks": r.Request.Checks, "next_offset": next}, nil
}
