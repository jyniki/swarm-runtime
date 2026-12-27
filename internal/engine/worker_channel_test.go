package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jyniki/swarm-runtime/internal/recovery"
)

func TestModelJobCannotBypassWorkerChannel(t *testing.T) {
	c, _ := fixture(t)
	c.Instance = uid()
	job := dispatch{Protocol: Protocol, Version: Version, Instance: c.Instance, CommanderAdapter: c.CommanderAdapter, WorkerAdapter: c.WorkerAdapter, ProviderProfile: c.ProviderProfile, ID: uid(), Run: uid(), Project: "sample", Base: strings.Repeat("a", 40), Origin: strings.Repeat("b", 64), Task: task("read", "jcode"), Timeout: 5}
	for _, policy := range []string{"", strings.Repeat("c", 64)} {
		job.ModelPolicy = policy
		if nodeStdio(t.Context(), c, "node-exec", jsonBytes(job)) == nil {
			t.Fatal("model job accepted without live grant channel")
		}
	}
	if _, err := os.Stat(filepath.Join(home(), "node-jobs")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("refused job created state")
	}
}

func TestCoordinatorWorkerPermits(t *testing.T) {
	c, _ := fixture(t)
	job := dispatch{ID: uid(), Run: uid()}
	must(t, os.MkdirAll(filepath.Join(runDir(job.Run), job.ID), 0700))
	c.workerQuota = new(workerQuota)
	c.MaxRequests = 2
	raw := jsonBytes(job)
	pin := digest(raw)
	exchange := func(messages string) (string, error) {
		var replies bytes.Buffer
		_, err := coordinateWorker(t.Context(), c, job, raw, strings.NewReader(messages), &replies)
		return strings.TrimPrefix(replies.String(), string(raw)+"\n"), err
	}
	for _, bad := range []string{"", "grant wrong 1\n", "quota " + pin + " 0\n", "grant " + pin + " 2\n"} {
		if _, err := exchange(bad); err == nil || countRequests(job.Run) != 0 || c.workerQuota.stopped() {
			t.Fatal("invalid channel advanced state")
		}
	}
	first := "grant " + pin + " 1\n"
	if got, err := exchange(first + first); err == nil || got != "allow "+pin+" 1\n" || countRequests(job.Run) != 1 {
		t.Fatal("duplicate grant", got, err)
	}
	if got, err := exchange(first + "grant " + pin + " 2\n"); err == nil || got != "allow "+pin+" 1\nbudget "+pin+" 2\n" || countRequests(job.Run) != 2 {
		t.Fatal("over budget", got, err)
	}
	c.MaxRequests = 10
	if _, err := exchange(first + "quota " + pin + " 1\n"); err == nil || !c.workerQuota.stopped() {
		t.Fatal("channel loss erased stop signal")
	}
	if got, err := exchange(first); err == nil || got != "stop "+pin+" 1\n" || countRequests(job.Run) != 3 {
		t.Fatal("new call authorized after quota", got, err)
	}
}

func TestRemoteQuotaSurvivesInterruptedWorkerAndCoordinator(t *testing.T) {
	c, q := goalDemo(t)
	en, err := engine(c)
	must(t, err)
	r, err := en.create(t.Context(), q, uid())
	must(t, err)
	a := &Attempt{ID: uid(), Kind: "worker", Node: "peer", Task: "a", Epoch: r.Epoch, Revision: r.Revision, Status: "running", Started: now()}
	r.State, r.Attempts = "running", []*Attempt{a}
	r.Tasks[0].Action = "jcode"
	r.Goal.AttemptsUsed = 1
	must(t, en.store.record(r, "attempt.started", a))
	job := dispatch{ID: a.ID, Run: r.ID, ModelPolicy: strings.Repeat("b", 64), Task: r.Tasks[0]}
	raw := jsonBytes(job)
	must(t, os.MkdirAll(attemptDir(r, a), 0700))
	must(t, atomicFile(filepath.Join(attemptDir(r, a), "dispatch.json"), raw))
	c.workerQuota = new(workerQuota)
	stamp := " " + digest(raw) + " 1\n"
	_, err = coordinateWorker(t.Context(), c, job, raw, strings.NewReader("grant"+stamp+"quota"+stamp), io.Discard)
	if err == nil || !c.workerQuota.stopped() {
		t.Fatal("missing interruption or quota signal")
	}
	en.store.close()
	c.workerQuota = nil
	en, err = engine(c)
	must(t, err)
	defer en.store.close()
	restored, err := en.store.get(r.ID)
	must(t, err)
	if restored.State != "blocked" || !restored.hasUnknown() || restored.Requests != 1 || len(restored.Attempts) != 1 {
		t.Fatalf("recovery left other workers eligible after quota stop: %s", restored.State)
	}
	cmd := Command{Op: "reconcile", Task: a.ID, Value: "confirmed-inactive", Epoch: r.Epoch, Revision: r.Revision}
	if _, err := en.command(r.ID, cmd, uid()); err == nil {
		t.Fatal("inactivity cleared the peer quota signal without a receipt")
	}
}

