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

func TestAdminFence(t *testing.T) {
	for _, mode := range []string{"old-runtime", "no-runtime", "future-runtime", "legacy", "policy", "protocol", "missing", "drift", "instance", "capability", "redirect", "conflict", "lost"} {
		t.Run(mode, func(t *testing.T) {
			var writes atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer demo" || r.Header.Get("X-Swarm-Protocol") != "swarm/4" || r.Header.Get("X-Swarm-Instance") != "2a97516c354b68848cdbd8f5" {
					t.Error("invalid headers")
				}
				if r.URL.Path == "/v1/health" {
					version, id, capability := "swarm/4", r.Header.Get("X-Swarm-Instance"), "admin"
					bindings := `{"commander":"codex","worker":"jcode","provider":"native"}`
					policy := `{"policy_version":"native/3","controller_group":"group/swarm-controller","worker_group":"group/swarm-worker","controller_model":"demo/plan","worker_model":"demo/task","classifier":"swarm/task-v1","stays":"turn","effort":"auto","routing":"order"}`
					release := fmt.Sprintf(`"version":%q,`, protocol.RuntimeVersion)
					switch mode {
					case "old-runtime":
						release = `"version":"4.0.0-alpha.2",`
					case "future-runtime":
						release = `"version":"4.0.0-alpha.4",`
					case "no-runtime":
						release = ""
					case "legacy":
						policy = strings.Replace(policy, `"policy_version":"native/3",`, "", 1)
					case "policy":
						policy = strings.Replace(policy, "auto", "high", 1)
					case "missing":
						bindings = `null`
					case "drift":
						bindings = strings.Replace(bindings, "native", "ollama", 1)
					case "protocol":
						version = "swarm/3"
					case "instance":
						id = "another"
					case "capability":
						capability = "turns"
					case "redirect":
						http.Redirect(w, r, "/outside", http.StatusFound)
						return
					}
					fmt.Fprintf(w, `{%s"protocol":%q,"instance":%q,"capabilities":[%q],"adapters":%s,"routing_policy":%s}`, release, version, id, capability, bindings, policy)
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

func TestRejectInvalidAddresses(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:81@example.invalid", "127.0.0.1:80/other", "example.invalid:80", "127.0.0.1:0"} {
		if _, err := client.NewAdmin(addr, "demo"); err == nil {
			t.Error(addr)
		}
	}
}
