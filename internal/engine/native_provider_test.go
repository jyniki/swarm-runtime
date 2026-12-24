package engine

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

func TestNativeClassificationBoundary(t *testing.T) {
	for _, tc := range []struct {
		reply string
		valid bool
	}{
		{`{"choices":[{"message":{"content":"2"}}]}`, true},
		{`{"choices":[{"message":{"content":"2"}}],"error":{"code":"failed"}}`, false},
		{`{"choices":[{"message":{"content":"3"},"finish_reason":"length"}]}`, false},
		{`{"model":"different","choices":[{"message":{"content":"3"}}]}`, false},
		{`{"choices":[{"message":{"content":"4"}},{"message":{"content":"3"}}]}`, false},
		{`{"choices":[{"message":{"content":"4"}}]} {}`, false},
		{`{"choices":[{"message":{"content":"1"}}]}` + strings.Repeat(" ", 1<<17), false},
		{`redirect`, false},
	} {
		var generations atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			var body map[string]any
			if json.Unmarshal(raw, &body) != nil {
				t.Error("bad JSON")
				return
			}
			if body["model"] == "ranker:v2" {
				if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer classification" || strings.Contains(string(raw), "private tool output") || !strings.Contains(string(raw), "task summary") {
					t.Error("classifier boundary")
				}
				if tc.reply == "redirect" {
					http.Redirect(w, r, "/leak", 307)
					return
				}
				io.WriteString(w, tc.reply)
				return
			}
			generations.Add(1)
			if r.Header.Get("Authorization") != "Bearer worker" || body["model"] != "nested/worker-v2" || body["reasoning_effort"] != "high" || body["reasoning"] != nil {
				t.Error("wrong worker route")
			}
			fmt.Fprint(w, `{"model":"nested/worker-v2"}`)
		}))
		t.Setenv("SWARM_CONTROLLER_KEY", "controller")
		t.Setenv("SWARM_CLASSIFIER_KEY", "classification")
		t.Setenv("SWARM_WORKER_KEY", "worker")
		c := defaults()
		base := server.URL + "/v1"
		c.Providers = adapter.Endpoints{ControllerModel: "demo/boss", WorkerModel: "demo/nested/worker-v2", ClassifierModel: "demo/ranker:v2", Controller: base, Classifier: base, Worker: base}
		reg, err := c.registry()
		if err != nil {
			t.Fatal(err)
		}
		res, d, err := reg.provider.Generate(t.Context(), adapter.ProviderRequest{Group: adapter.WorkerGroup, Session: "turn", Task: "task summary", Payload: []byte(`{"model":"group/swarm-worker","messages":[{"role":"user","content":"private tool output"}],"reasoning":{"effort":"max"}}`)})
		if res != nil {
			res.Body.Close()
		}
		server.Close()
		if tc.valid {
			if err != nil || d.Model != "demo/nested/worker-v2" || d.Target != "medium" || d.Sent != "high" || generations.Load() != 1 {
				t.Fatalf("bad decision: %+v %v", d, err)
			}
		} else if err == nil || generations.Load() != 0 || d.Sent != "" {
			t.Fatal("invalid classifier allowed generation")
		}
	}
}
