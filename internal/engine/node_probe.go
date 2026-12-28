package engine

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os/exec"
	"runtime"
	"time"

	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

// The probe carries identity and capability requirements only. No task,
// repository contents, credentials or host paths are sent to an unverified peer.
type probeRequest struct {
	ModelAccess      string `json:"model_access,omitempty"`
	Protocol         string `json:"protocol"`
	Version          string `json:"version"`
	Nonce            string `json:"nonce"`
	Project          string `json:"project"`
	Base             string `json:"base"`
	Origin           string `json:"origin"`
	ModelPolicy      string `json:"model_policy,omitempty"`
	CommanderAdapter string `json:"commander_adapter"`
	WorkerAdapter    string `json:"worker_adapter"`
	ProviderProfile  string `json:"provider_profile"`
	Write            bool   `json:"write"`
	Action           string `json:"action,omitempty"`
	WorkerChannel    string `json:"worker_channel,omitempty"`
}
type nodeReport struct {
	ModelAccess      string `json:"model_access,omitempty"`
	Protocol         string `json:"protocol"`
	Version          string `json:"version"`
	Instance         string `json:"instance"`
	Challenge        string `json:"challenge"`
	Engine           string `json:"engine"`
	WorkerChannel    string `json:"worker_channel,omitempty"`
	OS               string `json:"os"`
	Arch             string `json:"arch"`
	Base             string `json:"base,omitempty"`
	Origin           string `json:"origin,omitempty"`
	Policy           string `json:"model_policy,omitempty"`
	CommanderAdapter string `json:"commander_adapter"`
	WorkerAdapter    string `json:"worker_adapter"`
	ProviderProfile  string `json:"provider_profile"`
	Write            bool   `json:"candidate_push"`
	Error            string `json:"error,omitempty"`
}

func probeNode(ctx context.Context, c Config, raw []byte) (nodeReport, error) {
	var q probeRequest
	if err := decode(raw, &q); err != nil || q.Protocol != Protocol || q.Version != Version || !validInstance(q.Nonce) || !safeID.MatchString(q.Project) || !hashRE.MatchString(q.Base) || len(q.Origin) != 64 || !hashRE.MatchString(q.Origin) || (q.Action != "" && !safeID.MatchString(q.Action)) || q.ModelPolicy != "" && (len(q.ModelPolicy) != 64 || !hashRE.MatchString(q.ModelPolicy)) {
		return nodeReport{}, errors.New("invalid node probe")
	}
	if err := adapter.ValidateBindings(q.CommanderAdapter, q.WorkerAdapter, q.ProviderProfile); err != nil {
		return nodeReport{}, errors.New("node adapter contract mismatch")
	}
	if err := adapter.ValidateBindings(c.CommanderAdapter, c.WorkerAdapter, c.ProviderProfile); err != nil ||
		q.CommanderAdapter != c.CommanderAdapter || q.WorkerAdapter != c.WorkerAdapter || q.ProviderProfile != c.ProviderProfile {
		return nodeReport{}, errors.New("node adapter contract mismatch")
	}
	out := nodeReport{Protocol: Protocol, Version: Version, Instance: c.Instance, Challenge: digest(raw), Engine: "go", OS: runtime.GOOS, Arch: runtime.GOARCH, CommanderAdapter: c.CommanderAdapter, WorkerAdapter: c.WorkerAdapter, ProviderProfile: c.ProviderProfile}
	path, err := resolve(ctx, c, q.Project)
	if err != nil || origin(ctx, path) != q.Origin {
		out.Error = "project identity mismatch"
		return out, nil
	}
	sha, err := verifyBase(ctx, path, q.Base)
	if err != nil || sha != q.Base {
		out.Error = "git baseline mismatch"
		return out, nil
	}
	if q.Action != "" && len(c.Actions[q.Action]) == 0 {
		out.Error = "unregistered action"
		return out, nil
	}
	if q.Write {
		name := c.Publish[q.Project]
		if !safeID.MatchString(name) {
			out.Error = "candidate publication disabled"
			return out, nil
		}
		if candidatePushDestination(ctx, path, name) == "" {
			out.Error = "candidate publication remote unavailable"
			return out, nil
		}
		out.Write = true
	}
	if q.ModelPolicy != "" {
		if q.WorkerChannel != workerChannelVersion || !one(q.ModelAccess, "coordinator", "direct") {
			return nodeReport{}, errors.New("missing worker channel")
		}
		out.WorkerChannel = workerChannelVersion
		out.ModelAccess = q.ModelAccess
		if q.ModelAccess == "direct" {
			routes, err := checkRoutes(ctx, c)
			if err != nil || routes.Fingerprint != q.ModelPolicy {
				out.Error = "model policy mismatch"
				return out, nil
			}
		} else if _, err := exec.LookPath("jcode"); err != nil {
			out.Error = "worker executable unavailable"
			return out, nil
		}
		out.Policy = q.ModelPolicy
	} else if q.WorkerChannel != "" || q.ModelAccess != "" {
		return nodeReport{}, errors.New("unexpected worker channel")
	}
	out.Origin = q.Origin
	out.Base = q.Base
	return out, nil
}

