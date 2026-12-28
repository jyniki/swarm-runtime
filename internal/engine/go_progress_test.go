package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestGoSuiteRepairContinuesWhileFailuresShrink(t *testing.T) {
	c, repo := fixture(t)
	ctx := context.Background()
	must(t, os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.invalid/progress\n\ngo 1.23\n"), 0600))
	must(t, os.WriteFile(filepath.Join(repo, "progress_test.go"), []byte(`package progress
import "testing"
func TestOne(t *testing.T) { if Level < 1 { t.Error("needs one") } }
func TestTwo(t *testing.T) { if Level < 2 { t.Error("needs two") } }
func TestThree(t *testing.T) { if Level < 3 { t.Error("needs three") } }
func TestFour(t *testing.T) { if Level < 4 { t.Error("needs four") } }
`), 0600))
	_, err := g(ctx, repo, "add", "go.mod", "progress_test.go")
	must(t, err)
	_, err = g(ctx, repo, "-c", "user.name=fixture", "-c", "user.email=tests@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "suite")
	must(t, err)
	c.Actions["level"] = []string{"sh", "-c", `n=0; if test -f "$1"; then n=$(cat "$1"); fi; printf 'package progress\nconst Level = %s\n' "$n" > level.go; echo $((n+1)) > "$1"`, "level", filepath.Join(home(), "counter")}
	c.Checks["quiet"] = []string{"sh", "-c", `printf '%3000s' text | tr ' ' x`}
	c.Checks["suite"] = []string{"go", "test", "-json", "./..."}
	q := makeRun(task("level", "level", "level.go"))
	q.Checks = []string{"quiet", "suite"}
	q.Policy = &GoalPolicy{Criteria: []string{"all four tests pass"}, Scope: []string{"level.go"}}
	en := start(t, c)
	r, err := en.create(ctx, q, "suite-progress")
	must(t, err)
	r = waitForRevisions(t, en, r.ID, 5, "ready", "blocked")
	if r.State != "ready" || r.Goal.Repairs != 4 || !r.Goal.Verified || len(r.Goal.Evidence[0].Receipts) != 2 {
		t.Fatalf("state=%s, repairs=%d, reason=%s", r.State, r.Goal.Repairs, r.Reason)
	}
	for i, item := range r.Goal.RepairLog {
		if item.PassedChecks != 1 || item.Action != "replan" || item.Tests == nil || item.Tests.Total != 4 || len(item.Tests.Failed) != 4-i {
			t.Fatal(item)
		}
		previous := *r
		previous.Revision = item.Revision + 1
		if feedback := previous.repairFeedback("plan", "@plan"); !strings.Contains(feedback, "TestFour") || strings.Contains(feedback, "TestOne") && i > 0 {
			t.Fatalf("missing failed test or stale feedback: %.160s", feedback)
		}
	}
	if strings.Contains(r.Summary, "TestOne") || !strings.Contains(r.Summary, "suite: passed") {
		t.Fatal("successful test event stream leaked into summary")
	}
	if dirty, err := gStatus(repo); err != nil || dirty != "" {
		t.Fatal(dirty, err)
	}
}

func TestGoSuiteRejectsIncompleteAndInconsistentResults(t *testing.T) {
	const start = `{"Action":"start","Package":"p"}` + "\n"
	const run = `{"Action":"run","Package":"p","Test":"TestOne"}` + "\n"
	const fail = `{"Action":"fail","Package":"p","Test":"TestOne"}` + "\n"
	const end = `{"Action":"fail","Package":"p"}` + "\n"
	for _, stream := range []string{start + run + fail, start + fail + end, start + run + end, start + run + fail + fail + end,
		start + run + fail + end + start, start + run + fail + end + "{", start + end, start + run + fail + strings.Replace(end, "fail", "pass", 1),
		start + run + fail + end + `{"Action":"build-fail","ImportPath":"p"}` + "\n"} {
		if progress, _ := goFailures("check", []byte(stream)); progress != nil {
			t.Fatal("credited incomplete or contradictory output", stream)
		}
	}
}

func TestGoSuiteIdentityIncludesSkippedAndRemovedTests(t *testing.T) {
	const start = `{"Action":"start","Package":"p"}` + "\n"
	const first = `{"Action":"run","Package":"p","Test":"A"}
{"Action":"output","Package":"p","Test":"A","Output":"file_test.go:77: want 3"}
{"Action":"fail","Package":"p","Test":"A"}
`
	const second = `{"Action":"run","Package":"p","Test":"B"}
{"Action":"pass","Package":"p","Test":"B"}
`
	const end = `{"Action":"fail","Package":"p"}` + "\n"
	best, detail := goFailures("suite", []byte(start+first+second+end))
	if best == nil || !strings.Contains(detail, "want 3") || best.Total != 2 || len(best.Failed) != 1 || best.Failed[0] != 0 {
		t.Fatal(best, detail)
	}
	for _, variant := range []string{"", strings.Replace(second, "pass", "skip", 1), strings.ReplaceAll(second, `"B"`, `"C"`)} {
		other, _ := goFailures("suite", []byte(start+first+variant+end))
		if other == nil || other.Suite == best.Suite {
			t.Fatal("missing or skipped test counted", other)
		}
	}
	reordered, _ := goFailures("suite", []byte(start+second+first+end))
	if reordered == nil || reordered.Suite != best.Suite || reordered.Failed[0] != 0 {
		t.Fatal("order changed identity")
	}
}

func TestFailedCheckMutatingCandidateCannotTriggerReplan(t *testing.T) {
	c, q := goalDemo(t)
	c.Checks["pair"] = []string{"sh", "-c", "echo changed > a; exit 1"}
	en := start(t, c)
	r, err := en.create(context.Background(), q, "mutation")
	must(t, err)
	r = waitFor(t, en, r.ID, "blocked")
	if r.Goal.Repairs != 0 || r.Goal.Verified || !strings.Contains(r.Reason, "mutated") {
		t.Fatal(r.Reason, r.Goal.Repairs)
	}
}

func TestGoBuildFailureIncludesPackageOutput(t *testing.T) {
	out := []byte(`{"Action":"output","Package":"ok","Output":"unrelated\n"}
{"Action":"pass","Package":"ok"}
{"Action":"start","Package":"example.invalid/demo"}
{"Action":"output","Package":"example.invalid/demo","Test":"TestOne","Output":"private\n"}
{"Action":"output","Package":"example.invalid/demo","Output":"# example.invalid/demo\nlevel.go:3: syntax error\n"}
{"Action":"fail","Package":"example.invalid/demo"}
`)
	if got := goBuildFailure(out); got != "# example.invalid/demo\nlevel.go:3: syntax error" {
		t.Fatalf("missing compiler output: %q", got)
	}
}

func TestGoBuildFailureRealCompiler(t *testing.T) {
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.invalid/demo\n\ngo 1.23\n"), 0600))
	must(t, os.WriteFile(filepath.Join(dir, "level.go"), []byte("package demo\nconst Wrong = missingSymbol\n"), 0600))
	must(t, os.WriteFile(filepath.Join(dir, "level_test.go"), []byte("package demo\n"), 0600))
	out, err := execute(context.Background(), dir, baseEnv(), nil, goSuite...)
	if progress, _ := goFailures("suite", out); err == nil || progress != nil {
		t.Fatal(err, progress)
	}
	if got := goBuildFailure(out); !strings.Contains(got, "level.go:2:15: undefined: missingSymbol") {
		t.Fatalf("missing compiler output: %q", got)
	}
}

func TestGoBuildFailureSelectsFailedDependency(t *testing.T) {
	out := []byte(`{"Action":"output","Package":"ok","Output":"` + strings.Repeat("noise", 500) + `"}
{"Action":"pass","Package":"ok"}
{"Action":"build-output","ImportPath":"ok","Output":"irrelevant"}
{"Action":"build-output","ImportPath":"dep","Output":"dep.go:3: ` + strings.Repeat("错", 600) + `"}
{"Action":"build-fail","ImportPath":"dep"}
{"Action":"output","Package":"app","Output":"FAIL app [build failed]"}
{"Action":"fail","Package":"app","FailedBuild":"dep"}
`)
	if got := goBuildFailure(out); !strings.HasPrefix(got, "dep.go:3: 错") || len(got) > 1500 || !utf8.ValidString(got) {
		t.Fatalf("unexpected failure detail: %.80q", got)
	}
}

func TestGoBuildFailureSeparatesTestVariant(t *testing.T) {
	out := []byte(`{"Action":"build-output","ImportPath":"demo","Output":"unrelated warning\n"}
{"Action":"build-output","ImportPath":"demo [demo.test]","Output":"demo_test.go:5: undefined: X\n"}
{"Action":"fail","Package":"demo","FailedBuild":"demo [demo.test]"}
`)
	if got := goBuildFailure(out); got != "demo_test.go:5: undefined: X" {
		t.Fatal(got)
	}
	missing := []byte(`{"Action":"build-output","ImportPath":"demo","Output":"unrelated warning\n"}
{"Action":"output","Package":"demo","Output":"FAIL demo [build failed]\n"}
{"Action":"fail","Package":"demo","FailedBuild":"demo [demo.test]"}
`)
	if got := goBuildFailure(missing); got != "FAIL demo [build failed]" {
		t.Fatal(got)
	}
}
