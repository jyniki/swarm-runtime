package routing

import (
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/jyniki/swarm-runtime/internal/modelkit"
	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

type Binding = adapter.Binding
type Status = adapter.Status

func ValidateEndpoint(endpoint string) error {
	invalid := errors.New("expected an HTTPS or loopback HTTP /v1 endpoint")
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(endpoint, "?#%\\") || strings.HasSuffix(u.Host, ":") || !slices.Contains([]string{"/v1", "/v1/"}, u.EscapedPath()) {
		return invalid
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, u.Hostname())) {
		return invalid
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return invalid
		}
	}
	return nil
}
func InitialStatus(endpoints adapter.Endpoints) Status {
	policy := endpoints.Policy()
	initial := func(b adapter.RoutingBinding) Binding {
		return Binding{Agent: b.Agent, Provider: b.Provider, Model: b.Model, Protocol: b.Protocol, Levels: modelkit.Levels(b.Model), Status: "unknown"}
	}
	return Status{Version: policy.Version, Classifier: policy.Classifier, Effort: policy.Effort, Controller: initial(policy.Controller), Worker: initial(policy.Worker)}
}

func ValidEndpoint(endpoint, protocol string) bool {
	switch protocol {
	case "responses", "chat/completions":
		return ValidateEndpoint(endpoint) == nil
	case "messages":
		return modelkit.ValidMessagesEndpoint(endpoint)
	}
	return false
}
