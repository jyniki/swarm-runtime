package auth

import (
	"net/http"
	"testing"
)

func TestRejectAmbiguousHeaders(t *testing.T) {
	q, _ := http.NewRequest("GET", "http://127.0.0.1/v1/health", nil)
	SetProtocol(q, "instance")
	q.Header.Set("Authorization", "Bearer demo")
	if _, ok := Authenticate(q.Header, "demo", nil); !ok || Mismatch(q.Header, "instance") != "" {
		t.Fatal("valid handshake refused")
	}
	for _, key := range []string{"Origin", "Authorization", "X-Swarm-Instance", "X-Swarm-Protocol"} {
		h := q.Header.Clone()
		h.Add(key, h.Get(key))
		if _, ok := Authenticate(h, "demo", nil); ok && Mismatch(h, "instance") == "" {
			t.Error(key)
		}
	}
}
