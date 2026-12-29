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

func TestDecisionRejectsAmbiguousInstructions(t *testing.T) {
	valid := `{"accepted":true,"reason":"verified","tasks":[],"selections":{}}`
	for _, mutation := range [][2]string{
		{`"accepted":true`, `"accepted":false,"accepted":true`},
		{`"accepted":true`, `"accepted":false,"\u0061ccepted":true`},
		{`"accepted":true`, `"accepted":false,"Accepted":true`},
		{`"accepted":true,`, ``},
		{`"accepted":true`, `"accepted":null`},
		{`"reason":"verified"`, `"reason":"rejected","reason":"verified"`},
		{`"tasks":[]`, `"tasks":[],"tasks":[{"id":"extra"}]`},
		{`"tasks":[]`, `"tasks":[{"id":"a","goal":"read","depends":[]}]`},
		{`"tasks":[]`, `"tasks":[{"id":"b","goal":"write","write":["src"]}]`},
		{`"tasks":[]`, `"tasks":[{"id":"a","depends":[],"write":[],"Write":["src"]}]`},
		{`"tasks":[]`, `"tasks":[{"id":"a","depends":[],"write":[],"write":["src"]}]`},
		{`"tasks":[]`, `"tasks":[{"id":"a","depends":[],"write":[null]}]`},
		{`"tasks":[]`, `"tasks":null`},
		{`"selections":{}`, `"selections":{"group":"A","group":"B"}`},
		{`,"selections":{}`, ``},
		{`"verified"`, "\"\xff\""},
	} {
		input := strings.Replace(valid, mutation[0], mutation[1], 1)
		if d, err := Parse([]byte(input)); err == nil || !reflect.DeepEqual(d, Decision{}) {
			t.Errorf("expected no usable decision for %q", input)
		}
	}
	for _, input := range []string{
		strings.Replace(valid, "true", "false", 1),
		strings.Replace(valid, `{}`, `{"Group":"First","group":"Second"}`, 1),
		strings.Replace(valid, `[]`, `[{"id":"one","goal":"a","write":["a"],"depends":[]},{"id":"two","goal":"b","write":[],"depends":["one"]}]`, 1),
	} {
		if _, err := Parse([]byte(input)); err != nil {
			t.Fatal(err)
		}
	}
}

func FuzzDecisionRoundTrip(f *testing.F) {
	f.Add([]byte(`{"reason":"ok","accepted":true,"tasks":[],"selections":{},"preserve":[]}`))
	f.Add([]byte(`{"reason":"ok","accepted":true,"tasks":[],"selections":{},"preserve":["a"]}`))
	for _, seed := range []string{`{"reason":"ok","accepted":true,"tasks":[],"selections":{}}`, `{"reason":"缺少证据","accepted":false,"tasks":[],"selections":{}}`, `null`, `{"reason":"ok"} {}`} {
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
		if _, err = Parse(append([]byte(`{"accepted":false,`), canonical[1:]...)); err == nil {
			t.Fatal("accepted a duplicate verdict")
		}
	})
}
