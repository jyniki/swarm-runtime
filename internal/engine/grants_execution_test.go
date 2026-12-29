package engine

import (
	"slices"
	"strings"
	"testing"
)

func TestStudioExecutionScope(t *testing.T) {
	cfg := defaults()
	g := Grant{Client: "studio", Project: "demo", Control: true, Root: t.TempDir(), Base: strings.Repeat("a", 40), Origin: strings.Repeat("b", 64), Digest: strings.Repeat("c", 64)}
	check := func(want bool) {
		t.Helper()
		cfg.Grants = []Grant{g}
		if (cfg.validateGrants() == nil) != want {
			t.Fatal("unexpected grant decision", g.Client, g.ExecutionMode)
		}
	}
	check(true)
	g.ExecutionMode = "hybrid"
	check(false)
	peer := Node{Projects: []string{"demo"}, Host: "linux", Binary: "/bin/swarmctl", Slots: 1, Fetch: map[string]string{"demo": "hub"}}
	cfg.Nodes["peer"] = peer
	names, policy := cfg.workerPolicy(g.Project)
	if !slices.Equal(names, []string{"peer"}) {
		t.Fatal(names)
	}
	g.NodePolicy = policy
	check(true)
	g.ExecutionMode = "remote"
	check(true)
	g.Control = false
	check(false)
	g.Control = true
	g.Client = "multica"
	check(false)
	g.Client = "studio"
	cfg.StudioDemo = true
	check(false)
	cfg.StudioDemo = false
	cfg.Nodes["another"] = Node{Projects: []string{"other"}}
	check(true)
	cfg.Nodes["another"] = peer
	check(false)
	delete(cfg.Nodes, "another")
	peer.ModelAccess = "coordinator"
	cfg.Nodes["peer"] = peer
	check(true)
	peer.ModelAccess = "direct"
	cfg.Nodes["peer"] = peer
	check(false)
	peer.ModelAccess = ""
	peer.Host = "other"
	cfg.Nodes["peer"] = peer
	check(false)
	peer.Host = "linux"
	cfg.Nodes["peer"] = peer
	peer.Fetch["demo"] = "another"
	check(false)
}
