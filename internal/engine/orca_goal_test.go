package engine

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/jyniki/swarm-runtime/pkg/client"
	"github.com/jyniki/swarm-runtime/pkg/protocol"
)

func TestOrcaLookupDoesNotHideStorageFailure(t *testing.T) {
	c, _ := fixture(t)
	s, err := openStore()
	must(t, err)
	en := &Engine{c: c, store: s, coordinator: coordinatorBoot{Owner: "local", Generation: 1, BootID: uid()}}
	server := httptest.NewServer(en.api("test-local-token"))
	defer server.Close()
	admin, err := client.NewAdmin(server.Listener.Addr().String(), "test-local-token")
	must(t, err)
	path := "orca/" + digest([]byte("test-chat"))
	b, err := admin.Call(t.Context(), path, nil, "")
	s.close()
	must(t, err)
	var result struct{ Bound *bool }
	must(t, json.Unmarshal(b, &result))
	if result.Bound == nil || *result.Bound {
		t.Fatal("empty chat was not identified")
	}
	_, err = admin.Call(t.Context(), path, nil, "")
	var response *client.HTTPError
	if !errors.As(err, &response) || response.Code != protocol.CodeUnavailable {
		t.Fatalf("storage failure should be unavailable, got %v", err)
	}
}

func TestOrcaBindingRequiresAnExplicitUnambiguousAnswer(t *testing.T) {
	for raw, want := range map[string]string{
		`{"bound":false,"id":""}`:          "",
		`{ "id": "run-1", "bound": true }`: "run-1",
	} {
		if id, err := orcaBindingID([]byte(raw)); err != nil || id != want {
			t.Errorf("binding %q: got %q, %v", raw, id, err)
		}
	}
	for _, raw := range []string{
		`{"bound":false}`, `{"id":""}`, `{"bound":false,"id":null}`, `{"bound":null,"id":""}`,
		`{"bound":true,"bound":false,"id":""}`, `{"bound":false,"id":"","id":""}`,
		`{"bound":false,"ID":""}`, `{"bound":false,"id":"","extra":0}`,
		`{"bound":false,"id":"run-1"}`, `{"bound":true,"id":""}`, `{"bound":true,"id":"../other"}`,
		`{"bound":"false","id":""}`, `{"bound":false,"id":0}`, `{"bound":false,"id":""} {}`,
		`["bound",false,"id",""]`, `null`, `{"bound":false,"id":""`,
	} {
		if id, err := orcaBindingID([]byte(raw)); err == nil || id != "" {
			t.Errorf("accepted ambiguous binding %q as %q", raw, id)
		}
	}
}
