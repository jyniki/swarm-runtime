// Package adapter defines the public contracts for Swarm agent and model integrations.
package adapter

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
)

const ContractVersion = "swarm-adapter/1"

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

func (b Bindings) Validate() error {
	return ValidateBindings(b.Commander, b.Worker, b.Provider)
}

func ValidateBindings(commander, worker, provider string) error {
	if commander != Codex || worker != Jcode || provider != Native {
		return ErrUnsupportedBindings
	}
	return nil
}

const (
	ControllerGroup = "group/swarm-controller"
	WorkerGroup     = "group/swarm-worker"
	PolicyVersion   = "native/2"
)

var modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]*(/[A-Za-z0-9][A-Za-z0-9._:-]*)+$`)

func ValidModel(name string) bool {
	provider, id, ok := strings.Cut(name, "/")
	return ok && len(name) <= 128 && !strings.EqualFold(provider, "group") && id != "unknown" && modelName.MatchString(name)
}

type RoutingPolicy struct {
	Version         string `json:"policy_version"`
	ControllerGroup string `json:"controller_group"`
	ControllerModel string `json:"controller_model"`
	WorkerGroup     string `json:"worker_group"`
	WorkerModel     string `json:"worker_model"`
	Classifier      string `json:"classifier"`
	Routing         string `json:"routing"`
	Stays           string `json:"stays"`
	Effort          string `json:"effort"`
}

func (e Endpoints) Policy() RoutingPolicy {
	if e == (Endpoints{}) {
		e.ControllerModel, e.WorkerModel, e.ClassifierModel = "unknown", "unknown", "unknown"
	}
	return RoutingPolicy{Version: PolicyVersion, ControllerGroup: ControllerGroup, ControllerModel: e.ControllerModel, WorkerGroup: WorkerGroup, WorkerModel: e.WorkerModel, Classifier: e.ClassifierModel, Routing: "order", Stays: "turn", Effort: "auto"}
}

func (e Endpoints) ModelsConfigured() bool {
	return ValidModel(e.ControllerModel) && ValidModel(e.WorkerModel) && ValidModel(e.ClassifierModel)
}

func (p RoutingPolicy) Validate() error {
	if p == (Endpoints{}).Policy() {
		return nil
	}
	e := Endpoints{ControllerModel: p.ControllerModel, WorkerModel: p.WorkerModel, ClassifierModel: p.Classifier}
	if !e.ModelsConfigured() || p != e.Policy() {
		return errors.New("invalid native routing policy")
	}
	return nil
}

type DecisionRequest struct {
	Directory, Catalog, Group, Relay, Token, Prompt string
}

type Commander interface {
	Name() string
	Decide(context.Context, DecisionRequest) ([]byte, error)
}

type WorkerRequest struct {
	Directory, Home, Tools, Goal, Acceptance string
	Instructions, Evidence, Write            []string
}

type WorkerResponse struct {
	Text, Session string
}

type Worker interface {
	Name() string
	Execute(context.Context, WorkerRequest) (WorkerResponse, error)
}

type Endpoints struct {
	ControllerModel string `json:"controller_model"`
	WorkerModel     string `json:"worker_model"`
	ClassifierModel string `json:"classifier_model"`
	Controller      string `json:"controller"`
	Worker          string `json:"worker"`
	Classifier      string `json:"classifier"`
}
type Decision struct{ Target, Sent, Model string }
type ProviderRequest struct {
	Task, PreviousTarget   string
	Group, Session, Accept string
	Payload                []byte
}

type Provider interface {
	Name() string
	Probe(context.Context) (Status, []Probe, error)
	Generate(context.Context, ProviderRequest) (*http.Response, Decision, error)
}

type Binding struct {
	Group  string   `json:"group"`
	Model  string   `json:"expected_model"`
	Levels []string `json:"reasoning_levels"`
	Status string   `json:"status"`
}
type Status struct {
	Version              string  `json:"provider_version"`
	Classifier           string  `json:"classifier"`
	ClassifierConfigured bool    `json:"classifier_configured"`
	Routing              string  `json:"routing"`
	Stays                string  `json:"stays"`
	Effort               string  `json:"effort"`
	Controller           Binding `json:"controller"`
	Worker               Binding `json:"worker"`
	Fingerprint          string  `json:"policy_fingerprint,omitempty"`
}

type Probe struct {
	Stage  string `json:"stage"`
	Code   string `json:"code"`
	Millis int64  `json:"elapsed_ms"`
}
