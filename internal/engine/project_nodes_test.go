package engine

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProjectNodeInspection(t *testing.T) {
	c, repo := fixture(t)
	ctx := t.Context()
	_, err := g(ctx, repo, "remote", "add", "origin", "https://example.invalid/demo.git")
	must(t, err)
	base, err := verifyBase(ctx, repo, "")
	must(t, err)
	c.Providers = idleProviders(t)
	c.Nodes["peer"] = Node{Host: "private-host", Binary: "/private/swarmctl", Projects: []string{"sample"}, Slots: 2, Fetch: map[string]string{"sample": "origin"}}
	c.Nodes["elsewhere"] = Node{Projects: []string{"other"}}
	_, policy := c.workerPolicy("sample")
	grant := &Grant{Client: "studio", Project: "sample", Root: repo, Base: base, Origin: origin(ctx, repo), Control: true, ExecutionMode: "hybrid", NodePolicy: policy}
	d := t.TempDir()
	t.Setenv("PATH", d+":"+os.Getenv("PATH"))
	marker := filepath.Join(d, "called")
	shim := filepath.Join(d, "ssh")
	must(t, os.WriteFile(shim, []byte(`#!/usr/bin/env python3
import json,hashlib,sys,pathlib
assert sys.argv[-1]=='node-probe'
pathlib.Path(__file__).with_name('called').touch()
b=sys.stdin.buffer.read()
q=json.loads(b)
assert q['model_access']=='coordinator' and q['write'] and b'PRIVATE' not in b
v={k:q[k] for k in ('protocol','version','base','origin','model_access','worker_channel','worker_adapter','commander_adapter','provider_profile','model_policy')}
print(json.dumps(dict(v,challenge=hashlib.sha256(b).hexdigest(),instance='aaaaaaaaaaaaaaaaaaaaaaaa',engine='go',os='linux',arch='amd64',candidate_push=True)))
`), 0700))
	query := func(path string) (int, string) {
		t.Helper()
		w := httptest.NewRecorder()
		(&Engine{c: c}).clientAPI([]*Grant{grant}).ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		body := w.Body.String()
		for _, private := range []string{"private-host", "/private/", "PRIVATE_", "elsewhere", repo, "127.0.0.1"} {
			if strings.Contains(body, private) {
				t.Fatal("node details leaked")
			}
		}
		return w.Code, body
	}
	path := "/v1/projects/sample/nodes/peer?base=" + base
	if code, body := query("/v1/projects"); code != 200 || !strings.Contains(body, `"node_access":{"peer":"coordinator"}`) {
		t.Fatal(code, body)
	}
	for _, bad := range []string{path + "0", path + "&base=" + base, path + "&host=other", strings.Replace(path, "peer", "elsewhere", 1), strings.Replace(path, "sample", "other", 1)} {
		if code, _ := query(bad); code < 400 {
			t.Fatal("unbound node checked")
		}
	}
	grant.Control = false
	if code, _ := query(path); code < 400 {
		t.Fatal("read only node checked")
	}
	grant.Control = true
	grant.Client = "multica"
	if code, _ := query(path); code != 404 {
		t.Fatal("node inspection available to a different client")
	}
	grant.Client = "studio"
	peer := c.Nodes["peer"]
	peer.ModelAccess = "direct"
	c.Nodes["peer"] = peer
	if code, _ := query(path); code < 400 {
		t.Fatal("changed model access accepted without a fresh grant")
	}
	peer.ModelAccess = "coordinator"
	c.Nodes["peer"] = peer
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("implicit SSH")
	}
	inspect := func(status string) {
		t.Helper()
		code, body := query(path)
		var row map[string]any
		must(t, json.Unmarshal([]byte(body), &row))
		if code != 200 || row["status"] != status || row["model_access"] != "coordinator" || row["node"] != "peer" || row["base"] != base || row["slots"] != float64(2) || row["candidate_push"] != (status == "ready") || (row["worker_channel"] == "worker/2") != (status == "ready") {
			t.Fatal(code, row)
		}
		_, err := time.Parse(time.RFC3339Nano, row["checked_at"].(string))
		must(t, err)
	}
	inspect("ready")
	peer.Fetch["sample"] = "missing"
	_, grant.NodePolicy = c.workerPolicy("sample")
	inspect("git_unavailable")
	peer.Fetch["sample"] = "origin"
	grant.NodePolicy = policy
	must(t, os.WriteFile(shim, []byte("#!/bin/sh\necho private-host >&2\nexit 1\n"), 0700))
	inspect("unavailable")
	t.Setenv("SWARM_WORKER_KEY", "")
	inspect("model_unavailable")
	_, err = g(ctx, repo, "remote", "remove", "origin")
	must(t, err)
	if code, _ := query(path); code < 400 {
		t.Fatal("changed project still visible")
	}
}
