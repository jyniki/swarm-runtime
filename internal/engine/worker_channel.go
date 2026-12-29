package engine

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/jyniki/swarm-runtime/internal/recovery"
	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

const workerChannelVersion = "worker/4"

var errWorkerChannel = errors.New("worker grant unavailable")
var errMissingWorkerReceipt = errors.New("worker channel ended before receipt")

type workerChannel struct {
	mu     sync.Mutex
	in     *bufio.Reader
	out    io.Writer
	pin    string
	policy string
	seq    int
	closed error
}

func newWorkerChannel(in io.Reader, out io.Writer, pin string) *workerChannel {
	return &workerChannel{in: bufio.NewReader(in), out: out, pin: pin}
}

func (p *workerChannel) allow(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed != nil {
		return p.closed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	p.seq++
	stamp := fmt.Sprintf(" %s %d\n", p.pin, p.seq)
	p.closed = errWorkerChannel
	if _, err := io.WriteString(p.out, "grant"+stamp); err != nil {
		return p.closed
	}
	response := make(chan string, 1)
	go func() {
		line, err := p.in.ReadSlice('\n')
		if err != nil {
			response <- ""
			return
		}
		response <- string(line)
	}()
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	case line := <-response:
		switch line {
		case "allow" + stamp:
			p.closed = ctx.Err()
		case "stop" + stamp:
			p.closed = errWorkerQuota
		case "budget" + stamp:
			p.closed = errRequestLimit
		}
	}
	return p.closed
}

func (p *workerChannel) stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = errWorkerQuota
	fmt.Fprintf(p.out, "quota %s %d\n", p.pin, p.seq)
}

func serveWorkerChannel(ctx context.Context, c Config, in io.Reader, out io.Writer) error {
	reader := bufio.NewReaderSize(in, MaxPayload+1)
	line, err := reader.ReadSlice('\n')
	if err != nil {
		return errWorkerChannel
	}
	raw := append([]byte(nil), line[:len(line)-1]...)
	var job dispatch
	if decode(raw, &job) != nil || job.Protocol != Protocol || job.Instance != c.Instance || job.Version != Version || len(job.ModelPolicy) != 64 || !hashRE.MatchString(job.ModelPolicy) || !one(job.Task.Action, "", "jcode") {
		return errWorkerChannel
	}
	if !adapter.ValidBinding(adapter.Jcode, job.WorkerModel, job.WorkerProtocol) || !one(job.ModelAccess, "coordinator", "direct") {
		return errWorkerChannel
	}
	peer := newWorkerChannel(reader, out, digest(raw))
	if job.ModelAccess == "coordinator" {
		peer.policy = job.ModelPolicy
		c.Providers = adapter.Endpoints{WorkerModel: job.WorkerModel, WorkerProtocol: job.WorkerProtocol}
		c.adapters = nil
		c.keySources = providerSources{}
	} else if c.Providers.WorkerModel != job.WorkerModel || job.WorkerProtocol != c.Providers.WorkerProtocol {
		return errWorkerChannel
	}
	c.workerQuota = &workerQuota{peer: peer}
	result, err := node(ctx, c, raw, false)
	if err != nil {
		return err
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	_, err = fmt.Fprintln(out, string(jsonBytes(result)))
	return err
}

func workerTransport(ctx context.Context, c Config, n Node, job dispatch, raw []byte) ([]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := childProcess(ctx, "ssh", nodeSSH(n, "node-worker")...)
	cmd.Env = baseEnv()
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, errors.Join(recovery.ErrUnknown, err)
	}
	reader, output := io.Pipe()
	cmd.Stdout = output
	done := make(chan error, 1)
	go func() {
		err := guardedRun(ctx, cmd)
		input.Close()
		output.Close()
		done <- err
	}()
	b, err := coordinateWorker(ctx, c, job, raw, reader, input)
	reader.Close()
	input.Close()
	if err != nil {
		cancel()
	}
	exit := <-done
	if err == nil && exit != nil {
		err = errMissingWorkerReceipt
	}
	if err != nil {
		return b, errors.Join(recovery.ErrUnknown, err, exit)
	}
	return b, nil
}

type workerGrants struct {
	RoutesDigest string `json:"routes_digest,omitempty"`
	Pending      bool   `json:"pending,omitempty"`
	Fingerprint  string `json:"fingerprint"`
	Count        int    `json:"count"`
	Stop         string `json:"stop"`
}

func (g workerGrants) save(job dispatch) error {
	return atomicFile(filepath.Join(runDir(job.Run), job.ID, "grants.json"), jsonBytes(g))
}

