package routing

import (
	"errors"
	"net/url"
	"slices"
	"strings"

	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

const (
	ControllerGroup = adapter.ControllerGroup
	WorkerGroup     = adapter.WorkerGroup
	ControllerModel = adapter.ControllerModel
	WorkerModel     = adapter.WorkerModel
	Classifier      = adapter.Classifier
)

// Only externally managed groups may be used. Never create one, modify a
// provider, or resolve a model from the user's personal CLI settings.
func ValidateGateway(endpoint, controller, worker string) error {
	u, e := url.Parse(endpoint)
	if e != nil || !slices.Contains([]string{"http", "https"}, u.Scheme) || u.User != nil || !slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, u.Hostname()) || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || !slices.Contains([]string{"/v1", "/v1/"}, u.EscapedPath()) {
		return errors.New("Magpie must be a loopback /v1 endpoint")
	}
	if worker != WorkerGroup || controller != ControllerGroup {
		return errors.New("required Magpie bindings: " + ControllerGroup + " and " + WorkerGroup)
	}
	return nil
}

type Binding = adapter.Binding
type Status = adapter.Status

// Magpie currently offers human-readable group inspection. Fail closed on any
// unrecognized routing line, extra member, fixed effort or fallback classifier.
func Conforms(text string, b Binding) bool {
	policy := adapter.CurrentPolicy()
	fields := map[string]string{"routing": policy.Routing, "stays": policy.Stays, "effort": policy.Effort, "classifier": policy.Classifier}
	header, model := false, false
	for _, line := range strings.Split(text, "\n") {
		row := strings.Fields(line)
		if len(row) == 0 {
			continue
		}
		if len(row) < 2 {
			return false
		}
		switch row[0] {
		case strings.TrimPrefix(b.Group, "group/"):
			if header || row[1] != b.Group {
				return false
			}
			header = true
		case "models":
			if model || len(row) < 3 || row[1] != "1" || row[2] != b.Model {
				return false
			}
			model = true
		case "used":
			if row[1] != "by" {
				return false
			}
		default:
			if fields[row[0]] != row[1] {
				return false
			}
			delete(fields, row[0])
		}
	}
	return header && model && len(fields) == 0
}

func InitialStatus() Status {
	policy := adapter.CurrentPolicy()
	return Status{
		Classifier: policy.Classifier, Routing: policy.Routing, Stays: policy.Stays, Effort: policy.Effort,
		Controller: Binding{Group: ControllerGroup, Model: ControllerModel, Status: "unknown"},
		Worker:     Binding{Group: WorkerGroup, Model: WorkerModel, Status: "unknown"},
	}
}
