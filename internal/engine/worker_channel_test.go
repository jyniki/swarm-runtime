package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jyniki/swarm-runtime/internal/recovery"
)

func TestCoordinatorRejectsUnboundAndRepeatedGenerations(t *testing.T) {
	c, _ := fixture(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer PRIVATE_WORKER" {
			t.Error("worker provider not pinned")
		}
		w.Header().Set("X-Private", "PRIVATE_HEADER")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"chat","model":"deepseek-flash","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer up.Close()
	c.Providers = nativeEndpoints(t, up.URL)
	policy, err := checkRoutes(t.Context(), c)
	must(t, err)
	job := dispatch{ID: uid(), Run: uid(), Task: task("read", "jcode"), ModelAccess: "coordinator", WorkerModel: testWorkerModel, WorkerProtocol: c.Providers.WorkerProtocol, ModelPolicy: policy.Fingerprint}
	dir := filepath.Join(runDir(job.Run), job.ID)
	must(t, os.MkdirAll(dir, 0700))
	raw := jsonBytes(job)
	stamp := " " + digest(raw) + " 1"
	request := func(model string) string {
		return "generate" + stamp + " " + base64.StdEncoding.EncodeToString(jsonBytes(object{"model": model, "messages": []object{{"role": "user", "content": "sample"}}})) + "\n"
	}
	valid := request(testWorkerModel)
	drift := job
	drift.WorkerProtocol = "responses"
	changed := jsonBytes(drift)
	if _, err := coordinateWorker(t.Context(), c, drift, changed, strings.NewReader(strings.Replace(valid, digest(raw), digest(changed), 1)), io.Discard); err == nil || countRequests(job.Run) != 0 {
		t.Fatal("protocol drift allowed")
	}

	for _, line := range []string{"grant" + stamp + "\n", request(testControllerModel), strings.Replace(valid, stamp, " wrong 1", 1), strings.Replace(valid, stamp, stamp+"0", 1)} {
		if _, err := coordinateWorker(t.Context(), c, job, raw, strings.NewReader(line), io.Discard); err == nil || countRequests(job.Run) != 0 {
			t.Fatal("invalid generation admitted")
		}
	}
	var buf bytes.Buffer
	_, err = coordinateWorker(t.Context(), c, job, raw, strings.NewReader(valid+valid), &buf)
	if err == nil || countRequests(job.Run) != 1 || strings.Contains(buf.String(), "PRIVATE_") || strings.Contains(buf.String(), up.URL) {
		t.Fatal("replay or private routing data reached peer")
	}
	var frame generationFrame
	_, payload, ok := strings.Cut(buf.String(), "reply"+stamp+" ")
	if !ok || decode([]byte(payload), &frame) != nil || !frame.End || frame.Route == nil || frame.Route.Verification != "sent" || frame.Route.Failure != "" || !bytes.Contains(frame.Data, []byte("ok")) {
		t.Fatal("missing JSON result or invalid reasoning evidence")
	}
	grants, err := loadWorkerGrants(dir, raw)
	must(t, err)
	grants.Pending = true
	must(t, grants.save(job))
	if _, err := loadWorkerGrants(dir, raw); err == nil {
		t.Fatal("unresolved generation treated as completed")
	}
}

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
	job.Version = "4.0.0-alpha.7"
	job.WorkerModel, job.WorkerProtocol = testWorkerModel, "chat/completions"
	for _, mode := range []string{"coordinator", "direct"} {
		job.ModelAccess = mode
		var replies bytes.Buffer
		in := bytes.NewReader(append(jsonBytes(job), '\n'))
		if err := serveWorkerChannel(t.Context(), c, in, &replies); !errors.Is(err, errWorkerChannel) || replies.Len() != 0 {
			t.Fatal("obsolete dispatch reached worker", mode, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home(), "node-jobs")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("refused job created state")
	}
}

func TestCoordinatorWorkerPermits(t *testing.T) {
	c, _ := fixture(t)
	job := dispatch{ID: uid(), Run: uid(), ModelAccess: "direct"}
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
	job := dispatch{ID: a.ID, Run: r.ID, ModelAccess: "direct", ModelPolicy: strings.Repeat("b", 64), Task: r.Tasks[0]}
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
	job := dispatch{ID: uid(), Run: uid(), ModelAccess: "direct", ModelPolicy: strings.Repeat("c", 64)}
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
	job := dispatch{ID: uid(), Run: uid(), ModelAccess: "direct"}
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

func TestWorkerReceiptFrameBoundary(t *testing.T) {
	c, _ := fixture(t)
	job := dispatch{ID: uid(), Run: uid(), ModelAccess: "direct"}
	must(t, os.MkdirAll(filepath.Join(runDir(job.Run), job.ID), 0700))
	raw := jsonBytes(job)
	line := string(jsonBytes(receipt{ID: job.ID, Fingerprint: digest(raw), Result: Result{Passed: true}})) + "\n"
	long := strings.Repeat("x", 24<<20)
	for _, test := range []struct {
		name, prefix, tail string
		want               error
	}{
		{"missing", "", "", errMissingWorkerReceipt},
		{"complete", line, "", nil},
		{"duplicate", line, line, errWorkerChannel},
		{"oversized", "", long, errWorkerChannel},
		{"oversized-tail", line, long, errWorkerChannel},
	} {
		t.Run(test.name, func(t *testing.T) {
			in := io.MultiReader(strings.NewReader(test.prefix), strings.NewReader(test.tail))
			reply, err := coordinateWorker(t.Context(), c, job, raw, in, io.Discard)
			if !errors.Is(err, test.want) || (err != nil && len(reply) != 0) {
				t.Fatalf("reply length %d, error %v, want %v", len(reply), err, test.want)
			}
		})
	}
}

func TestFailedRemoteRouteBinding(t *testing.T) {
	job := dispatch{ID: uid(), ModelPolicy: strings.Repeat("c", 64), WorkerModel: testWorkerModel, WorkerProtocol: "chat/completions", ModelAccess: "direct"}
	raw := jsonBytes(job)
	row := Route{Agent: "jcode", Kind: "worker", Model: testWorkerModel, Provider: "deepseek", PolicyFingerprint: job.ModelPolicy, Protocol: job.WorkerProtocol, Failure: "quota_exhausted"}
	out := receipt{ID: job.ID, Protocol: Protocol, Fingerprint: digest(raw), Result: Result{Routes: []Route{row}}, Error: "failed"}
	if _, err := readNodeReceipt(job, raw, jsonBytes(out)); err == nil || errors.Is(err, recovery.ErrUnknown) {
		t.Fatal("lost confirmed failure")
	}
	out.Result.Routes[0].Protocol = "responses"
	if _, err := readNodeReceipt(job, raw, jsonBytes(out)); !errors.Is(err, recovery.ErrUnknown) {
		t.Fatal("accepted drifted failure")
	}
}
