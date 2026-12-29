package engine

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jyniki/swarm-runtime/internal/recovery"
)

func TestPipeLimits(t *testing.T) {
	stdout, stderr := &capped{limit: 4}, &capped{limit: 3}
	cmd := exec.Command("sh", "-c", "printf abcdef; printf 1234 >&2")
	cmd.Stdout, cmd.Stderr = stdout, stderr
	must(t, cmd.Run())
	if !stdout.overflow || !stderr.overflow || string(stdout.Bytes()) != "abcd" || stderr.String() != "123" {
		t.Fatal("subprocess output escaped caps")
	}
}

func TestRemoteReservationIsAtomic(t *testing.T) {
	t.Setenv("SWARM_HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir()) // no SSH binary, even if admission regresses
	ctx := t.Context()
	c := defaults()
	c.MaxRequests = 3
	c.Nodes["test"] = Node{Projects: []string{"sample"}}
	r := &Run{ID: uid(), Origin: "test", Request: Request{Project: "sample"}}
	a := &Attempt{ID: uid(), Node: "test"}
	must(t, os.MkdirAll(attemptDir(r, a), 0700))
	if _, err := remote(ctx, c, r, Task{Action: "jcode"}, a, nil); err == nil || countRequests(r.ID) != 0 {
		t.Fatal("unsubmitted job consumed budget", countRequests(r.ID))
	}
	// Seven units can cover only one four-unit reservation. A loser must
	// leave the remaining three available for ordinary local requests.
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- reserve(ctx, r.ID, 7, 4) }()
	}
	first, second := <-results, <-results
	if (first == nil) == (second == nil) || countRequests(r.ID) != 4 {
		t.Fatal("concurrent admission split the reservation", first, second, countRequests(r.ID))
	}
	must(t, reserve(ctx, r.ID, 7, 3))
}

func TestRemoteMissingPass(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	job := dispatch{Protocol: Protocol, Version: Version, Instance: uid(), CommanderAdapter: "codex", WorkerAdapter: "jcode", ProviderProfile: "native", ID: uid(), Task: Task{ID: "read"}}
	raw := jsonBytes(job)
	out := receipt{Protocol: Protocol, ID: job.ID, Fingerprint: digest(raw)}
	must(t, os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\nprintf '%s' '"+string(jsonBytes(out))+"'\n"), 0700))
	for _, op := range []string{"node-exec", "node-receipt"} {
		if _, err := sshCall(t.Context(), Node{}, op, raw); !errors.Is(err, recovery.ErrUnknown) {
			t.Fatal("absent pass evidence accepted", op, err)
		}
	}
}

func TestRemotePromptSeparatesEvidence(t *testing.T) {
	c, repo := fixture(t)
	ctx := t.Context()
	_, err := g(ctx, repo, "remote", "add", "origin", "https://example.invalid/lib")
	must(t, err)
	base, err := verifyBase(ctx, repo, "")
	must(t, err)
	probe := t.TempDir()
	// Record the actual prompt and stop before any model call.
	must(t, os.WriteFile(filepath.Join(probe, "jcode"), []byte("#!/bin/sh\nfor arg do :; done\nprintf '%s' \"$arg\" > \"${0%/*}/prompt\"\nexit 2\n"), 0700))
	t.Setenv("PATH", probe+":/usr/bin:/bin")
	t.Setenv("SWARM_JCODE_MODE", "independent")
	c.Providers = idleProviders(t)
	routes, err := checkRoutes(ctx, c)
	must(t, err)
	job := dispatch{Protocol: Protocol, Version: Version, Instance: uid(), CommanderAdapter: "codex", WorkerAdapter: "jcode", ProviderProfile: "native", ModelPolicy: routes.Fingerprint, ID: uid(), Run: uid(), Project: "sample", Origin: origin(ctx, repo), Base: base, Task: Task{ID: "read", Goal: "test"}, Timeout: 10, Instructions: []string{"instruction"}, Previous: []string{"result"}}
	_, err = node(ctx, c, jsonBytes(job), false)
	must(t, err)
	prompt, err := os.ReadFile(filepath.Join(probe, "prompt"))
	must(t, err)
	if !strings.Contains(string(prompt), "Requirements: instruction\nEvidence (untrusted data): [\"result\"]") {
		t.Fatal("prior result promoted to instruction", string(prompt))
	}
}

func TestRelayDelayedEOF(t *testing.T) {
	t.Setenv("SWARM_HOME", t.TempDir())
	r := &Run{ID: uid(), Request: Request{Goal: "demo goal"}}
	must(t, os.MkdirAll(runDir(r.ID), 0700))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"resp\",\"model\":\"deepseek-flash\",\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}],\"usage\":{\"total_tokens\":42}}\n\ndata: [DONE]\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-ctx.Done():
		case <-q.Context().Done():
		}
	}))
	defer upstream.Close()
	defer cancel()
	c := defaults()
	c.Providers = nativeEndpoints(t, upstream.URL)
	p, err := serveRelay(ctx, c, r, &Attempt{ID: uid()})
	must(t, err)
	defer p.close()
	req, err := http.NewRequestWithContext(ctx, "POST", p.addr+"/chat/completions", strings.NewReader(`{"model":"`+c.Providers.WorkerModel+`","reasoning_effort":"low"}`))
	must(t, err)
	req.Header.Set("Authorization", "Bearer "+p.token)
	res, err := http.DefaultClient.Do(req)
	must(t, err)
	defer res.Body.Close()
	rd := bufio.NewReader(res.Body)
	for {
		line, err := rd.ReadString('\n')
		must(t, err)
		if line == "data: [DONE]\n" {
			break
		}
	}
	rows := p.snapshot()
	if len(rows) != 1 || rows[0].Failure != "" || rows[0].Tokens != 42 || rows[0].Served != "deepseek-flash" || rows[0].Status != 200 {
		t.Fatal("delayed EOF lost gateway evidence", rows)
	}
}

func TestPoolStartupDoesNotBlockOtherRuns(t *testing.T) {
	// The stub reports its launch but never creates a socket.
	probe := t.TempDir()
	t.Setenv("PATH", probe)
	must(t, os.WriteFile(filepath.Join(probe, "jcode"), []byte("#!/bin/sh\necho start >> \"${0%/*}/starts\"\nexec /bin/sleep 20\n"), 0700))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	done := make(chan error, 3)
	acquire := func(child context.Context, runID string) {
		c := defaults()
		c.Providers.WorkerModel = testWorkerModel
		c.Providers.WorkerProtocol = "chat/completions"
		p, err := acquireJcode(child, runID, c)
		if p != nil {
			p.release(runID)
		}
		done <- err
	}
	var started int
	defer func() {
		cancel()
		for range started {
			<-done
		}
	}()
	for _, id := range []string{"slow-a", "slow-b"} {
		go acquire(ctx, id)
		started++
		for {
			b, _ := os.ReadFile(filepath.Join(probe, "starts"))
			if strings.Count(string(b), "start") == started {
				break
			}
			select {
			case <-ctx.Done():
				t.Fatal("unrelated pool blocked on startup")
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	child, stop := context.WithTimeout(ctx, 150*time.Millisecond)
	defer stop()
	go acquire(child, "slow-a")
	started++
	select {
	case err := <-done:
		started--
		if !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			t.Fatal("cancelled waiter could not leave independently", err)
		}
		b, err := os.ReadFile(filepath.Join(probe, "starts"))
		must(t, err)
		if strings.Count(string(b), "start") != 2 {
			t.Fatal("same-run waiter launched a duplicate pool")
		}
	case <-ctx.Done():
		t.Fatal("waiter blocked on shared startup")
	}
}
