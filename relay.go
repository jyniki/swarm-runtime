package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

func lockFile(ctx context.Context, p string) (func(), error) {
	f, e := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	for {
		e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if e == nil {
			return func() { f.Close() }, nil
		}
		if !errors.Is(e, syscall.EWOULDBLOCK) {
			f.Close()
			return nil, e
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(40 * time.Millisecond):
		}
	}
}
func countRequests(id string) int {
	b, e := os.ReadFile(filepath.Join(runDir(id), "requests"))
	if os.IsNotExist(e) {
		return 0
	}
	n, e := strconv.Atoi(string(b))
	if e != nil {
		return 1 << 30
	}
	return n
}
func reserve(ctx context.Context, id string, max, count int) error {
	unlock, e := lockFile(ctx, filepath.Join(runDir(id), "requests.lock"))
	if e != nil {
		return e
	}
	defer unlock()
	n := countRequests(id)
	if count <= 0 || n < 0 || count > max-n {
		return errors.New("model request budget exhausted")
	}
	return atomicFile(filepath.Join(runDir(id), "requests"), []byte(strconv.Itoa(n+count)))
}

type Relay struct {
	mu          sync.Mutex
	firstSend   time.Time
	rows        []Route
	addr, token string
	srv         *http.Server
}

func (p *Relay) close() { p.srv.Close() }
func (p *Relay) snapshot() []Route {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Route{}, p.rows...)
}
func gateway(c Config) error {
	u, e := url.Parse(c.Magpie)
	if e != nil || !one(u.Scheme, "http", "https") || u.User != nil || !one(u.Hostname(), "localhost", "127.0.0.1", "::1") || u.RawQuery != "" || u.Fragment != "" || c.Group == "" {
		return errors.New("Magpie must be a loopback upstream with a model or group")
	}
	return nil
}
func newRelay(ctx context.Context, c Config, r *Run, a *Attempt) (*Relay, error) {
	if e := gateway(c); e != nil {
		return nil, e
	}
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		return nil, e
	}
	p := &Relay{addr: "http://" + l.Addr().String() + "/v1", token: uid() + uid()}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	p.srv = &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Header.Get("Authorization") != "Bearer "+p.token {
			http.Error(w, "unauthorized", 401)
			return
		}
		if q.Method == "GET" && q.URL.Path == "/v1/models" {
			fmt.Fprintf(w, `{"object":"list","data":[{"id":%q,"object":"model"}]}`, c.Group)
			return
		}
		if q.Method != "POST" || q.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, q)
			return
		}
		body, e := io.ReadAll(http.MaxBytesReader(w, q.Body, 16<<20))
		var req struct {
			Model  string
			Effort string `json:"reasoning_effort"`
		}
		if e != nil || json.Unmarshal(body, &req) != nil || req.Model != c.Group {
			http.Error(w, "unapproved model", 400)
			return
		}
		if e = reserve(ctx, r.ID, c.MaxRequests, 1); e != nil {
			http.Error(w, "budget exhausted", 403)
			return
		}
		row := Route{PolicyFingerprint: policyFingerprint(c), Model: req.Model, Requested: req.Effort, Sent: "unknown", Target: "unknown", Served: "unknown"}
		// A client can finish its turn on [DONE] before the upstream sends
		// EOF. Publish metadata before forwarding the corresponding bytes.
		p.mu.Lock()
		index := len(p.rows)
		p.rows = append(p.rows, row)
		p.mu.Unlock()
		publish := func() {
			p.mu.Lock()
			p.rows[index] = row
			p.mu.Unlock()
		}
		up, e := http.NewRequestWithContext(ctx, "POST", strings.TrimSuffix(c.Magpie, "/")+"/chat/completions", bytes.NewReader(body))
		if e != nil {
			http.Error(w, "invalid gateway", 502)
			return
		}
		up.Header.Set("Content-Type", "application/json")
		up.Header.Set("User-Agent", "swarm/"+a.ID)
		if key := os.Getenv("SWARM_MAGPIE_KEY"); key != "" {
			up.Header.Set("Authorization", "Bearer "+key)
		}
		p.mu.Lock()
		if p.firstSend.IsZero() {
			p.firstSend = time.Now()
		}
		p.mu.Unlock()
		res, e := client.Do(up)
		if e != nil {
			http.Error(w, "gateway unreachable", 502)
			return
		}
		defer res.Body.Close()
		row.Status = res.StatusCode
		row.Request = res.Header.Get("X-Request-Id")
		publish()
		w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
		w.WriteHeader(res.StatusCode)
		if res.StatusCode != 200 {
			io.WriteString(w, `{"error":{"message":"Magpie rejected the request; check gateway health and route"}}`)
			return
		}
		rd := bufio.NewReader(res.Body)
		for {
			line, err := rd.ReadBytes('\n')
			if len(line) > 0 {
				var o struct {
					ID    string
					Model string
					Usage struct {
						Tokens int `json:"total_tokens"`
					}
				}
				if json.Unmarshal(bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:"))), &o) == nil {
					before := row
					if o.ID != "" {
						row.Response = o.ID
					}
					if o.Model != "" && o.Model != c.Group {
						row.Served = o.Model
					}
					if o.Usage.Tokens > 0 {
						row.Tokens = o.Usage.Tokens
					}
					if row != before {
						publish()
					}
				}
				if _, e = w.Write(line); e != nil {
					return
				}
				w.(http.Flusher).Flush()
			}
			if err != nil {
				return
			}
		}
	})}
	go p.srv.Serve(l)
	return p, nil
}