func loadWorkerGrants(dir string, raw []byte) (workerGrants, error) {
	var g workerGrants
	b, err := os.ReadFile(filepath.Join(dir, "grants.json"))
	if err != nil || decode(b, &g) != nil || !bytes.Equal(b, jsonBytes(g)) || g.Fingerprint != digest(raw) {
		return workerGrants{}, errWorkerChannel
	}
	var job dispatch
	if decode(raw, &job) == nil && job.ModelAccess == "coordinator" && (len(g.RoutesDigest) != 64 || !hashRE.MatchString(g.RoutesDigest)) {
		return workerGrants{}, errWorkerChannel
	}
	if g.Pending || g.Count < 0 || !one(g.Stop, "", "quota", "stop", "budget") || g.Stop == "quota" && g.Count == 0 {
		return workerGrants{}, errWorkerChannel
	}
	return g, nil
}

func workerChannelOpen(dir string) bool {
	raw, err := os.ReadFile(filepath.Join(dir, "dispatch.json"))
	if err != nil {
		return false
	}
	grants, err := loadWorkerGrants(dir, raw)
	return err == nil && grants.Stop == ""
}

func (r *Run) needsWorkerReceipt(a *Attempt) bool {
	return a.Kind == "worker" && a.Node != "local" && one(r.task(a.Task).Action, "", "jcode") && !workerChannelOpen(attemptDir(r, a))
}

func (g workerGrants) matches(result Result, failed, recovering bool) bool {
	if g.Pending || len(result.Routes) != g.Count || g.RoutesDigest != "" && g.RoutesDigest != routesDigest(result.Routes) {
		return false
	}
	quota := g.Count > 0 && result.Routes[g.Count-1].Failure == "quota_exhausted"
	if g.Stop == "" && !quota {
		return true
	}
	if !failed || result.Passed {
		return false
	}
	if recovering && quota && g.Stop == "" {
		return true
	}
	return quota == (g.Stop == "quota")
}

func coordinateWorker(ctx context.Context, c Config, job dispatch, raw []byte, in io.Reader, out io.Writer) ([]byte, error) {
	pin := digest(raw)
	grants := workerGrants{Fingerprint: pin}
	var relay *Relay
	if job.ModelAccess == "coordinator" {
		policy, err := checkRoutes(ctx, c)
		if err != nil || policy.Fingerprint != job.ModelPolicy || job.WorkerModel != c.Providers.WorkerModel || job.WorkerProtocol != c.Providers.WorkerProtocol {
			return nil, errWorkerChannel
		}
		r := &Run{ID: job.Run, ModelPolicy: job.ModelPolicy, Tasks: []Task{job.Task}, Revision: job.Revision}
		relay, err = relayHandler(ctx, c, r, &Attempt{ID: job.ID, Task: job.Task.ID, Kind: "worker"})
		if err != nil {
			return nil, err
		}
		defer relay.close()
		grants.RoutesDigest = routesDigest(nil)
	} else if job.ModelAccess != "direct" {
		return nil, errWorkerChannel
	}
	if err := grants.save(job); err != nil {
		return nil, err
	}
	if _, err := fmt.Fprintln(out, string(raw)); err != nil {
		return nil, err
	}
	scan := bufio.NewScanner(in)
	scan.Buffer(nil, 24<<20)
	for scan.Scan() {
		line := scan.Text()
		if len(line) > 0 && line[0] == '{' {
			var result receipt
			if decode([]byte(line), &result) != nil || result.ID != job.ID || result.Fingerprint != pin || !grants.matches(result.Result, result.Error != "", false) || scan.Scan() || scan.Err() != nil {
				return nil, errWorkerChannel
			}
			return []byte(line), nil
		}
		if grants.Stop != "" {
			return nil, errWorkerChannel
		}
		if relay != nil {
			if err := grants.generate(ctx, job, relay, line, out); err != nil {
				return nil, err
			}
			continue
		}
		if grants.Count > 0 && line == fmt.Sprintf("quota %s %d", pin, grants.Count) {
			c.workerQuota.stop()
			grants.Stop = "quota"
			if err := grants.save(job); err != nil {
				return nil, err
			}
			continue
		}
		stamp := fmt.Sprintf(" %s %d", pin, grants.Count+1)
		if line != "grant"+stamp {
			return nil, errWorkerChannel
		}
		reply := "allow"
		if err := reserveWithQuota(ctx, job.Run, c.MaxRequests, 1, c.workerQuota); err != nil {
			if errors.Is(err, errWorkerQuota) {
				reply = "stop"
			} else if errors.Is(err, errRequestLimit) {
				reply = "budget"
			} else {
				return nil, err
			}
			grants.Stop = reply
		} else {
			grants.Count++
		}
		if err := grants.save(job); err != nil {
			return nil, err
		}
		if _, err := fmt.Fprintln(out, reply+stamp); err != nil {
			return nil, err
		}
	}
	if scan.Err() != nil {
		return nil, errWorkerChannel
	}
	return nil, errMissingWorkerReceipt
}
