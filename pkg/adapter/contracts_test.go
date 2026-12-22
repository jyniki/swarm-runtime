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