func nodeTransport(ctx context.Context, n Node, operation string, raw []byte) ([]byte, error) {
	return execute(ctx, "", baseEnv(), raw, append([]string{"ssh"}, nodeSSH(n, operation)...)...)
}
func nodeSSH(n Node, operation string) []string {
	return []string{"-T", "-o", "BatchMode=yes", "-o", "ClearAllForwardings=yes", "-o", "StrictHostKeyChecking=yes", "-o", "ConnectTimeout=8", "-o", "ServerAliveInterval=10", "-o", "ServerAliveCountMax=3", n.Host, n.Binary, operation}
}
func verifyPeer(ctx context.Context, c Config, n Node, project, base, originHash, policy, action string, write bool) (nodeReport, error) {
	if !one(project, n.Projects...) || !hashRE.MatchString(base) || len(originHash) != 64 || !hashRE.MatchString(originHash) || write && !safeID.MatchString(n.Fetch[project]) {
		return nodeReport{}, errors.New("missing authorization, baseline or project identity")
	}
	q := probeRequest{Protocol: Protocol, Version: Version, Nonce: uid(), Project: project, Base: base, Origin: originHash, ModelPolicy: policy, CommanderAdapter: c.CommanderAdapter, WorkerAdapter: c.WorkerAdapter, ProviderProfile: c.ProviderProfile, Action: action, Write: write}
	if policy != "" {
		q.WorkerChannel = workerChannelVersion
		q.ModelAccess = n.modelAccess()
	}
	raw := jsonBytes(q)
	sub, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	b, err := nodeTransport(sub, n, "node-probe", raw)
	if err != nil {
		return nodeReport{}, fmt.Errorf("node preflight unavailable: %w", err)
	}
	var v nodeReport
	if decode(b, &v) != nil || v.Protocol != Protocol || v.Version != Version || v.Challenge != digest(raw) || !validInstance(v.Instance) || !one(v.Engine, "go", "python-readonly") || !safeID.MatchString(v.OS) || !safeID.MatchString(v.Arch) {
		return nodeReport{}, errors.New("unverified node response")
	}
	if v.Error != "" {
		return nodeReport{}, fmt.Errorf("node preflight denied: %s", trim(v.Error, 100))
	}
	if v.ModelAccess != q.ModelAccess || v.WorkerChannel != q.WorkerChannel || v.Policy != policy || v.Base != base || v.Origin != originHash || v.Write != write || v.CommanderAdapter != c.CommanderAdapter || v.WorkerAdapter != c.WorkerAdapter || v.ProviderProfile != c.ProviderProfile || (write || policy != "") && v.Engine != "go" {
		return nodeReport{}, errors.New("node preflight mismatch")
	}
	return v, nil
}
func nodesCLI(ctx context.Context, c Config, args []string) error {
	if len(args) == 0 && c.keySources == (providerSources{}) {
		printJSON(c.Nodes)
		return nil
	}
	if len(args) < 3 || args[0] != "check" {
		return errors.New(usage)
	}
	name, project := args[1], args[2]
	fs := flag.NewFlagSet("nodes check", flag.ContinueOnError)
	base := fs.String("base", "", "full Git baseline")
	models := fs.Bool("models", false, "verify model access and worker channel")
	write := fs.Bool("write", false, "check configured candidate channel without publishing")
	if err := fs.Parse(args[3:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New(usage)
	}
	if !*models && c.keySources != (providerSources{}) {
		return errors.New("provider key selection requires nodes check --models")
	}
	peer, ok := c.Nodes[name]
	if !ok || !one(project, peer.Projects...) {
		return errors.New("unregistered node or project")
	}
	path, err := resolve(ctx, c, project)
	if err != nil {
		return err
	}
	sha, err := verifyBase(ctx, path, *base)
	if err != nil {
		return err
	}
	if *base != "" && *base != sha {
		return errors.New("expected a commit SHA")
	}
	if *write {
		remote := peer.Fetch[project]
		if !safeID.MatchString(remote) {
			return errors.New("candidate fetch disabled")
		}
		if _, err := g(ctx, path, "remote", "get-url", remote); err != nil {
			return errors.New("candidate fetch remote unavailable")
		}
	}
	var policy string
	if *models {
		routes, err := checkRoutes(ctx, c)
		if err != nil {
			return err
		}
		policy = routes.Fingerprint
	}
	v, err := verifyPeer(ctx, c, peer, project, sha, origin(ctx, path), policy, "", *write)
	if err != nil {
		return err
	}
	printJSON(v)
	return nil
}
func nodeStdio(ctx context.Context, c Config, op string, raw []byte) error {
	if len(raw) > MaxPayload {
		return errors.New("node request too large")
	}
	if op == "node-probe" {
		v, err := probeNode(ctx, c, raw)
		if err != nil {
			return err
		}
		printJSON(v)
		return nil
	}
	var j dispatch
	if decode(raw, &j) != nil || j.Protocol != Protocol || j.Instance != c.Instance || j.Version != Version {
		return errors.New("node protocol, build or instance mismatch")
	}
	if op == "node-exec" && (j.ModelPolicy != "" || one(j.Task.Action, "", "jcode")) {
		return errors.New("model job requires live worker channel")
	}
	v, err := node(ctx, c, raw, op == "node-receipt")
	if err != nil {
		return err
	}
	printJSON(v)
	return nil
}
