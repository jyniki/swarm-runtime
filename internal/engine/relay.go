package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jyniki/swarm-runtime/internal/routing"
	"github.com/jyniki/swarm-runtime/pkg/adapter"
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
	admission   sync.Mutex
	mu          sync.Mutex
	firstSend   time.Time
	rows        []Route
	addr, token string
	srv         *http.Server
}

func (p *Relay) admit(ctx context.Context, id string, max int, row Route) (int, int) {
	p.admission.Lock()
	defer p.admission.Unlock()
	p.mu.Lock()
	index := len(p.rows)
	blocked := index > 0 && (p.rows[index-1].Status != http.StatusOK || p.rows[index-1].Failure != "")
	p.mu.Unlock()
	if blocked {
		return -1, http.StatusConflict
	}
	// Reserve both classification and generation before any upstream I/O.
	// Without an explicit classifier receipt, conservatively retain both.
	if reserve(ctx, id, max, 2) != nil {
		return -1, http.StatusForbidden
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.rows = append(p.rows, row)
	if p.firstSend.IsZero() {
		p.firstSend = time.Now()
	}
	return index, 0
}

func (p *Relay) close() { p.srv.Close() }
func (p *Relay) snapshot() []Route {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Route{}, p.rows...)
}

// Each attempt owns exactly one Agent turn. Tool rounds on the same relay
// retain the turn id; a new prompt gets a new relay and a fresh classification.
func relayBody(raw []byte, group string) ([]byte, string, error) {
	var body map[string]json.RawMessage
	if json.Unmarshal(raw, &body) != nil || body == nil {
		return nil, "", errors.New("invalid payload")
	}
	var model, effort string
	if json.Unmarshal(body["model"], &model) != nil || model != group {
		return nil, "", errors.New("unexpected model")
	}
	if v, ok := body["reasoning_effort"]; ok {
		if json.Unmarshal(v, &effort) != nil {
			return nil, "", errors.New("invalid effort")
		}

	}
	if v, ok := body["reasoning"]; ok {
		var reasoning map[string]json.RawMessage
		if json.Unmarshal(v, &reasoning) != nil {
			return nil, "", errors.New("invalid reasoning")
		}
		if field, ok := reasoning["effort"]; ok {
			if effort != "" || json.Unmarshal(field, &effort) != nil {
				return nil, "", errors.New("ambiguous effort")
			}

		}
	}
	// Magpie's group-level effort=auto only classifies turns when the
	// native agent requests reasoning. Neither omission nor the literal
	// value "auto" opts in. Forward that request; do not pick a level here.
	if !one(effort, "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent") {
		return nil, "", errors.New("effort override not permitted")
	}
	return jsonBytes(body), known(effort), nil
}

func gatewayFailure(res *http.Response, group string) string {
	if res.StatusCode != http.StatusOK {
		return rejectedFailure(res.StatusCode, res.Body, group)
	}
	values := res.Header.Values("X-Magpie-Classifier-Status")
	if len(values) == 0 {
		return "classification_unverified"
	}
	if len(values) != 1 || !one(strings.ToLower(strings.TrimSpace(values[0])), "ok", "success", "succeeded") {
		return "classification failed"
	}
	return ""
}

func newRelay(ctx context.Context, c Config, r *Run, a *Attempt) (*Relay, error) {
	policy, err := checkRoutes(ctx, c)
	if err != nil {
		return nil, err
	}
	if r.ModelPolicy == "" || policy.Fingerprint != r.ModelPolicy {
		return nil, errors.New("Magpie policy changed; execution paused")
	}
	return serveRelay(ctx, c, r, a)
}
func serveRelay(ctx context.Context, c Config, r *Run, a *Attempt) (*Relay, error) {
	registry, err := c.registry()
	if err != nil {
		return nil, err
	}
	group, path, kind, model := c.WorkerGroup, "/v1/chat/completions", "worker", routing.WorkerModel
	if one(a.Kind, "plan", "review", "selection", "handoff") {
		group, path, kind, model = c.ControllerGroup, "/v1/responses", "controller", routing.ControllerModel
	}
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		return nil, e
	}
	p := &Relay{addr: "http://" + l.Addr().String() + "/v1", token: uid() + uid()}

	p.srv = &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Header.Get("Authorization") != "Bearer "+p.token {
			http.Error(w, "unauthorized", 401)
			return
		}
		if q.Method == "GET" && q.URL.Path == "/v1/models" {
			fmt.Fprintf(w, `{"object":"list","data":[{"id":%q,"object":"model"}]}`, group)
			return
		}
		if q.Method != "POST" || q.URL.Path != path {
			http.NotFound(w, q)
			return
		}
		body, e := io.ReadAll(http.MaxBytesReader(w, q.Body, 16<<20))
		if e != nil {
			http.Error(w, "invalid payload", 400)
			return
		}
		body, requested, e := relayBody(body, group)
		if e != nil {
			http.Error(w, e.Error(), 400)
			return
		}
		row := Route{Kind: kind, Turn: 1, PolicyFingerprint: r.ModelPolicy, Model: group, Requested: requested, Sent: "unknown", Effective: "unknown", Target: "unknown", Served: "unknown", Routed: "unknown"}
		if err := gatewayDispatchAllowed(); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		index, status := p.admit(ctx, r.ID, c.MaxRequests, row)
		if status == http.StatusConflict {
			http.Error(w, "previous generation unresolved or failed", status)
			return
		}
		if status != 0 {
			http.Error(w, "budget exhausted", status)
			return
		}
		// A client can finish its turn on [DONE] before the upstream sends
		// EOF. Publish metadata before forwarding the corresponding bytes.
		publish := func() {
			p.mu.Lock()
			p.rows[index] = row
			p.mu.Unlock()
		}
		res, e := registry.provider.Generate(ctx, adapter.ProviderRequest{Group: group, Payload: body, Session: a.ID, Accept: q.Header.Get("Accept")})
		if e != nil {
			row.Failure = "gateway unavailable"
			publish()
			http.Error(w, "gateway unreachable", 502)
			return
		}
		defer res.Body.Close()
		row.Status = res.StatusCode
		row.Request = res.Header.Get("X-Request-Id")
		if v := res.Header.Get("X-Magpie-Model"); v != "" {
			row.Routed = v
			if !sameModel(model, v) {
				row.Failure = "unexpected Magpie model"
				publish()
				http.Error(w, row.Failure, 502)
				return
			}
		}
		row.Target = observedEffort(res.Header.Get("X-Magpie-Classifier-Effort"))
		row.Sent = observedEffort(res.Header.Get("X-Magpie-Sent-Effort"))
		row.Effective = observedEffort(res.Header.Get("X-Magpie-Effective-Effort"))
		if row.Failure = gatewayFailure(res, row.Model); row.Failure != "" {
			publish()
			if res.StatusCode == http.StatusOK {
				http.Error(w, row.Failure, http.StatusBadGateway)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(res.StatusCode)
			io.WriteString(w, `{"error":{"message":"Magpie rejected the request; check gateway health and route"}}`)
			return
		}
		row.Failure = "response_truncated"
		publish()
		w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
		w.WriteHeader(res.StatusCode)
		relayResponse(w, res, &row, model, publish)
	})}
	go p.srv.Serve(l)
	return p, nil
}
