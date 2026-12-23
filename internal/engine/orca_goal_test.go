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
	en := &Engine{c: c, store: s}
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
