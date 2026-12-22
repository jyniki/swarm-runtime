package adapter

import (
	"reflect"
	"testing"
)

func TestContractVersionAndDefaultShapes(t *testing.T) {
	if ContractVersion != "swarm-adapter/1" {
		t.Fatalf("unexpected contract version %q", ContractVersion)
	}
	for _, typ := range []reflect.Type{
		reflect.TypeOf((*Commander)(nil)).Elem(),
		reflect.TypeOf((*Worker)(nil)).Elem(),
		reflect.TypeOf((*Provider)(nil)).Elem(),
	} {
		if typ.Kind() != reflect.Interface {
			t.Fatalf("adapter contract %s must be an interface", typ)
		}
	}
}

func TestValidateBindings(t *testing.T) {
	if err := ValidateBindings(Codex, Jcode, Magpie); err != nil {
		t.Fatal(err)
	}
	for _, values := range [][3]string{{"claude", Jcode, Magpie}, {Codex, "aider", Magpie}, {Codex, Jcode, "ollama"}} {
		if err := ValidateBindings(values[0], values[1], values[2]); err == nil {
			t.Fatalf("accepted unsupported bindings %v", values)
		}
	}
}
