package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jyniki/swarm-runtime/internal/plan"
	"github.com/jyniki/swarm-runtime/internal/recovery"
	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

// The coordinator sends only the approved step, never a checkout, credential or binary.
type dispatch struct {
	Version                        string `json:"version"`
	Instance                       string `json:"instance"`
	Protocol                       string `json:"protocol"`
	ID, Run, Project, Base, Origin string
	Revision                       int    `json:"revision,omitempty"`
	ModelPolicy                    string `json:"model_policy,omitempty"`
	ModelAccess                    string `json:"model_access,omitempty"`
	WorkerModel                    string `json:"worker_model,omitempty"`
	WorkerProtocol                 string `json:"worker_protocol,omitempty"`
	CommanderAdapter               string `json:"commander_adapter"`
	WorkerAdapter                  string `json:"worker_adapter"`
	ProviderProfile                string `json:"provider_profile"`
	Task                           Task
	Timeout                        int
	Instructions                   []string
	Previous                       []string
}
type receipt struct {
	Protocol    string `json:"protocol"`
	ID          string
	Fingerprint string
	Result      Result
	Error       string
}

func remote(ctx context.Context, c Config, r *Run, t Task, a *Attempt, evidence []string) (Result, error) {
	n := c.Nodes[a.Node]
	if !one(r.Request.Project, n.Projects...) || r.Origin == "" || len(t.Write) > 0 && !safeID.MatchString(n.Fetch[r.Request.Project]) {
		return Result{}, errors.New("missing project authorization, origin or read-only scope")
	}
	job := dispatch{Protocol: Protocol, ID: a.ID, Run: r.ID, Project: r.Request.Project, Base: r.Request.Base, Origin: r.Origin, CommanderAdapter: c.CommanderAdapter, WorkerAdapter: c.WorkerAdapter, ProviderProfile: c.ProviderProfile, Task: t, Timeout: c.Timeout, Instructions: r.Instructions, Previous: evidence}
	action := t.Action
	if one(action, "", "jcode") {
		if !hashRE.MatchString(r.ModelPolicy) || len(r.ModelPolicy) != 64 {
			return Result{}, errors.New("model policy required for remote execution")
		}
		action = ""
		job.ModelPolicy = r.ModelPolicy
		job.ModelAccess = n.modelAccess()
		job.WorkerModel = r.WorkerModel
		job.WorkerProtocol = r.WorkerProtocol
		policy, err := checkRoutes(ctx, c)
		if err != nil || policy.Fingerprint != job.ModelPolicy || job.WorkerModel != c.Providers.WorkerModel || job.WorkerProtocol != c.Providers.WorkerProtocol {
			return Result{}, errors.New("worker model policy changed")
		}
		job.Revision = r.Revision
	}
	if len(t.Write) > 0 {
		if _, err := g(ctx, r.Path, "remote", "get-url", n.Fetch[r.Request.Project]); err != nil {
			return Result{}, errors.New("candidate fetch remote unavailable")
		}
	}
	peer, err := verifyPeer(ctx, c, n, job.Project, job.Base, job.Origin, job.ModelPolicy, action, len(t.Write) > 0)
	if err != nil {
		return Result{}, err
	}
	job.Instance = peer.Instance
	job.Version = peer.Version
	if job.ModelPolicy != "" && c.workerQuota.stopped() {
		return Result{}, errWorkerQuota
	}
	raw := jsonBytes(job)
	if e := atomicFile(filepath.Join(attemptDir(r, a), "dispatch.json"), raw); e != nil {
		return Result{}, e
	}
	var result Result
	var e error
	if job.ModelPolicy != "" {
		var reply []byte
		reply, e = workerTransport(ctx, c, n, job, raw)
		if e == nil {
			result, e = readNodeReceipt(job, raw, reply)
		} else if errors.Is(e, errMissingWorkerReceipt) && job.ModelAccess == "coordinator" && ctx.Err() == nil && !c.workerQuota.stopped() {
			result, e = recoverWorkerStream(ctx, n, job, raw, reply)
		}
	} else {
		result, e = sshCall(ctx, n, "node-exec", raw)
	}
	if e == nil {
		e = receiveCandidate(ctx, n, r, a, &result)
	}
	return result, e
}

