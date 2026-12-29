package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jyniki/swarm-runtime/internal/workers"
)

func TestWorkerQuotaStopsSiblingGeneration(t *testing.T) {
	const exhausted = `data: {"error":{"type":"usage_limit_reached"}}`
	for _, tc := range []struct {
		name   string
		status int
		media  string
		body   string
		block  bool
	}{
		{"rejection", 429, "application/json", `{"error":{"code":"insufficient_quota"}}`, true},
		{"stream", 200, "text/event-stream", exhausted + "\n\n", true},
		{"media case", 200, "Text/Event-Stream; charset=UTF-8", exhausted + "\n\n", true},
		{"CR only", 200, "text/event-stream", exhausted + "\r\r", true},
		{"UTF-8 signature", 200, "text/event-stream", "\ufeff" + exhausted + "\r\n\r\n", true},
		{"incomplete event", 200, "text/event-stream", exhausted + "\r\n", false},
		{"rate", 429, "application/json", `{"error":{"code":"rate_limit_exceeded"}}`, false},
		{"unspecified", 429, "application/json", `{"error":{"message":"insufficient_quota"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := fixture(t)
			var calls atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				if calls.Add(1) == 2 {
					w.Header().Set("Content-Type", tc.media)
					w.WriteHeader(tc.status)
					fmt.Fprint(w, tc.body)
					return
				}
				fmt.Fprint(w, `{"id":"chat","model":"deepseek-flash","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`)
			}))
			defer up.Close()
			c.Providers = nativeEndpoints(t, up.URL)
			en, err := engine(c)
			must(t, err)
			ready := make(chan *Relay, 4)
			release := make(chan struct{})
			defer func() { close(release); en.wg.Wait(); en.store.close() }()
			en.executors.local = func(ctx context.Context, config Config, r *Run, _ Task, a *Attempt, _ []string) (Result, error) {
				proxy, err := newRelay(ctx, config, r, a)
				if err != nil {
					return Result{}, err
				}
				defer proxy.close()
				ready <- proxy
				<-release
				return Result{Routes: proxy.snapshot()}, errors.New("worker stopped")
			}
			req := makeRun(task("first", "jcode"), task("second", "jcode"), task("third", "jcode"))
			r, err := en.create(t.Context(), req, uid())
			must(t, err)
			launch := func(run *Run, task Task) *Relay {
				must(t, en.launch(run, "worker", task, "local"))
				select {
				case p := <-ready:
					return p
				case <-time.After(3 * time.Second):
					t.Fatal("worker not started")
					return nil
				}
			}
			post := func(p *Relay) int {
				q, err := http.NewRequestWithContext(t.Context(), "POST", p.addr+"/chat/completions", strings.NewReader(`{"model":"deepseek/deepseek-flash"}`))
				must(t, err)
				q.Header.Set("Authorization", "Bearer "+p.token)
				res, err := http.DefaultClient.Do(q)
				must(t, err)
				defer res.Body.Close()
				_, err = io.Copy(io.Discard, res.Body)
				must(t, err)
				return res.StatusCode
			}
			a, b := launch(r, r.Tasks[0]), launch(r, r.Tasks[1])
			if post(b) != 200 || post(a) != tc.status {
				t.Fatal("unexpected initial response")
			}
			status := post(b)
			rows, turnErr := b.workerOutcome(errors.New("jcode: exit status 1"))
			other, err := en.create(t.Context(), req, uid())
			must(t, err)
			if post(launch(other, other.Tasks[0])) != 200 || countRequests(other.ID) != 1 {
				t.Error("unrelated run blocked")
			}
			if tc.block {
				if status != 409 || len(rows) != 1 || calls.Load() != 3 || countRequests(r.ID) != 2 {
					t.Errorf("later generation: HTTP %d, calls=%d, reserved=%d", status, calls.Load(), countRequests(r.ID))
				}
				failed := &Attempt{Kind: "worker", Task: "second", Node: "local", Error: turnErr.Error(), Result: Result{Routes: rows}}
				if !errors.Is(turnErr, errWorkerQuota) || r.goalRetryable(failed) {
					t.Fatal("denied follow-up treated as a repairable exit")
				}
				must(t, en.step(r))
				if len(r.Attempts) != 2 {
					t.Error("additional worker launched before quota receipt")
				}
			} else if status != 200 || countRequests(r.ID) != 3 || turnErr.Error() != "jcode: exit status 1" {
				t.Error("unconfirmed quota stopped sibling")
			}
		})
	}
}