func TestRemoteGrantEvidenceRequiresAllFields(t *testing.T) {
	dir := t.TempDir()
	raw := []byte("dispatch")
	file := filepath.Join(dir, "grants.json")
	must(t, atomicFile(filepath.Join(dir, "dispatch.json"), raw))
	for _, record := range []object{
		{"fingerprint": digest(raw), "count": 1},
		{"fingerprint": digest(raw), "stop": ""},
		{"fingerprint": digest(raw), "count": 0, "stop": "quota"},
		{"fingerprint": digest([]byte("other")), "count": 1, "stop": ""},
	} {
		must(t, atomicFile(file, jsonBytes(record)))
		if workerChannelOpen(dir) {
			t.Fatal("incomplete worker evidence permitted scheduling")
		}
	}
	must(t, atomicFile(file, jsonBytes(workerGrants{Fingerprint: digest(raw), Count: 1})))
	if !workerChannelOpen(dir) {
		t.Fatal("independent work blocked without a stop signal")
	}
}

func TestPeerGrantRequiresLiveMatchingCoordinator(t *testing.T) {
	for _, reply := range []string{"", "allow other 1\n", "allow correct 2\n", "stop correct 1\n", "budget correct 1\n"} {
		var requests bytes.Buffer
		peer := newWorkerChannel(strings.NewReader(reply), &requests, "correct")
		if err := peer.allow(t.Context()); err == nil || (errors.Is(err, errWorkerQuota) != strings.HasPrefix(reply, "stop")) {
			t.Errorf("grant %q: %v", reply, err)
		}
		if peer.allow(t.Context()) == nil || requests.String() != "grant correct 1\n" {
			t.Fatal("retried after refused grant")
		}
	}
}

func TestWorkerSSHDisconnectIsUnknown(t *testing.T) {
	c, _ := fixture(t)
	c.workerQuota = new(workerQuota)
	dir := t.TempDir()
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	job := dispatch{ID: uid(), Run: uid(), ModelPolicy: strings.Repeat("c", 64)}
	must(t, os.MkdirAll(filepath.Join(runDir(job.Run), job.ID), 0700))
	raw := jsonBytes(job)
	for _, script := range []string{"exit 255", "read job; echo 'grant " + digest(raw) + " 1'; read reply; exit 255", "read job; sleep 10"} {
		must(t, os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\n"+script+"\n"), 0700))
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		_, err := workerTransport(ctx, c, Node{}, job, raw)
		cancel()
		if !errors.Is(err, recovery.ErrUnknown) {
			t.Fatal("lost connection treated as a confirmed result", err)
		}
	}
	if countRequests(job.Run) != 1 {
		t.Fatal("unexpected grant count")
	}
}

func TestWorkerGrantDeadline(t *testing.T) {
	read, write := io.Pipe()
	defer read.Close()
	defer write.Close()
	peer := newWorkerChannel(read, io.Discard, "correct")
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- peer.allow(ctx) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("closed coordinator authorized request")
		}
	case <-time.After(time.Second):
		t.Fatal("grant wait ignored deadline")
	}
}

func TestDefaultWorkerChannelBeyond128(t *testing.T) {
	c, _ := fixture(t)
	c.workerQuota = new(workerQuota)
	job := dispatch{ID: uid(), Run: uid()}
	must(t, os.MkdirAll(filepath.Join(runDir(job.Run), job.ID), 0700))
	raw := jsonBytes(job)
	pin := digest(raw)
	var messages, replies bytes.Buffer
	for n := 1; n <= 129; n++ {
		fmt.Fprintf(&messages, "grant %s %d\n", pin, n)
	}
	result := receipt{Protocol: Protocol, ID: job.ID, Fingerprint: pin, Result: Result{Routes: make([]Route, 129), Passed: true}}
	fmt.Fprintln(&messages, string(jsonBytes(result)))
	_, err := coordinateWorker(t.Context(), c, job, raw, &messages, &replies)
	must(t, err)
	if countRequests(job.Run) != 129 || !strings.HasSuffix(replies.String(), "allow "+pin+" 129\n") {
		t.Fatal("default limited remote model calls")
	}
	must(t, os.WriteFile(filepath.Join(runDir(job.Run), "requests"), []byte("invalid"), 0600))
	if reserve(t.Context(), job.Run, c.MaxRequests, 1) == nil {
		t.Fatal("corrupt counter reset")
	}
}