func recoverWorkerStream(ctx context.Context, n Node, job dispatch, raw, reply []byte) (Result, error) {
	grants, err := loadWorkerGrants(filepath.Join(runDir(job.Run), job.ID), raw)
	if err != nil || grants.Stop != "" || grants.Count == 0 {
		return Result{}, fmt.Errorf("%w: no settled worker grants", recovery.ErrUnknown)
	}
	if len(reply) == 0 {
		return lookupWorkerReceipt(ctx, n, raw, grants)
	}
	seen, err := readNodeReceipt(job, raw, reply)
	if err != nil {
		return Result{}, fmt.Errorf("%w: unconfirmed worker response", recovery.ErrUnknown)
	}
	result, err := lookupWorkerReceipt(ctx, n, raw, grants)
	if err != nil || !bytes.Equal(jsonBytes(seen), jsonBytes(result)) {
		return Result{}, fmt.Errorf("%w: unconfirmed worker receipt after disconnect", recovery.ErrUnknown)
	}
	return result, nil
}

func lookupWorkerReceipt(ctx context.Context, n Node, raw []byte, grants workerGrants) (Result, error) {
	result, err := sshCall(ctx, n, "node-receipt", raw)
	if errors.Is(err, recovery.ErrUnknown) {
		return Result{}, err
	}
	if !grants.matches(result, err != nil, true) {
		return Result{}, fmt.Errorf("%w: worker receipt disagrees with grants", recovery.ErrUnknown)
	}
	return result, err
}

