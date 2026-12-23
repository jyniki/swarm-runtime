package protocol_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/jyniki/swarm-runtime/pkg/protocol"
)

func TestHTTPErrorEnvelope(t *testing.T) {
	var err protocol.Error
	if json.Unmarshal([]byte(`{"code":"instance_mismatch","error":"wrong instance"}`), &err) != nil || err.Code != protocol.CodeInstanceMismatch || err.Error() != "wrong instance" {
		t.Fatalf("unexpected HTTP error: %+v", err)
	}
	data, e := json.Marshal(err)
	var fields map[string]string
	if e != nil || json.Unmarshal(data, &fields) != nil || len(fields) != 2 || fields["error"] != err.Error() || fields["code"] != err.Code {
		t.Fatalf("unexpected wire format: %s", data)
	}
}

func TestClassifyErrorKeepsStableCodes(t *testing.T) {
	for _, tc := range []struct {
		message, code string
	}{
		{"protocol or instance mismatch", protocol.CodeContractMismatch},
		{"project identity changed", protocol.CodeProjectIdentity},
		{"stale commander epoch or task revision", protocol.CodeStaleRevision},
		{"goal request budget exhausted", protocol.CodeBudgetExhausted},
		{"invalid or excessive goal budget", protocol.CodeBadRequest},
		{"idempotency key reused for different input", protocol.CodeConflict},
		{"delivery hash changed", protocol.CodeDeliveryUnverified},
		{"invalid event cursor", protocol.CodeBadRequest},
		{"unexpected worker failure", protocol.CodeInternal},
	} {
		if got := protocol.ClassifyError(errors.New(tc.message)); got != tc.code {
			t.Fatalf("%q: got %q, want %q", tc.message, got, tc.code)
		}
	}
}
