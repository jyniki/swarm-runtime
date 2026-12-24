package adapter

import (
	"encoding/json"
	"testing"
)

func TestBindingWireContract(t *testing.T) {
	for _, raw := range []string{`{}`, `{"commander":"codex","worker":"jcode"}`, `{"commander":"codex","worker":"jcode","provider":"unknown"}`} {
		var b Bindings
		if err := json.Unmarshal([]byte(raw), &b); err != nil || b.Validate() == nil {
			t.Fatal(raw, err)
		}
	}
}

func TestValidateBindings(t *testing.T) {
	if err := ValidateBindings(Codex, Jcode, Native); err != nil {
		t.Fatal(err)
	}
	for _, values := range [][3]string{{"claude", Jcode, Native}, {Codex, "aider", Native}, {Codex, Jcode, "ollama"}} {
		if err := ValidateBindings(values[0], values[1], values[2]); err == nil {
			t.Fatalf("accepted unsupported bindings %v", values)
		}
	}
}
