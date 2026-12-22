// Package adapter defines the public contracts for Swarm agent and model integrations.
package adapter

import (
	"context"
	"errors"
)

const ContractVersion = "swarm-adapter/1"

const (
	Codex  = "codex"
	Jcode  = "jcode"
	Magpie = "magpie"
)

var ErrUnsupportedBindings = errors.New("unsupported adapter contract; use codex, jcode and magpie explicitly")

func ValidateBindings(commander, worker, provider string) error {
	if commander != Codex || worker != Jcode || provider != Magpie {
		return ErrUnsupportedBindings
	}
	return nil
}

type PlanRequest struct {
	Goal       string
	Context    string
	Repository string
	Base       string
	Checks     []string
}

type Task struct {
	ID         string
	Goal       string
	Acceptance string
	Write      []string
	Depends    []string
	Node       string
}

type PlanResponse struct {
	Accepted bool
	Reason   string
	Tasks    []Task
}

type Commander interface {
	Name() string
	Plan(context.Context, PlanRequest) (PlanResponse, error)
	Review(context.Context, PlanRequest) (PlanResponse, error)
}

type WorkerRequest struct {
	TaskID     string
	Goal       string
	Acceptance string
	Write      []string
	Repository string
	Base       string
}

type WorkerResponse struct {
	Status       string
	ChangedFiles []string
	Evidence     []string
	PatchHash    string
	Provider     string
	ServedModel  string
	RequestID    string
}

type Worker interface {
	Name() string
	Execute(context.Context, WorkerRequest) (WorkerResponse, error)
	Cancel(context.Context, string) error
}

type ProviderRequest struct {
	Model     string
	Input     []byte
	Effort    string
	RequestID string
}

type ProviderResponse struct {
	Output           []byte
	Provider         string
	RequestedModel   string
	ServedModel      string
	RequestedEffort  string
	ClassifierEffort string
	SentEffort       string
	EffectiveEffort  string
	RequestID        string
}

type Provider interface {
	Name() string
	Probe(context.Context) error
	Generate(context.Context, ProviderRequest) (ProviderResponse, error)
	Cancel(context.Context, string) error
}
