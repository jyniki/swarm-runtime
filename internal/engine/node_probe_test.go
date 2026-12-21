package engine

import (
	"context"
	"testing"

	"github.com/jyniki/swarm-runtime/internal/auth"
)

func TestNodeProbeMatchesProjectBaseline(t *testing.T) {
	c, repo := fixture(t)
	ctx := context.Background()
	c.Instance = auth.Instance("probe")
	_, err := g(ctx, repo, "remote", "add", "origin", "https://example.invalid/swarm/probe")
	must(t, err)
	base, err := verifyBase(ctx, repo, "")
	must(t, err)
	originHash := origin(ctx, repo)
	q := probeRequest{Protocol: Protocol, Version: Version, Nonce: uid(), Project: "sample", Base: base, Origin: originHash}
	out, err := probeNode(ctx, c, jsonBytes(q))
	must(t, err)
	if out.Error != "" || out.Protocol != Protocol || out.Version != Version || out.Base != base || out.Origin != originHash || out.Engine != "go" || out.Challenge != digest(jsonBytes(q)) {
		t.Fatal(out)
	}
	q.Base = string(make([]byte, 64))
	if _, err = probeNode(ctx, c, jsonBytes(q)); err == nil {
		t.Fatal("invalid baseline accepted")
	}
	q.Base = base
	q.Origin = digest([]byte("other"))
	out, err = probeNode(ctx, c, jsonBytes(q))
	must(t, err)
	if out.Error == "" {
		t.Fatal("origin mismatch accepted")
	}
}
func TestNodeStdioRejectsUnboundInstance(t *testing.T) {
	c, _ := fixture(t)
	c.Instance = auth.Instance("probe")
	job := dispatch{Protocol: Protocol, Version: Version, Instance: auth.Instance("other"), ID: uid(), Run: uid(), Project: "sample"}
	if err := nodeStdio(context.Background(), c, "node-exec", jsonBytes(job)); err == nil {
		t.Fatal("foreign node instance accepted")
	}
}
