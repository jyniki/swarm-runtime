package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jyniki/swarm-runtime/internal/plan"
)

type Decision struct {
	Tasks      []plan.Task       `json:"tasks"`
	Accepted   bool              `json:"accepted"`
	Reason     string            `json:"reason"`
	Selections map[string]string `json:"selections"`
}

func Parse(raw []byte) (Decision, error) {
	var d Decision
	s := strings.TrimSpace(string(raw))
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(s, "```json"), "```"), "```"))
	if !json.Valid([]byte(s)) {
		return d, errors.New("commander output: invalid JSON")
	}
	decoder := json.NewDecoder(strings.NewReader(s))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&d); err != nil {
		return Decision{}, fmt.Errorf("commander output: %w", err)
	}
	if strings.TrimSpace(d.Reason) == "" {
		return Decision{}, errors.New("missing decision evidence")
	}
	return d, nil
}
