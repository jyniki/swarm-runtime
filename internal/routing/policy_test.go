package routing

import (
	"strings"
	"testing"
)

func TestSingleModelGroupInspection(t *testing.T) {
	const group = `  swarm-worker  group/swarm-worker
  routing   order
  stays     turn
  models    1 deepseek/deepseek-flash  DeepSeek · DeepSeek V4.1 Flash
  effort    auto  the classifier picks each turn's reasoning
  classifier jevgo/jev-latest  rates how hard each turn is
  used by jcode`
	b := InitialStatus().Worker
	if !Conforms(group, b) {
		t.Fatal("rejected single-model group with CLI descriptions")
	}
	for _, extra := range []string{"group/swarm-worker group/other", "order rotate", "turn session", "auto high", "jevgo/jev-latest other/classifier", "deepseek/deepseek-flash openai/other", "DeepSeek V4.1 Flash openai/other"} {
		before := extra[:strings.LastIndexByte(extra, ' ')]
		if Conforms(strings.Replace(group, before, extra, 1), b) {
			t.Errorf("accepted ambiguous declaration %s", extra)
		}
	}
}

func TestClassifierMustBeAnExposedModel(t *testing.T) {
	for _, invalid := range []string{
		"models 0 exposed of 1 from models.dev\n  jevgo/jev-latest",
		"models 1 exposed of 1 from models.dev\n  jevgo/other\n  jevgo/jev-latest",
		"models 2 exposed of 2 from models.dev\n  jevgo/jev-latest\n  jevgo/jev-latest",
		"models 1 exposed of 1 from models.dev\n  note jevgo/jev-latest",
	} {
		if ClassifierListed(invalid) {
			t.Errorf("accepted inconsistent classifier list %q", invalid)
		}
	}
	if !ClassifierListed("models 2 exposed of 0 from models.dev\n   jevgo/other\n   jevgo/jev-latest  Jev") {
		t.Fatal("expected the declared classifier among other exposed models")
	}
}

func TestControllerErrorPolicy(t *testing.T) {
	for _, value := range []string{"", "errors magpie", "notes errors pass", "errors pass\nerrors pass", "errors pass\nerrors magpie", "errors pass extra"} {
		if PassesErrors(value) {
			t.Errorf("accepted unverified policy %q", value)
		}
	}
	if !PassesErrors("  errors     pass  sent to the agent as the vendor sent them, asked once\n  models 1 exposed") {
		t.Fatal("rejected Magpie controller error policy")
	}
}

func TestPinnedGateway(t *testing.T) {
	const local = "http://127.0.0.1:3425/v1"
	if err := ValidateGateway(local, ControllerGroup, WorkerGroup); err != nil {
		t.Fatal(err)
	}
	for _, addr := range []string{"https://example.org/v1", local + "?proxy=1", "http://user@localhost/v1", local + "/models"} {
		if ValidateGateway(addr, ControllerGroup, WorkerGroup) == nil {
			t.Error(addr)
		}
	}
	if ValidateGateway(local, WorkerGroup, ControllerGroup) == nil {
		t.Error("accepted reversed groups")
	}
}

func TestProviderFallbackMustBeExplicitlyAbsent(t *testing.T) {
	line := "OpenAI has no fallback · magpie provider fallback openai <provider/model>…"
	if !NoFallback("openai", line+"\n") {
		t.Fatal("missing valid policy")
	}
	for _, text := range []string{"", "OpenAI has no fallback", "notes " + line, line + "\n" + line, line + "\nother/model", "✓ OpenAI falls back to other/model", "DeepSeek has no fallback · magpie provider fallback deepseek <provider/model>…"} {
		if NoFallback("openai", text) {
			t.Fatal("unverified fallback accepted")
		}
	}
}
