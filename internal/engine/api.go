package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jyniki/swarm-runtime/internal/auth"
	"github.com/jyniki/swarm-runtime/internal/lifecycle"
	"github.com/jyniki/swarm-runtime/pkg/client"
	"github.com/jyniki/swarm-runtime/pkg/protocol"
)

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func reject(w http.ResponseWriter, err error) {
	if errors.Is(err, errProviders) {
		problem(w, protocol.CodeUnavailable)
		return
	}
	if errors.Is(err, lifecycle.ErrUnsupportedGoalCommand) {
		reply(w, http.StatusBadRequest, protocol.Error{Code: protocol.CodeBadRequest, Message: lifecycle.ErrUnsupportedGoalCommand.Error()})
		return
	}
	problem(w, protocol.ClassifyError(err))
}

var publicErrors = map[string]string{
	protocol.CodeBadRequest:          "invalid request, key or cursor",
	protocol.CodeUnauthorized:        "unauthorized",
	protocol.CodeContractMismatch:    "runtime protocol mismatch",
	protocol.CodeInstanceMismatch:    "runtime instance mismatch",
	protocol.CodeNotFound:            "resource not found",
	protocol.CodeConflict:            "state or request conflict",
	protocol.CodeAuthorizationDenied: "project or action unavailable",
	protocol.CodeStaleRevision:       "stale revision or epoch",
	protocol.CodeUnknownReceipt:      "receipt not confirmed",
	protocol.CodeProjectIdentity:     "project identity changed",
	protocol.CodeBudgetExhausted:     "request or goal budget exhausted",
	protocol.CodeDeliveryUnverified:  "delivery could not be verified",
	protocol.CodeUnavailable:         "runtime unavailable",
	protocol.CodeInternal:            "runtime request failed",
}

func problem(w http.ResponseWriter, code string) {
	if _, ok := publicErrors[code]; !ok {
		code = protocol.CodeInternal
	}
	reply(w, problemStatus(code), protocol.Error{Code: code, Message: publicErrors[code]})
}

func problemStatus(code string) int {
	status := http.StatusConflict
	switch code {
	case protocol.CodeBadRequest:
		status = http.StatusBadRequest
	case protocol.CodeUnauthorized:
		status = http.StatusUnauthorized
	case protocol.CodeAuthorizationDenied:
		status = http.StatusForbidden
	case protocol.CodeUnavailable:
		status = http.StatusServiceUnavailable
	case protocol.CodeNotFound, protocol.CodeUnknownReceipt:
		status = http.StatusNotFound
	case protocol.CodeBudgetExhausted:
		status = http.StatusTooManyRequests
	}
	return status
}
func (en *Engine) api(token string) http.Handler {
	m := http.NewServeMux()
	if en.c.DemoSessions {
		m.HandleFunc("POST /v1/demo/session", func(w http.ResponseWriter, q *http.Request) {
			var s SessionRequest
			if e := readBody(w, q, &s); e != nil {
				problem(w, protocol.CodeBadRequest)
				return
			}
			v, e := en.session(q.Context(), s)
			if e != nil {
				reject(w, e)
				return
			}
			reply(w, 200, v)
		})
	}
	m.HandleFunc("GET /v1/health", func(w http.ResponseWriter, q *http.Request) {
		en.mu.Lock()
		workers, running := len(en.live), !en.stop
		en.mu.Unlock()
		reply(w, 200, map[string]any{"version": Version, "workers": workers, "running": running, "protocol": Protocol, "instance": auth.Instance(token), "capabilities": adminCaps, "routing_policy": en.c.Providers.Policy(), "adapters": en.c.bindings(), "coordinator": en.coordinator})
	})
	m.HandleFunc("POST /v1/runs", func(w http.ResponseWriter, q *http.Request) {
		var req Request
		if e := readBody(w, q, &req); e != nil {
			problem(w, protocol.CodeBadRequest)
			return
		}
		if strings.HasPrefix(q.Header.Get("Idempotency-Key"), "session:") || strings.HasPrefix(q.Header.Get("Idempotency-Key"), "scoped:") {
			problem(w, protocol.CodeBadRequest)
			return
		}
		if req.Commander != "manual" && req.Policy == nil {
			req.Policy = &GoalPolicy{}
		}
		r, e := en.create(q.Context(), req, q.Header.Get("Idempotency-Key"))
		if e != nil {
			reject(w, e)
			return
		}
		reply(w, 200, r)
	})
	m.HandleFunc("GET /v1/orca/{ref}", func(w http.ResponseWriter, q *http.Request) {
		id, err := en.store.db.LatestOrca(q.PathValue("ref"))
		if err != nil {
			problem(w, protocol.CodeUnavailable)
			return
		}
		reply(w, 200, object{"bound": id != "", "id": id})
	})
	m.HandleFunc("GET /v1/runs", func(w http.ResponseWriter, q *http.Request) {
		list, e := en.store.db.ListRuns(q.URL.Query().Get("source"), q.URL.Query().Get("ref"))
		if e != nil {
			reject(w, e)
			return
		}
		reply(w, 200, list)
	})
	m.HandleFunc("GET /v1/runs/{id}", func(w http.ResponseWriter, q *http.Request) {
		r, e := en.store.snapshot(q.PathValue("id"))
		if e != nil {
			reject(w, e)
			return
		}
		r.Requests = countRequests(r.ID)
		view := struct {
			runSnapshot
			BlockingAttempt string `json:"blocking_attempt,omitempty"`
			ModelFailure    string `json:"model_failure,omitempty"`
		}{runSnapshot: r}
		if a := r.blockingAttempt(); a != nil {
			view.BlockingAttempt, view.ModelFailure = a.ID, a.modelFailure()
		}
		reply(w, 200, view)
	})
	m.HandleFunc("GET /v1/runs/{id}/artifacts", func(w http.ResponseWriter, q *http.Request) {
		r, e := en.store.get(q.PathValue("id"))
		if e != nil {
			reject(w, e)
			return
		}
		reply(w, 200, map[string]any{"worktree": r.Delivery, "summary": r.Summary, "attempts": r.Attempts})
	})
	m.HandleFunc("POST /v1/runs/{id}/commands", func(w http.ResponseWriter, q *http.Request) {
		var cmd Command
		if e := readBody(w, q, &cmd); e != nil {
			problem(w, protocol.CodeBadRequest)
			return
		}
		if strings.HasPrefix(q.Header.Get("Idempotency-Key"), "session:") || strings.HasPrefix(q.Header.Get("Idempotency-Key"), "scoped:") {
			problem(w, protocol.CodeBadRequest)
			return
		}
		r, e := en.commandContext(q.Context(), q.PathValue("id"), cmd, q.Header.Get("Idempotency-Key"))
		if e != nil {
			reject(w, e)
			return
		}
		reply(w, 200, r)
	})
	m.HandleFunc("GET /v1/runs/{id}/events", en.stream)
	m.HandleFunc("GET /v1/runs/{id}/turns", en.turnsPage)
	m.HandleFunc("GET /v1/receipts/{key}", func(w http.ResponseWriter, q *http.Request) {
		key := q.PathValue("key")
		if !safeID.MatchString(key) {
			problem(w, protocol.CodeBadRequest)
			return
		}
		rec, err := en.store.db.Receipt(key)
		if err != nil {
			problem(w, protocol.CodeUnknownReceipt)
			return
		}
		reply(w, 200, rec)
	})
	scopes := map[string][]*Grant{}
	for i := range en.c.Grants {
		g := &en.c.Grants[i]
		if g.Client != "orca" {
			scopes[g.Digest] = append(scopes[g.Digest], g)
		}
	}
	clients := map[string]http.Handler{}
	for d, grants := range scopes {
		clients[d] = en.clientAPI(grants)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		scoped, ok := auth.Authenticate(q.Header, token, clients)
		if !ok {
			problem(w, protocol.CodeUnauthorized)
			return
		}
		if code := auth.Mismatch(q.Header, auth.Instance(token)); code != "" {
			problem(w, code)
			return
		}
		if q.Method == "POST" && len(q.Header.Values("Idempotency-Key")) > 1 {
			problem(w, protocol.CodeBadRequest)
			return
		}
		if scoped != nil {
			scoped.ServeHTTP(w, q)
			return
		}
		m.ServeHTTP(w, q)
	})
}

