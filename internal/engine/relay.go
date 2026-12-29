package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jyniki/swarm-runtime/internal/modelkit"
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
	if e != nil || n < 0 {
		return math.MaxInt
	}
	return n
}
func requestCeiling(limit int) int {
	if limit == 0 {
		return math.MaxInt
	}
	return limit
}

func goalRequestLimit(g *GoalState, configured int) int {
	if g.PriorRequests < 0 {
		return -1
	}
	if g.Budget.MaxRequests == 0 {
		return configured
	}
	if g.Budget.MaxRequests <= g.PriorRequests {
		return -1
	}
	return min(requestCeiling(configured), g.Budget.MaxRequests-g.PriorRequests)
}

func reserve(ctx context.Context, id string, max, count int) error {
	return reserveWithQuota(ctx, id, max, count, nil)
}

type workerQuota struct {
	exhausted atomic.Bool
	peer      *workerChannel
}

func (q *workerQuota) stop() {
	if q != nil && q.exhausted.CompareAndSwap(false, true) && q.peer != nil {
		q.peer.stop()
	}
}

func (q *workerQuota) stopped() bool { return q != nil && q.exhausted.Load() }

var errRequestLimit = errors.New("model request budget exhausted")
var errWorkerQuota = errors.New("worker quota exhausted")