func sshCall(ctx context.Context, n Node, op string, raw []byte) (Result, error) {
	var job dispatch
	if decode(raw, &job) != nil || job.Protocol != Protocol || job.Version != Version || !validInstance(job.Instance) {
		return Result{}, fmt.Errorf("%w: incompatible node dispatch", recovery.ErrUnknown)
	}
	if err := adapter.ValidateBindings(job.CommanderAdapter, job.WorkerAdapter, job.ProviderProfile); err != nil {
		return Result{}, errors.Join(recovery.ErrUnknown, err)
	}
	b, e := nodeTransport(ctx, n, op, raw)
	if e != nil {
		return Result{}, fmt.Errorf("%w: %v", recovery.ErrUnknown, e)
	}
	return readNodeReceipt(job, raw, b)
}
func readNodeReceipt(job dispatch, raw, b []byte) (Result, error) {
	var out receipt
	if e := decode(b, &out); e != nil || out.Protocol != Protocol || out.Fingerprint != digest(raw) || out.ID != job.ID || out.Result.Path != "" || out.Result.Patch != "" {
		return Result{}, recovery.ErrUnknown
	}
	for _, row := range out.Result.Routes {
		if job.ModelPolicy == "" || row.PolicyFingerprint != job.ModelPolicy || row.Kind != "worker" || row.Agent != adapter.Jcode || row.Model != job.WorkerModel || row.Protocol != job.WorkerProtocol || row.Provider != adapter.ModelProvider(job.WorkerModel) || !adapter.ValidBinding(row.Agent, row.Model, row.Protocol) {
			return Result{}, recovery.ErrUnknown
		}
	}
	if d := out.Result.JcodeDiagnostic; d != nil && (out.Error == "" || job.ModelPolicy == "" || !d.Valid()) {
		return Result{}, recovery.ErrUnknown
	}
	if n := out.Result.JcodeWriteCalls; n != 0 && (n < 0 || job.ModelPolicy == "" || len(job.Task.Write) == 0 || !out.Result.Passed || out.Result.SharedTrace != nil || out.Result.JcodeDiagnostic != nil) {
		return Result{}, recovery.ErrUnknown
	}
	if out.Error != "" {
		if strings.Contains(out.Error, "publication unconfirmed") {
			return Result{}, fmt.Errorf("%w: %s", recovery.ErrUnknown, out.Error)
		}
		return out.Result, errors.New(out.Error)
	}
	if !out.Result.Passed {
		return Result{}, fmt.Errorf("%w: missing pass evidence", recovery.ErrUnknown)
	}
	if !out.Result.validWorkerWorkspace(job.Task.Write) {
		return Result{}, fmt.Errorf("%w: invalid worker workspace receipt", recovery.ErrUnknown)
	}
	return out.Result, nil
}
func node(ctx context.Context, c Config, raw []byte, inspect bool) (receipt, error) {
	var j dispatch
	if e := decode(raw, &j); e != nil {
		return receipt{}, e
	}
	if j.Protocol != Protocol {
		return receipt{}, errors.New("incompatible node protocol")
	}
	if adapterErr := adapter.ValidateBindings(j.CommanderAdapter, j.WorkerAdapter, j.ProviderProfile); adapterErr != nil {
		return receipt{}, errors.New("incompatible node adapter contract")
	}
	if adapterErr := adapter.ValidateBindings(c.CommanderAdapter, c.WorkerAdapter, c.ProviderProfile); adapterErr != nil ||
		j.CommanderAdapter != c.CommanderAdapter || j.WorkerAdapter != c.WorkerAdapter || j.ProviderProfile != c.ProviderProfile {
		return receipt{}, errors.New("remote adapter contract mismatch")
	}
	if !safeID.MatchString(j.ID) || !safeID.MatchString(j.Run) || !hashRE.MatchString(j.Base) || len(j.Task.Write) > 0 && !safeID.MatchString(c.Publish[j.Project]) || j.Origin == "" || j.Timeout <= 0 {
		return receipt{}, errors.New("invalid remote job")
	}
	dir := filepath.Join(home(), "node-jobs", j.ID)
	file := filepath.Join(dir, "receipt.json")
	out := receipt{Protocol: Protocol, ID: j.ID, Fingerprint: digest(raw)}
	if b, e := os.ReadFile(file); e == nil {
		var prev receipt
		if decode(b, &prev) != nil || prev.Protocol != Protocol || prev.ID != j.ID || prev.Fingerprint != out.Fingerprint {
			return out, errors.New("job id mismatch")
		}
		if inspect && strings.Contains(prev.Error, "publication unconfirmed") && len(j.Task.Write) > 0 {
			path, err := resolve(ctx, c, j.Project)
			if err != nil || origin(ctx, path) != j.Origin || !confirmPublication(ctx, path, c.Publish[j.Project], j.ID, prev.Result) {
				return out, recovery.ErrUnknown
			}
			prev.Error = ""
		}
		return prev, nil
	}
	if inspect {
		return out, recovery.ErrUnknown
	}
	if e := os.MkdirAll(filepath.Dir(dir), 0700); e != nil {
		return out, e
	}
	if e := os.Mkdir(dir, 0700); e != nil {
		return out, recovery.ErrUnknown
	}
	runJob := func() (Result, error) {
		path, e := resolve(ctx, c, j.Project)
		if e != nil {
			return Result{}, e
		}
		if origin(ctx, path) != j.Origin {
			return Result{}, errors.New("origin mismatch")
		}
		if id, err := verifyBase(ctx, path, j.Base); err != nil || id != j.Base {
			return Result{}, errors.New("git baseline mismatch")
		}
		var destination string
		if len(j.Task.Write) > 0 {
			destination = candidatePushDestination(ctx, path, c.Publish[j.Project])
			if destination == "" {
				return Result{}, errors.New("candidate publication requires one push destination")
			}
		}
		t := j.Task
		t.Node = "local"
		t.Depends = nil
		req := Request{Project: j.Project, Base: j.Base, Mode: "local"}
		if e = validatePlan(c, req, []Task{t}, false); e != nil {
			return Result{}, e
		}
		a := &Attempt{ID: j.ID, Node: "local", Task: j.Task.ID, Kind: "worker", Revision: j.Revision}
		r := &Run{Tasks: []Task{j.Task}, Revision: j.Revision, ModelPolicy: j.ModelPolicy, ID: "n" + j.ID, Request: req, Origin: j.Origin, Path: path, Instructions: j.Instructions}
		if e = os.MkdirAll(attemptDir(r, a), 0700); e != nil {
			return Result{}, e
		}
		jobCtx, cancel := context.WithTimeout(ctx, time.Duration(min(c.Timeout, j.Timeout))*time.Second)
		defer cancel()
		v, err := localWorker(jobCtx, c, r, t, a, j.Previous)
		if err == nil && len(t.Write) > 0 {
			err = publishCandidate(jobCtx, c, r, a, &v, destination)
		}
		v.Patch = ""
		return v, err
	}
	result, e := runJob()
	out.Result = result
	if e != nil {
		out.Error = trim(e.Error(), 500)
	}
	return out, atomicFile(file, jsonBytes(out))
}