var adminCaps = []string{"runs", "events", "commands", "submit", "delivery", "turns", "admin"}

func readBody(w http.ResponseWriter, q *http.Request, x any) error {
	b, e := io.ReadAll(http.MaxBytesReader(w, q.Body, MaxPayload))
	if e != nil {
		return e
	}
	return decode(b, x)
}
func parseCursor(raw string) (int64, error) {
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || raw[0] == '+' || raw[0] == '-' {
		return 0, errors.New("invalid event cursor")
	}
	return n, nil
}

func eventCursor(q *http.Request) (int64, error) {
	// EventSource reconnects with Last-Event-ID and the original query URL.
	values := q.Header.Values("Last-Event-ID")
	if len(values) == 0 {
		query, err := url.ParseQuery(q.URL.RawQuery)
		if err != nil {
			return 0, errors.New("invalid event query")
		}
		values = query["after"]
	}
	switch len(values) {
	case 0:
		return 0, nil
	case 1:
		return parseCursor(values[0])
	default:
		return 0, errors.New("ambiguous event cursor")
	}
}

func (en *Engine) stream(w http.ResponseWriter, q *http.Request) { en.eventsPage(w, q, nil) }
func (en *Engine) eventsPage(w http.ResponseWriter, q *http.Request, scoped *Grant) {
	id := q.PathValue("id")
	seq, err := eventCursor(q)
	if err != nil {
		problem(w, protocol.CodeBadRequest)
		return
	}
	if _, e := en.store.get(id); e != nil {
		reject(w, e)
		return
	}
	if err := en.store.db.CheckCursor(id, seq); err != nil {
		problem(w, protocol.CodeConflict)
		return
	}
	live := strings.Contains(q.Header.Get("Accept"), "text/event-stream")
	tick := time.NewTicker(700 * time.Millisecond)
	defer tick.Stop()
	last := time.Now()
	for {
		ev, e := en.store.db.Events(id, seq)
		if e != nil {
			return
		}
		if scoped != nil {
			if len(ev) > 0 && !scoped.valid(q.Context(), en.c) {
				return
			}
			for i := range ev {
				ev[i].Data = nil
			}
		}
		if !live {
			reply(w, 200, ev)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, v := range ev {
			if _, e = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", v.Seq, v.Type, jsonBytes(v)); e != nil {
				return
			}
			seq = v.Seq
		}
		if time.Since(last) > 10*time.Second {
			fmt.Fprint(w, ": keep-alive\n\n")
			last = time.Now()
		}
		w.(http.Flusher).Flush()
		select {
		case <-q.Context().Done():
			return
		case <-tick.C:
		}
	}
}
func tokenFile() string { return filepath.Join(home(), "api.token") }
func address() string {
	if x := os.Getenv("SWARM_ADDR"); x != "" {
		return x
	}
	return "127.0.0.1:8741"
}
func call(ctx context.Context, route string, payload any, key string) ([]byte, error) {
	token, err := os.ReadFile(tokenFile())
	if err != nil {
		return nil, err
	}
	c, err := client.NewAdmin(address(), string(token))
	if err != nil {
		return nil, err
	}
	return c.Call(ctx, route, payload, key)
}
