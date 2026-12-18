package main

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
		defer en.mu.Unlock()
		reply(w, 200, map[string]any{"version": Version, "workers": len(en.live), "running": !en.stop})
	})
	m.HandleFunc("POST /v1/runs", func(w http.ResponseWriter, q *http.Request) {
		var req Request
		if e := readBody(w, q, &req); e != nil {
			reject(w, e)
			return
		}
		if strings.HasPrefix(q.Header.Get("Idempotency-Key"), "session:") {
			reject(w, errors.New("reserved key prefix"))
			return
		}
		r, e := en.create(q.Context(), req, q.Header.Get("Idempotency-Key"))
		if e != nil {
			reject(w, e)
			return
		}
		reply(w, 200, r)
	})
	m.HandleFunc("GET /v1/runs", func(w http.ResponseWriter, q *http.Request) {
		rows, e := en.store.db.Query(`SELECT id,state,updated,json_extract(CAST(body AS TEXT),'$.request.project'),json_extract(CAST(body AS TEXT),'$.request.goal') FROM runs WHERE ( ?='' OR id IN (SELECT run FROM links WHERE source=? AND ref=?)) ORDER BY updated DESC LIMIT 500`, q.URL.Query().Get("source"), q.URL.Query().Get("source"), q.URL.Query().Get("ref"))
		if e != nil {
			reject(w, e)
			return
		}
		defer rows.Close()
		list := []map[string]string{}
		for rows.Next() {
			var id, state, ts, project, goal string
			if e = rows.Scan(&id, &state, &ts, &project, &goal); e != nil {
				reject(w, e)
				return
			}
			list = append(list, map[string]string{"id": id, "state": state, "updated": ts, "project": project, "goal": goal})
		}
		reply(w, 200, list)
	})
	m.HandleFunc("GET /v1/runs/{id}", func(w http.ResponseWriter, q *http.Request) {
		r, e := en.store.get(q.PathValue("id"))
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
		if strings.HasPrefix(q.Header.Get("Idempotency-Key"), "session:") {
			reject(w, errors.New("reserved key prefix"))
			return
		}
		r, e := en.command(q.PathValue("id"), cmd, q.Header.Get("Idempotency-Key"))
		if e != nil {
			reject(w, e)
			return
		}
		reply(w, 200, r)
	})
	m.HandleFunc("GET /v1/runs/{id}/events", en.stream)
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Header.Get("Origin") != "" || token == "" || subtle.ConstantTimeCompare([]byte(q.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "unauthorized", 401)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		m.ServeHTTP(w, q)
	})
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

func (en *Engine) stream(w http.ResponseWriter, q *http.Request) {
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
	if !strings.HasPrefix(address(), "127.0.0.1:") {
		return nil, errors.New("use a loopback address or SSH tunnel")
	}
	token, e := os.ReadFile(tokenFile())
	if e != nil {
		return nil, e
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