func reserveWithQuota(ctx context.Context, id string, max, count int, quota *workerQuota) error {
	unlock, e := lockFile(ctx, filepath.Join(runDir(id), "requests.lock"))
	if e != nil {
		return e
	}
	defer unlock()
	if quota.stopped() {
		return errWorkerQuota
	}
	n := countRequests(id)
	if count <= 0 || max < 0 || count > requestCeiling(max)-n {
		return errRequestLimit
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if quota != nil && quota.peer != nil {
		if err := quota.peer.allow(ctx); err != nil {
			return err
		}
	}
	return atomicFile(filepath.Join(runDir(id), "requests"), []byte(strconv.Itoa(n+count)))
}

type Relay struct {
	quota       *workerQuota
	workerCtx   context.Context
	stopWorker  context.CancelFunc
	workerErr   error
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
	if err := reserveWithQuota(ctx, id, max, 1, p.quota); err != nil {
		p.finishWorker(err)
		if errors.Is(err, errWorkerQuota) {
			return -1, http.StatusConflict
		}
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

func (p *Relay) finishWorker(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopWorker != nil && p.workerErr == nil {
		p.workerErr = err
		time.AfterFunc(time.Second, p.stopWorker)
	}
}

func (p *Relay) close() {
	if p.stopWorker != nil {
		p.stopWorker()
	}
	p.srv.Close()
}
func (p *Relay) snapshot() []Route {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Route{}, p.rows...)
}

func (p *Relay) workerOutcome(err error) ([]Route, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.workerErr != nil {
		err = p.workerErr
	}
	return append([]Route{}, p.rows...), err
}

// Each attempt owns exactly one Agent turn. Tool rounds on the same relay
// retain the turn id; a new prompt gets a new relay and a fresh classification.
func relayBody(raw []byte, expectedModel, protocol string) ([]byte, string, error) {
	var body map[string]json.RawMessage
	if json.Unmarshal(raw, &body) != nil || body == nil {
		return nil, "", errors.New("invalid payload")
	}
	var model, effort string
	if json.Unmarshal(body["model"], &model) != nil || model != expectedModel {
		return nil, "", errors.New("unexpected model")
	}
	if v, ok := body["reasoning_effort"]; ok {
		if json.Unmarshal(v, &effort) != nil {
			return nil, "", errors.New("invalid effort")
		}

	}
	fieldName := "reasoning"
	if protocol == "messages" {
		fieldName = "output_config"
		if body["reasoning"] != nil || body["reasoning_effort"] != nil {
			return nil, "", errors.New("unexpected effort field")
		}
	}
	if v, ok := body[fieldName]; ok {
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
	if effort != "" && !one(effort, "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent") {
		return nil, "", errors.New("effort override not permitted")
	}
	return jsonBytes(body), known(effort), nil
}

func newRelay(ctx context.Context, c Config, r *Run, a *Attempt) (*Relay, error) {
	if c.workerQuota != nil && c.workerQuota.peer != nil && c.workerQuota.peer.policy != "" {
		if a.Kind != "worker" || c.workerQuota.peer.policy != r.ModelPolicy {
			return nil, errWorkerChannel
		}
		return serveRelay(ctx, c, r, a)
	}
	policy, err := checkRoutes(ctx, c)
	if err != nil {
		return nil, err
	}
	if r.ModelPolicy == "" || policy.Fingerprint != r.ModelPolicy {
		return nil, errors.New("Provider policy changed; execution paused")
	}
	return serveRelay(ctx, c, r, a)
}
func serveRelay(ctx context.Context, c Config, r *Run, a *Attempt) (*Relay, error) {
	p, err := relayHandler(ctx, c, r, a)
	if err != nil {
		return nil, err
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		p.close()
		return nil, err
	}
	p.addr = "http://" + l.Addr().String() + "/v1"
	go p.srv.Serve(l)
	return p, nil
}

func relayHandler(ctx context.Context, c Config, r *Run, a *Attempt) (*Relay, error) {
	registry, err := c.registry()
	if err != nil {
		return nil, err
	}
	policy := c.Providers.Policy()
	binding, kind := policy.Worker, "worker"
	if one(a.Kind, "plan", "review", "selection", "handoff") {
		binding, kind = policy.Controller, "controller"
	}
	path, model := "/v1/"+binding.Protocol, binding.Model
	assessment := assessAttempt(r, a, kind)
	p := &Relay{token: uid() + uid(), quota: c.workerQuota}

	if kind == "worker" {
		p.workerCtx, p.stopWorker = context.WithCancel(ctx)
	}
	p.srv = &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if !relayAuthorized(q, binding.Protocol, p.token) {
			http.Error(w, "unauthorized", 401)
			return
		}
		if q.Method == "GET" && q.URL.Path == "/v1/models" {
			fmt.Fprintf(w, `{"object":"list","data":[{"id":%q,"object":"model"}]}`, model)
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
		if kind == "worker" && binding.Protocol != "chat/completions" {
			body, e = normalizeJcode(body, model, binding.Protocol)
			if e != nil {
				http.Error(w, "invalid worker model", 400)
				return
			}
		}
		body, requested, e := relayBody(body, model, binding.Protocol)
		if e != nil {
			http.Error(w, e.Error(), 400)
			return
		}
		if p.quota != nil && p.quota.peer != nil && p.quota.peer.policy != "" {
			p.quota.peer.generate(p, w, q, body)
			return
		}
		initial, _ := modelkit.Observation{}.Resolve("unknown", "unknown", 0, nil)
		row := Route{Evidence: initial, Kind: kind, Turn: 1, PolicyFingerprint: r.ModelPolicy, Model: model, Agent: binding.Agent, Provider: binding.Provider, Protocol: binding.Protocol, Requested: requested, Sent: "unknown", Effective: "unknown", Target: assessment.Target, Reason: assessment.Reason, Served: "unknown", Routed: "unknown"}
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
			if row.Failure == "quota_exhausted" {
				p.quota.stop()
			}
			p.mu.Lock()
			p.rows[index] = row
			p.mu.Unlock()
			if row.Failure == "quota_exhausted" {
				p.finishWorker(errWorkerQuota)
			}
		}
		sub, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(q.Context(), cancel)
		defer stop()
		defer cancel()
		res, d, err := registry.provider.Generate(sub, adapter.ProviderRequest{Model: model, Agent: binding.Agent, Payload: body, Target: assessment.Target, Reason: assessment.Reason, Session: a.ID, Accept: q.Header.Get("Accept")})
		row.recordDecision(d, res, err)
		if err != nil {
			publish()
			http.Error(w, row.Failure, http.StatusBadGateway)
			return
		}
		defer res.Body.Close()
		if row.Failure != "" {
			publish()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(res.StatusCode)
			io.WriteString(w, `{"error":{"message":"Provider rejected the request"}}`)
			return
		}
		row.Failure = "response_truncated"
		publish()
		relayResponse(w, res, &row, model, publish)
	})}
	return p, nil
}
