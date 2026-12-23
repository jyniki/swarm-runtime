package controller

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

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

func FuzzDecisionRoundTrip(f *testing.F) {
	for _, seed := range []string{`{"reason":"ok","accepted":true,"tasks":[]}`, `{"reason":"缺少证据","accepted":false}`, `null`, `{"reason":"ok"} {}`} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		d, err := Parse(raw)
		if err != nil {
			return
		}
		if strings.TrimSpace(d.Reason) == "" {
			t.Fatal("decision has no evidence")
		}
		canonical, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		got, err := Parse(canonical)
		if err != nil || !reflect.DeepEqual(got, d) {
			t.Fatal("decision changed on re-encoding", err)
		}
		if _, err = Parse(append(canonical, []byte(` {}`)...)); err == nil {
			t.Fatal("accepted two decisions")
		}
	})
}