func TestAuthFailureDoesNotStopSiblingWorkers(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		if got := rejectedFailure(status, strings.NewReader(`{"error":{"code":"insufficient_quota"}}`), "", ""); got != "gateway rejected" {
			t.Fatalf("%d: %s", status, got)
		}
	}
}

func TestWorkerQuotaSurvivesParallelReceipts(t *testing.T) {
	for _, order := range []string{"quota-first", "quota-last"} {
		t.Run(order, func(t *testing.T) {
			c, req := goalDemo(t)
			c.Providers = idleProviders(t)
			for i := range req.Tasks {
				req.Tasks[i].Action = "jcode"
			}
			en, err := engine(c)
			must(t, err)
			r, err := en.create(t.Context(), req, uid())
			must(t, err)
			r.State = "running"
			for _, task := range r.Tasks {
				a := &Attempt{ID: uid(), Kind: "worker", Task: task.ID, Node: "local", Epoch: r.Epoch, Revision: r.Revision, Started: now(), Status: "running"}
				input, err := r.workerInput(task, a)
				must(t, err)
				a.ContextHash = input.hash
				r.Attempts = append(r.Attempts, a)
				dir := attemptDir(r, a)
				must(t, os.MkdirAll(dir, 0700))
				saved := *a
				saved.Status = "failed"
				saved.Error = "worker failed"
				saved.Ended = now()
				if (order == "quota-first") == (task.ID == "a") {
					saved.Result.Routes = []Route{{Kind: "worker", Model: c.Providers.WorkerModel, Routed: testWorkerModel, Status: 429, Failure: "quota_exhausted"}}
				}
				must(t, atomicFile(filepath.Join(dir, "receipt.json"), jsonBytes(saved)))
			}
			must(t, en.store.record(r, "attempt.started", r.Attempts))
			en.store.close()
			for range 2 {
				en, err = engine(c)
				must(t, err)
				snap, err := en.store.snapshot(r.ID)
				must(t, err)
				en.store.close()
				view := scopedSnapshot(&Grant{Client: "studio"}, snap)
				if view["model_failure"] != "quota_exhausted" || snap.Run.blockingAttempt().modelFailure() != "quota_exhausted" || len(snap.Run.Attempts) != 2 || snap.Run.Goal.Repairs != 0 {
					t.Fatalf("lost quota after restart: %s, %v", snap.Run.Reason, view["model_failure"])
				}
			}
		})
	}
}

func TestWorkerQuotaEndsClientBackoffBeforeReceiptDeadline(t *testing.T) {
	c, repo := fixture(t)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		w.WriteHeader(429)
		io.WriteString(w, `{"error":{"code":"insufficient_quota"}}`)
	}))
	defer upstream.Close()
	c.Providers = nativeEndpoints(t, upstream.URL)
	c.workerQuota = new(workerQuota)
	probe := t.TempDir()
	must(t, os.WriteFile(filepath.Join(probe, "jcode"), []byte(`#!/usr/bin/env python3
import http.client, os, pathlib, re, time
address = re.search(r'base_url = "http://([^/]+)/v1"', (pathlib.Path.home()/'config.toml').read_text()).group(1)
client = http.client.HTTPConnection(address, timeout=2)
client.request('POST', '/v1/chat/completions', '{"model":"deepseek/deepseek-flash"}', {'Authorization':'Bearer '+os.environ['SWARM_PROXY']})
client.getresponse().read()
time.sleep(15)
`), 0700))
	t.Setenv("PATH", probe+":"+os.Getenv("PATH"))
	t.Setenv("SWARM_JCODE_MODE", "independent")
	policy, err := checkRoutes(t.Context(), c)
	must(t, err)
	work := task("inspect", "jcode")
	r := &Run{ID: uid(), ModelPolicy: policy.Fingerprint, Tasks: []Task{work}}
	a := &Attempt{ID: uid(), Kind: "worker", Task: work.ID}
	must(t, os.MkdirAll(attemptDir(r, a), 0700))
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var diag workers.JcodeDiagnostic
	_, _, rows, err := executeWorkerTurn(ctx, c, r, work, a, repo, nil, nil, &diag)
	if !errors.Is(err, errWorkerQuota) || ctx.Err() != nil || len(rows) != 1 || rows[0].Failure != "quota_exhausted" || calls.Load() != 1 {
		t.Fatalf("client outlived confirmed quota: err=%v, deadline=%v, calls=%d", err, ctx.Err(), calls.Load())
	}
}
