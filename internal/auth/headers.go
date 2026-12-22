package auth

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"net/http"
	"strings"

	"github.com/jyniki/swarm-runtime/pkg/protocol"
)

func Instance(token string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(token)))[:24] }

func SetProtocol(q *http.Request, id string) {
	q.Header.Set("X-Swarm-Protocol", protocol.Version)
	q.Header.Set("X-Swarm-Instance", id)
}

func Mismatch(h http.Header, instance string) string {
	if len(h.Values("X-Swarm-Protocol")) != 1 || h.Get("X-Swarm-Protocol") != protocol.Version {
		return protocol.CodeContractMismatch
	}
	if len(h.Values("X-Swarm-Instance")) != 1 || h.Get("X-Swarm-Instance") != instance {
		return protocol.CodeInstanceMismatch
	}
	return ""
}

func Authenticate(h http.Header, token string, clients map[string]http.Handler) (http.Handler, bool) {
	if len(h.Values("Origin")) != 0 || len(h.Values("Authorization")) != 1 {
		return nil, false
	}
	value := h.Get("Authorization")
	admin := token != "" && subtle.ConstantTimeCompare([]byte(value), []byte("Bearer "+token)) == 1
	var scoped http.Handler
	if key, ok := strings.CutPrefix(value, "Bearer "); ok {
		d := fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
		for id, handler := range clients {
			if subtle.ConstantTimeCompare([]byte(d), []byte(id)) == 1 {
				scoped = handler
			}
		}
	}
	return scoped, admin || scoped != nil
}
