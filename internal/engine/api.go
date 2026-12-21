package engine

import (
	"context"
	"crypto/subtle"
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
)

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func reject(w http.ResponseWriter, err error) { reply(w, 409, map[string]string{"error": err.Error()}) }
func (en *Engine) api(token string) http.Handler {
	m := http.NewServeMux()
	if en.c.DemoSessions {
		m.HandleFunc("POST /v1/demo/session", func(w http.ResponseWriter, q *http.Request) {
			var s SessionRequest
			if e := readBody(w, q, &s); e != nil {
				reject(w, e)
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
		reply(w, 200, map[string]any{"version": Version, "workers": workers, "running": running, "protocol": Protocol, "instance": instanceFor(token), "capabilities": adminCaps, "coordinator": en.coordinator})
	})
	m.HandleFunc("POST /v1/runs", func(w http.ResponseWriter, q *http.Request) {
		var req Request
		if e := readBody(w, q, &req); e != nil {
			reject(w, e)
			return
		}
		if strings.HasPrefix(q.Header.Get("Idempotency-Key"), "session:") || strings.HasPrefix(q.Header.Get("Idempotency-Key"), "scoped:") {
			reject(w, errors.New("reserved key prefix"))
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
		id, err := en.store.latestOrca(q.PathValue("ref"))
		if err != nil || id == "" {
			reply(w, 404, object{"error": "unbound"})
			return
		}
		reply(w, 200, object{"id": id})
	})
	m.HandleFunc("GET /v1/runs", func(w http.ResponseWriter, q *http.Request) {
		list, e := en.store.listRuns(q.URL.Query().Get("source"), q.URL.Query().Get("ref"))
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
		reply(w, 200, r)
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
			reject(w, e)
			return
		}
		if strings.HasPrefix(q.Header.Get("Idempotency-Key"), "session:") || strings.HasPrefix(q.Header.Get("Idempotency-Key"), "scoped:") {
			reject(w, errors.New("reserved key prefix"))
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
			reply(w, 400, object{"error": "invalid operation ID"})
			return
		}
		rec, err := en.store.receipt(key)
		if err != nil {
			reply(w, 404, object{"error": "receipt not confirmed"})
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
		auth := q.Header.Get("Authorization")
		admin := token != "" && subtle.ConstantTimeCompare([]byte(auth), []byte("Bearer "+token)) == 1
		var scoped http.Handler
		if strings.HasPrefix(auth, "Bearer ") {
			d := digest([]byte(strings.TrimPrefix(auth, "Bearer ")))
			for id, h := range clients {
				if subtle.ConstantTimeCompare([]byte(d), []byte(id)) == 1 {
					scoped = h
				}
			}
		}
		if len(q.Header.Values("Origin")) != 0 || len(q.Header.Values("Authorization")) != 1 || (!admin && scoped == nil) {
			reply(w, 401, object{"error": "unauthorized"})
			return
		}
		if len(q.Header.Values("X-Swarm-Protocol")) != 1 || q.Header.Get("X-Swarm-Protocol") != Protocol || len(q.Header.Values("X-Swarm-Instance")) != 1 || q.Header.Get("X-Swarm-Instance") != instanceFor(token) {
			reply(w, 409, object{"error": "protocol or instance mismatch", "expected": Protocol, "actual": trim(q.Header.Get("X-Swarm-Protocol"), 40)})
			return
		}
		if q.Method == "POST" && len(q.Header.Values("Idempotency-Key")) > 1 {
			reject(w, errors.New("ambiguous key"))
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

func setProtocol(q *http.Request, id string) {
	q.Header.Set("X-Swarm-Protocol", Protocol)
	q.Header.Set("X-Swarm-Instance", id)
}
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
		reply(w, http.StatusBadRequest, object{"error": err.Error()})
		return
	}
	if _, e := en.store.get(id); e != nil {
		reject(w, e)
		return
	}
	if err := en.store.checkCursor(id, seq); err != nil {
		reject(w, err)
		return
	}
	live := strings.Contains(q.Header.Get("Accept"), "text/event-stream")
	tick := time.NewTicker(700 * time.Millisecond)
	defer tick.Stop()
	last := time.Now()
	for {
		ev, e := en.store.events(id, seq)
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
	secret := strings.TrimSpace(string(token))
	instance := instanceFor(secret)
	health, err := requestLocal(ctx, "health", nil, "", secret)
	if err != nil {
		return nil, err
	}
	var h struct {
		Protocol, Instance string
		Capabilities       []string
	}
	if json.Unmarshal(health, &h) != nil || h.Protocol != Protocol || h.Instance != instance || !one("admin", h.Capabilities...) {
		return nil, errors.New("runtime contract or instance mismatch")
	}
	if route == "health" {
		return health, nil
	}
	return requestLocal(ctx, route, payload, key, secret)
}
func requestLocal(ctx context.Context, route string, payload any, key, token string) ([]byte, error) {
	if !strings.HasPrefix(address(), "127.0.0.1:") {
		return nil, errors.New("use a loopback address or SSH tunnel")
	}

	method := "GET"
	var rd io.Reader
	if payload != nil {
		method = "POST"
		rd = strings.NewReader(string(jsonBytes(payload)))
	}
	req, e := http.NewRequestWithContext(ctx, method, "http://"+address()+"/v1/"+route, rd)
	if e != nil {
		return nil, e
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	setProtocol(req, instanceFor(token))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	client := http.Client{Timeout: 35 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		return nil, e
	}
	defer resp.Body.Close()
	b, e := io.ReadAll(resp.Body)
	if e != nil {
		return nil, e
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, trim(string(b), 500))
	}
	return b, nil
}
