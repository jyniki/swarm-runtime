package controller

import "testing"

func TestDecisionRequiresOneStrictObject(t *testing.T) {
	good := `{"accepted":true,"reason":"checks passed","tasks":[],"selections":{}}`
	for _, raw := range []string{good, "```json\n" + good + "\n```"} {
		d, err := Parse([]byte(raw))
		if err != nil || !d.Accepted || d.Reason != "checks passed" {
			t.Fatal(err, d)
		}
	}
	for _, raw := range []string{good + good, `{"accepted":true,"reason":"   "}`, `{"accepted":true,"reason":"ok","permission":"write"}`, `null`} {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Errorf("invalid decision accepted: %s", raw)
		}
	}
}
