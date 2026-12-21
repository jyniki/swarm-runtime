package protocol_test

import (
	"errors"
	"testing"

	"github.com/jyniki/swarm-runtime/pkg/protocol"
)

func TestClassifyErrorKeepsStableCodes(t *testing.T) {
	for _, tc := range []struct {
		message, code string
	}{
		{"protocol or instance mismatch", protocol.CodeContractMismatch},
		{"project identity changed", protocol.CodeProjectIdentity},
		{"stale commander epoch or task revision", protocol.CodeStaleRevision},
		{"goal request budget exhausted", protocol.CodeBudgetExhausted},
		{"delivery hash changed", protocol.CodeDeliveryUnverified},
		{"invalid event cursor", protocol.CodeBadRequest},
		{"unexpected worker failure", protocol.CodeInternal},
	} {
		if got := protocol.ClassifyError(errors.New(tc.message)); got != tc.code {
			t.Fatalf("%q: got %q, want %q", tc.message, got, tc.code)
		}
	}
}
