package routing

import (
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

const (
	ControllerGroup = adapter.ControllerGroup
	WorkerGroup     = adapter.WorkerGroup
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
func Effort(group, target string) (string, error) {
	i := slices.Index(ControllerLevels(), target)
	if i >= 0 {
		switch group {
		case ControllerGroup:
			return target, nil
		case WorkerGroup:
			return []string{"low", "high", "high", "max"}[i], nil
		}
	}
	return "", errors.New("invalid route decision")
}
func InitialStatus(endpoints adapter.Endpoints) Status {
	policy := endpoints.Policy()
	return Status{
		Version: policy.Version, Classifier: policy.Classifier, Routing: policy.Routing, Stays: policy.Stays, Effort: policy.Effort,
		Controller: Binding{Group: ControllerGroup, Model: policy.ControllerModel, Levels: ControllerLevels(), Status: "unknown"},
		Worker:     Binding{Group: WorkerGroup, Model: policy.WorkerModel, Levels: []string{"low", "high", "max"}, Status: "unknown"},
	}
}

func ControllerLevels() []string { return []string{"low", "medium", "high", "xhigh"} }
