package client_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jyniki/swarm-runtime/pkg/client"
	"github.com/jyniki/swarm-runtime/pkg/protocol"
)

const coordinator = `{"owner":"local","generation":1,"boot_id":"aaaaaaaaaaaaaaaaaaaaaaaa"}`

func TestAdminFence(t *testing.T) {
	for _, mode := range []string{"old-runtime", "no-runtime", "future-runtime", "legacy", "extra", "policy", "protocol", "missing", "drift", "instance", "capability", "redirect", "conflict", "lost"} {
		t.Run(mode, func(t *testing.T) {
			var writes atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer demo" || r.Header.Get("X-Swarm-Protocol") != "swarm/6" || r.Header.Get("X-Swarm-Instance") != "2a97516c354b68848cdbd8f5" {
					t.Error("invalid headers")
				}
				if r.URL.Path == "/v1/health" {
					version, id, capability := "swarm/6", r.Header.Get("X-Swarm-Instance"), "admin"
					bindings := `{"commander":"codex","worker":"jcode","provider":"native"}`
					policy := `{"policy_version":"native/7","controller":{"agent":"codex","provider":"demo","model":"demo/plan","protocol":"responses"},"worker":{"agent":"jcode","provider":"demo","model":"demo/task","protocol":"chat/completions"},"classifier":"swarm/task-v2","effort":"auto"}`
					release := fmt.Sprintf(`"version":%q,`, protocol.RuntimeVersion)
					switch mode {
					case "old-runtime":
						release = `"version":"4.0.0-alpha.5",`
					case "future-runtime":
						release = `"version":"4.0.0-alpha.8",`
					case "no-runtime":
						release = ""
					case "legacy":
						policy = strings.Replace(policy, `"policy_version":"native/7",`, "", 1)
					case "extra":
						policy = strings.Replace(policy, `"agent":`, `"alias":"test","agent":`, 1)
					case "policy":
						policy = strings.Replace(policy, "auto", "high", 1)
					case "missing":
						bindings = `null`
					case "drift":
						bindings = strings.Replace(bindings, "native", "ollama", 1)
					case "protocol":
						version = "swarm/4"
					case "instance":
						id = "another"
					case "capability":
						capability = "turns"
					case "redirect":
						http.Redirect(w, r, "/outside", http.StatusFound)
						return
					}
					fmt.Fprintf(w, `{%s"protocol":%q,"instance":%q,"capabilities":[%q],"adapters":%s,"routing_policy":%s,"coordinator":%s,"running":true,"workers":0}`, release, version, id, capability, bindings, policy, coordinator)
					return
				}
				writes.Add(1)
				if r.Method != "POST" || r.URL.Path != "/v1/runs/r/commands" || r.Header.Get("Idempotency-Key") != "edit" {
					t.Error("wrong dispatch")
				}
				if mode == "lost" {
					panic(http.ErrAbortHandler)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(409)
				_, _ = w.Write([]byte(`{"error":"conflict","code":"conflict"}`))
			}))
			defer srv.Close()
			c, err := client.NewAdmin(srv.Listener.Addr().String(), "demo")
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.Call(t.Context(), "runs/r/commands", protocol.Command{Op: "pause"}, "edit")
			var status *client.HTTPError
			switch mode {
			case "conflict":
				if writes.Load() != 1 || !errors.As(err, &status) || status.StatusCode != 409 || status.Code != protocol.CodeConflict || !strings.HasPrefix(err.Error(), "HTTP 409:") {
					t.Fatal(err, writes.Load())
				}
			case "lost":
				if writes.Load() != 1 || err == nil {
					t.Fatal(err, writes.Load())
				}
			default:
				if err == nil || writes.Load() != 0 {
					t.Fatal(err, writes.Load())
				}
			}
		})
	}
}

func TestAdminRejectsMixedOrIncompleteHealthBeforeReadOrWrite(t *testing.T) {
	health := fmt.Sprintf(`{"protocol":"swarm/6","version":%q,"instance":"2a97516c354b68848cdbd8f5","capabilities":["admin","runs"],"adapters":{"commander":"codex","worker":"jcode","provider":"native"},"routing_policy":{"policy_version":"native/7","controller":{"agent":"codex","provider":"demo","model":"demo/plan","protocol":"responses"},"worker":{"agent":"jcode","provider":"demo","model":"demo/task","protocol":"chat/completions"},"classifier":"swarm/task-v2","effort":"auto"},"coordinator":%s,"running":true,"workers":0}`, protocol.RuntimeVersion, coordinator)
	for _, change := range [][2]string{
		{`"running":true,`, ``}, {`"running":true`, `"running":null`},
		{`"workers":0`, `"workers":-1`}, {`,"workers":0`, ``},
		{`"workers":0`, `"workers":0,"demo":false`},
		{`"admin","runs"`, `"admin","admin"`},
		{`"admin","runs"`, `"admin",null`},
		{`"commander":`, `"extra":"retired","commander":`},
		{`"commander":`, `"Commander":`},
		{`"agent":"codex"`, `"agent":"other","agent":"codex"`},
		{`"generation":1`, `"generation":0`}, {`"owner":"local"`, `"owner":""`},
		{`"generation":1`, `"generation":1,"extra":true`},
		{`"aaaaaaaaaaaaaaaaaaaaaaaa"`, `"abc"`},
		{`"coordinator":` + coordinator + `,`, ``},
	} {
		t.Run(change[0]+"=>"+change[1], func(t *testing.T) {
			invalid := strings.Replace(health, change[0], change[1], 1)
			if invalid == health {
				t.Fatal("test mutation not applied")
			}
			var reads, business atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/v1/health" {
					business.Add(1)
					return
				}
				reads.Add(1)
				fmt.Fprint(w, invalid)
			}))
			defer srv.Close()
			c, err := client.NewAdmin(srv.Listener.Addr().String(), "demo")
			if err != nil {
				t.Fatal(err)
			}
			for _, payload := range []any{nil, protocol.Command{Op: "pause"}} {
				if _, err = c.Call(t.Context(), "runs", payload, "demo"); !errors.Is(err, client.ErrContract) {
					t.Errorf("expected contract error, received %v", err)
				}
			}
			if reads.Load() != 2 || business.Load() != 0 {
				t.Errorf("health=%d business=%d", reads.Load(), business.Load())
			}
		})
	}
}

func TestRejectInvalidAddresses(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:81@example.invalid", "127.0.0.1:80/other", "example.invalid:80", "127.0.0.1:0"} {
		if _, err := client.NewAdmin(addr, "demo"); err == nil {
			t.Error(addr)
		}
	}
}
