package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/jyniki/swarm-runtime/internal/plan"
)

type Decision struct {
	Preserve   []string          `json:"preserve,omitempty"`
	Tasks      []plan.Task       `json:"tasks"`
	Accepted   bool              `json:"accepted"`
	Reason     string            `json:"reason"`
	Selections map[string]string `json:"selections"`
}

func Parse(raw []byte) (Decision, error) {
	var d Decision
	s := strings.TrimSpace(string(raw))
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(s, "```json"), "```"), "```"))
	data := []byte(s)
	if !utf8.Valid(data) || !json.Valid(data) {
		return d, errors.New("commander output: invalid JSON")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&d); err != nil {
		return Decision{}, fmt.Errorf("commander output: %w", err)
	}
	if !validFields(json.NewDecoder(bytes.NewReader(data)), "decision") {
		return Decision{}, errors.New("commander output: incomplete or ambiguous decision")
	}
	if strings.TrimSpace(d.Reason) == "" {
		return Decision{}, errors.New("missing decision evidence")
	}
	for _, task := range d.Tasks {
		if task.Write == nil || task.Depends == nil {
			return Decision{}, errors.New("commander output: explicit write and depends arrays required")
		}
	}
	if len(d.Preserve) == 0 {
		d.Preserve = nil
	}
	return d, nil
}

func validFields(decoder *json.Decoder, field string) bool {
	token, err := decoder.Token()
	if err != nil || token == nil {
		return false
	}
	switch token {
	case json.Delim('{'):
		seen := make(map[string]bool)
		for decoder.More() {
			token, err := decoder.Token()
			key, ok := token.(string)
			if err != nil || !ok || seen[key] || field != "selections" && !lowerASCII(key) {
				return false
			}
			seen[key] = true
			if !validFields(decoder, key) {
				return false
			}
		}
		if field == "decision" && !(seen["accepted"] && seen["reason"] && seen["tasks"] && seen["selections"]) {
			return false
		}
	case json.Delim('['):
		for decoder.More() {
			if !validFields(decoder, "") {
				return false
			}
		}
	default:
		return true
	}
	_, err = decoder.Token()
	return err == nil
}

func lowerASCII(key string) bool {
	for _, r := range key {
		if r < 'a' || r > 'z' {
			return false
		}
	}
	return true
}
