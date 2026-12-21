package routing

import (
	"errors"
	"net/url"
	"slices"
	"strings"
)

const (
	ControllerGroup = "group/swarm-controller"
	WorkerGroup     = "group/swarm-worker"
	ControllerModel = "openai/gpt-6.3-astra"
	WorkerModel     = "deepseek/deepseek-flash"
	Classifier      = "jevgo/jev-latest"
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

type Binding struct {
	Group  string   `json:"group"`
	Model  string   `json:"expected_model"`
	Levels []string `json:"reasoning_levels"`
	Status string   `json:"status"`
}
type Status struct {
	Version       string  `json:"magpie_cli_version"`
	Classifier    string  `json:"classifier"`
	JevConfigured bool    `json:"classifier_configured"`
	Routing       string  `json:"routing"`
	Stays         string  `json:"stays"`
	Effort        string  `json:"effort"`
	Controller    Binding `json:"controller"`
	Worker        Binding `json:"worker"`
	Fingerprint   string  `json:"policy_fingerprint,omitempty"`
}

// Magpie currently offers human-readable group inspection. Fail closed on any
// unrecognized routing line, extra member, fixed effort or fallback classifier.
func Conforms(text string, b Binding) bool {
	fields := map[string]string{"routing": "order", "stays": "turn", "effort": "auto", "classifier": Classifier}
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
	return Status{
		Classifier: Classifier, Routing: "order", Stays: "turn", Effort: "auto",
		Controller: Binding{Group: ControllerGroup, Model: ControllerModel, Status: "unknown"},
		Worker:     Binding{Group: WorkerGroup, Model: WorkerModel, Status: "unknown"},
	}
}
