package client

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"unicode/utf8"

	"github.com/jyniki/swarm-runtime/pkg/adapter"
	"github.com/jyniki/swarm-runtime/pkg/protocol"
)

var (
	healthKey = regexp.MustCompile(`^[a-z_]+$`)
	ownerID   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,95}$`)
	bootID    = regexp.MustCompile(`^[0-9a-f]{24}$`)
)

type adminHealth struct {
	Protocol     string                `json:"protocol"`
	Version      string                `json:"version"`
	Instance     string                `json:"instance"`
	Capabilities []string              `json:"capabilities"`
	Adapters     adapter.Bindings      `json:"adapters"`
	Policy       adapter.RoutingPolicy `json:"routing_policy"`
	Workers      *uint64               `json:"workers"`
	Running      *bool                 `json:"running"`
	Coordinator  struct {
		Owner      string `json:"owner"`
		Generation uint64 `json:"generation"`
		BootID     string `json:"boot_id"`
	} `json:"coordinator"`
}

func validAdminHealth(data []byte, instance string) bool {
	var h adminHealth
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if !utf8.Valid(data) || dec.Decode(&h) != nil || dec.Decode(new(any)) != io.EOF || !unambiguousHealth(json.NewDecoder(bytes.NewReader(data))) {
		return false
	}
	caps := make(map[string]bool, len(h.Capabilities))
	for _, name := range h.Capabilities {
		if caps[name] {
			return false
		}
		caps[name] = true
	}
	c := h.Coordinator
	return h.Protocol == protocol.Version && h.Version == protocol.RuntimeVersion && h.Instance == instance && caps["admin"] &&
		h.Workers != nil && h.Running != nil && c.Generation > 0 && ownerID.MatchString(c.Owner) && bootID.MatchString(c.BootID) &&
		h.Adapters.Validate() == nil && h.Policy.Validate() == nil
}

func unambiguousHealth(dec *json.Decoder) bool {
	value, err := dec.Token()
	if err != nil || value == nil {
		return false
	}
	if value != json.Delim('{') && value != json.Delim('[') {
		return true
	}
	seen := make(map[string]bool)
	for dec.More() {
		if value == json.Delim('{') {
			token, err := dec.Token()
			key, ok := token.(string)
			if err != nil || !ok || !healthKey.MatchString(key) || seen[key] {
				return false
			}
			seen[key] = true
		}
		if !unambiguousHealth(dec) {
			return false
		}
	}
	_, err = dec.Token()
	return err == nil
}