// A single configured Git remote may fan out to several push URLs. Check
// before dispatch and again at publication; a Worker may have changed config.
func candidatePushDestination(ctx context.Context, path, remote string) string {
	if !safeID.MatchString(remote) {
		return ""
	}
	urls, err := g(ctx, path, "remote", "get-url", "--push", "--all", remote)
	if err != nil || urls == "" || strings.ContainsAny(urls, "\r\n") {
		return ""
	}
	// Keep the URL (which can contain credentials) out of receipts and diagnostics.
	return digest([]byte(urls))
}

// Both peers must explicitly opt in to an approved Git transport. Never force
// update an existing ref. The receiving side re-diffs against the pinned parent.
func candidateRef(r *Run, a *Attempt) string { return "refs/swarm/candidates/" + a.ID }
func publishCandidate(ctx context.Context, c Config, r *Run, a *Attempt, res *Result, destination string) (err error) {
	remote := c.Publish[r.Request.Project]
	b, e := loadPatch(res.Patch, res.Hash)
	if e != nil {
		return errors.New("missing patch")
	}
	dir, e := worktree(ctx, c, r, a)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, removeWT(r, dir)) }()
	if _, e = git(ctx, dir, b, "apply", "--index", "--binary", "-"); e != nil {
		return e
	}
	tree, e := g(ctx, dir, "write-tree")
	if e != nil {
		return e
	}
	commit, e := g(ctx, dir, "-c", "user.name=Swarm Worker", "-c", "user.email=swarm@example.invalid", "commit-tree", tree, "-p", r.Request.Base, "-m", "Swarm candidate "+a.ID)
	if e != nil {
		return e
	}
	ref := candidateRef(r, a)
	if destination == "" || candidatePushDestination(ctx, dir, remote) != destination {
		return errors.New("candidate push destination changed")
	}
	existing, err := g(ctx, dir, "ls-remote", "--refs", remote, ref)
	if err != nil {
		return errors.New("cannot verify unused candidate ref")
	}
	if existing != "" {
		return errors.New("candidate ref already exists")
	}
	res.GitRef = ref
	res.Commit = commit
	if _, e = g(ctx, dir, "push", "--no-follow-tags", "--recurse-submodules=no", "--force-with-lease="+ref+":", remote, commit+":"+ref); e != nil {
		return fmt.Errorf("publication unconfirmed; inspect %s before retry", ref)
	}
	return nil
}
func confirmPublication(ctx context.Context, path, remote, id string, res Result) bool {
	if !safeID.MatchString(remote) || res.GitRef != "refs/swarm/candidates/"+id || !hashRE.MatchString(res.Commit) || !res.Passed || !hashRE.MatchString(res.Hash) || len(res.Hash) != 64 {
		return false
	}
	row, err := g(ctx, path, "ls-remote", "--refs", remote, res.GitRef)
	if err != nil && ctx.Err() == nil {
		row, err = g(ctx, path, "ls-remote", "--refs", remote, res.GitRef)
	}
	return err == nil && row == res.Commit+"\t"+res.GitRef
}

