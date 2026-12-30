// Package adapter defines the public contracts for Swarm agent, provider and model integrations.
package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
)

const ContractVersion = "swarm-adapter/5"

const (
	Codex  = "codex"
	Jcode  = "jcode"
	Native = "native"
)

var ErrUnsupportedBindings = errors.New("unsupported adapter contract; use codex, jcode and native explicitly")

type Bindings struct {
	Commander string `json:"commander"`
	Worker    string `json:"worker"`
	Provider  string `json:"provider"`
}

func (b Bindings) Validate() error { return ValidateBindings(b.Commander, b.Worker, b.Provider) }
func ValidateBindings(commander, worker, provider string) error {
	if commander != Codex || worker != Jcode || provider != Native {
		return ErrUnsupportedBindings
	}
	return nil
}

const (
	PolicyVersion = "native/8"
	TaskPolicy    = "swarm/task-v3"
)

var modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]*(/[A-Za-z0-9][A-Za-z0-9._:-]*)+$`)

func ValidModel(name string) bool {
	provider, id, ok := strings.Cut(name, "/")
	return ok && len(name) <= 128 && !strings.EqualFold(provider, "unknown") && !strings.EqualFold(provider, "group") && id != "unknown" && modelName.MatchString(name)
}
func ModelProvider(name string) string {
	if !ValidModel(name) {
		return "unknown"
	}
	provider, _, _ := strings.Cut(name, "/")
	return provider
}

type RoutingBinding struct {
	Agent    string `json:"agent"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Protocol string `json:"protocol"`
}
type RoutingPolicy struct {
	Version    string         `json:"policy_version"`
	Controller RoutingBinding `json:"controller"`
	Worker     RoutingBinding `json:"worker"`
	Classifier string         `json:"classifier"`
	Effort     string         `json:"effort"`
}

type Agent struct {
	Name, Stage string
}

func Executor(name string) (Agent, error) {
	switch name {
	case Codex:
		return Agent{Codex, "controller"}, nil
	case Jcode:
		return Agent{Jcode, "worker"}, nil
	}
	return Agent{}, ErrUnsupportedBindings
}

func ValidBinding(agent, model, protocol string) bool {
	if !ValidModel(model) {
		return false
	}
	switch agent {
	case Codex:
		return protocol == "responses"
	case Jcode:
		return protocol == "responses" || protocol == "chat/completions" || protocol == "messages" && ModelProvider(model) == "deepseek"
	}
	return false
}

func (e Endpoints) Policy() RoutingPolicy {
	return RoutingPolicy{
		Version: PolicyVersion, Classifier: TaskPolicy, Effort: "auto",
		Controller: modelBinding(Codex, e.ControllerModel, e.ControllerProtocol),
		Worker:     modelBinding(Jcode, e.WorkerModel, e.WorkerProtocol),
	}
}

func modelBinding(agent, model, protocol string) RoutingBinding {
	if protocol == "" {
		protocol = "unknown"
	}
	if model == "" {
		model = "unknown"
	}
	return RoutingBinding{Agent: agent, Provider: ModelProvider(model), Model: model, Protocol: protocol}
}

func (e Endpoints) ModelsConfigured() bool {
	return ValidBinding(Codex, e.ControllerModel, e.ControllerProtocol) && ValidBinding(Jcode, e.WorkerModel, e.WorkerProtocol)
}

func (p *RoutingPolicy) UnmarshalJSON(data []byte) error {
	type policy RoutingPolicy
	var value policy
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&value); err != nil {
		return err
	}
	*p = RoutingPolicy(value)
	return nil
}

func (p RoutingPolicy) Validate() error {
	if p == (Endpoints{}).Policy() {
		return nil
	}
	e := Endpoints{ControllerModel: p.Controller.Model, WorkerModel: p.Worker.Model, ControllerProtocol: p.Controller.Protocol, WorkerProtocol: p.Worker.Protocol}
	if !e.ModelsConfigured() || p != e.Policy() {
		return errors.New("invalid native routing policy")
	}
	return nil
}

type DecisionRequest struct{ Directory, Catalog, Model, Relay, Token, Prompt string }
type Commander interface {
	Name() string
	Decide(context.Context, DecisionRequest) ([]byte, error)
}
type WorkerRequest struct {
	Directory, Home, Tools, Goal, Acceptance string
	Instructions, Evidence, Write            []string
}
type WorkerResponse struct{ Text, Session string }
type Worker interface {
	Name() string
	Execute(context.Context, WorkerRequest) (WorkerResponse, error)
}
type Endpoints struct {
	ControllerProtocol string `json:"controller_protocol"`
	WorkerProtocol     string `json:"worker_protocol"`
	ControllerModel    string `json:"controller_model"`
	WorkerModel        string `json:"worker_model"`
	Controller         string `json:"controller"`
	Worker             string `json:"worker"`
	ControllerKey      string `json:"controller_key,omitempty"`
	WorkerKey          string `json:"worker_key,omitempty"`
}

// Public returns binding data safe to include in plans, fingerprints and
// receipts. Provider keys stay in runtime configuration.
func (e Endpoints) Public() Endpoints {
	e.ControllerKey = ""
	e.WorkerKey = ""
	return e
}

type Decision struct{ Target, Mapped, Sent, Model, Reason string }
type ProviderRequest struct {
	Target, Reason, Agent, Model, Session, Accept string
	Payload                                       []byte
}
type Provider interface {
	Name() string
	Probe(context.Context) (Status, []Probe, error)
	Generate(context.Context, ProviderRequest) (*http.Response, Decision, error)
}
type Binding struct {
	Agent    string   `json:"agent"`
	Provider string   `json:"provider"`
	Model    string   `json:"expected_model"`
	Protocol string   `json:"protocol"`
	Levels   []string `json:"reasoning_levels"`
	Status   string   `json:"status"`
}
type Status struct {
	Version     string  `json:"provider_version"`
	Classifier  string  `json:"classifier"`
	Effort      string  `json:"effort"`
	Controller  Binding `json:"controller"`
	Worker      Binding `json:"worker"`
	Fingerprint string  `json:"policy_fingerprint,omitempty"`
}
type Probe struct {
	Stage  string `json:"stage"`
	Code   string `json:"code"`
	Millis int64  `json:"elapsed_ms"`
}