func fetchCandidate(ctx context.Context, path, remote, id string, res Result) error {
	for read := 0; read < 2; read++ {
		if !confirmPublication(ctx, path, remote, id, res) {
			return fmt.Errorf("%w: published candidate not confirmed", recovery.ErrUnknown)
		}
		_, err := g(ctx, path, "fetch", "--no-tags", "--no-prune", "--no-write-fetch-head", "--no-recurse-submodules", "--refmap=", remote, res.GitRef)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	return fmt.Errorf("%w: failed to fetch candidate", recovery.ErrUnknown)
}

func receiveCandidate(ctx context.Context, n Node, r *Run, a *Attempt, res *Result) error {
	t := r.task(a.Task)
	if one(t.Action, "", "jcode") {
		if len(r.ModelPolicy) != 64 || !hashRE.MatchString(r.ModelPolicy) || !adapter.ValidModel(r.WorkerModel) || verifyRoutes(res.Routes, r.WorkerModel, r.WorkerProtocol) != nil {
			return fmt.Errorf("%w: unverified remote worker model", recovery.ErrUnknown)
		}
		expected := assessWorker(t, r.Revision)
		for _, row := range res.Routes {
			if row.Turn != 1 || row.Reason != expected.Reason || row.Target != expected.Target || row.Kind != "worker" || row.Model != r.WorkerModel || row.Routed != r.WorkerModel || row.PolicyFingerprint != r.ModelPolicy {
				return fmt.Errorf("%w: remote worker routing policy mismatch", recovery.ErrUnknown)
			}
		}
	}
	if len(t.Write) == 0 {
		if res.GitRef != "" || res.Commit != "" || res.Hash != "" || len(res.Files) > 0 {
			return errors.New("unexpected output for read task")
		}
		return nil
	}
	remote := n.Fetch[r.Request.Project]
	if !safeID.MatchString(remote) || res.GitRef != candidateRef(r, a) || !hashRE.MatchString(res.Commit) {
		return errors.New("invalid candidate reference")
	}
	// Fetch objects without updating any refs in the project. The receipt's
	// exact commit, not a mutable local tracking reference, is the sole input.
	if err := fetchCandidate(ctx, r.Path, remote, a.ID, *res); err != nil {
		return err
	}
	head, e := verifyBase(ctx, r.Path, res.Commit)
	if e != nil || head != res.Commit || !confirmPublication(ctx, r.Path, remote, a.ID, *res) {
		return fmt.Errorf("%w: candidate not confirmed after fetch", recovery.ErrUnknown)
	}
	// Local refs/replace must not rewrite the parent or contents attested by the peer.
	parents, e := g(ctx, r.Path, "--no-replace-objects", "show", "--no-patch", "--format=%P", head)
	if e != nil || parents != r.Request.Base {
		return errors.New("candidate not based on run SHA")
	}
	b, e := git(ctx, r.Path, nil, "--no-replace-objects", "diff", "--ignore-submodules=none", "--no-ext-diff", "--no-textconv", "--no-renames", "--binary", "--full-index", r.Request.Base, head, "--")
	if e != nil || len(b) == 0 || digest(b) != res.Hash {
		return errors.New("candidate content mismatch")
	}
	names, e := git(ctx, r.Path, nil, "--no-replace-objects", "diff", "--ignore-submodules=none", "--name-only", "--no-renames", "-z", r.Request.Base, head, "--")
	if e != nil {
		return e
	}
	var files []string
	for _, f := range strings.Split(string(names), "\x00") {
		if f == "" {
			continue
		}
		if !plan.ValidPath(f) || !plan.Within(f, t.Write) {
			return errors.New("remote candidate outside scope")
		}
		files = append(files, f)
	}
	if len(files) == 0 || !slices.Equal(files, res.Files) {
		return errors.New("candidate file list mismatch")
	}
	patch := filepath.Join(attemptDir(r, a), "candidate.patch")
	if err := atomicFile(patch, b); err != nil {
		return err
	}
	res.Patch = patch
	return nil
}
