package workflows

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestWaitReleasePRCIScriptIdentities(t *testing.T) {
	script := readWaitReleasePRCIScript(t)
	for _, want := range []string{
		`"pr-test-build": {"build", "ops-kr01-fork-release"}`,
		`"translator-path-guard": {"ensure-no-translator-changes"}`,
		`"agents-md-guard": {"check-agents-md-changes"}`,
		"head_sha={head_sha}&event=pull_request",
		"validate_release_pr", "bot/release-pr", "RELEASE_MERGE_SHA",
		"--match-head-commit", "main changed after CI", "refusing", "invalid",
		".github/workflows/pr-test-build.yml", ".github/workflows/pr-path-guard.yml",
		".github/workflows/agents-md-guard.yml", "time.monotonic",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("required-check gate missing %q", want)
		}
	}
	for _, forbidden := range []string{"proceed_fallback", "skip-bot-release-pr", "TrustedRunApprover", "/approve", "action_required", "skipped", "WAIT_PR_CI_DECIDE_JSON"} {
		if strings.Contains(script, forbidden) {
			t.Fatalf("gate retains unsafe fallback/approval %q", forbidden)
		}
	}
}

func TestWaitReleasePRCIDecisionTable(t *testing.T) {
	cases := []struct {
		name     string
		state    map[string]string
		timedOut bool
		want     string
	}{
		{"all_real_checks_success", map[string]string{"pr-test-build": "success", "translator-path-guard": "success", "agents-md-guard": "success"}, false, "success"},
		{"failed_rejects", map[string]string{"pr-test-build": "failed", "translator-path-guard": "success", "agents-md-guard": "success"}, false, "reject"},
		{"pending_continues", map[string]string{"pr-test-build": "pending", "translator-path-guard": "success", "agents-md-guard": "success"}, false, "continue"},
		{"missing_continues_then_rejects", map[string]string{"pr-test-build": "missing", "translator-path-guard": "success", "agents-md-guard": "success"}, true, "reject"},
		{"invalid_rejects", map[string]string{"pr-test-build": "invalid", "translator-path-guard": "success", "agents-md-guard": "success"}, false, "reject"},
		{"partial_rejects", map[string]string{"pr-test-build": "success"}, false, "reject"},
		{"empty_rejects", map[string]string{}, true, "reject"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := waitDecision(t, tc.state, tc.timedOut); got != tc.want {
				t.Fatalf("decide = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestWaitReleasePRCIExactHeadAndRepositoryEvidence(t *testing.T) {
	python, errLookup := exec.LookPath("python3")
	if errLookup != nil {
		t.Fatal("python3 required for CI fixture")
	}
	fixture := waitReleasePRCIScriptPath(t) + `
import json
repo = "karlorz/CLIProxyAPI"
sha = "a" * 40
base = "b" * 40
pull = {"number": 12, "state": "open", "draft": False, "head": {"sha": sha, "ref": "bot/release-pr", "repo": {"full_name": repo}}, "base": {"ref": "main", "sha": base, "repo": {"full_name": repo}}}
calls = []
pulls = 0
def api(path):
    global pulls
    calls.append(path)
    if path.endswith("/pulls/12"):
        pulls += 1
        result = dict(pull)
        result["head"] = dict(pull["head"], sha=os.environ.get("WRONG_SHA", sha))
        return result
    if "/actions/runs?" in path:
        return {"total_count": 3, "workflow_runs": [
            {"id": 1, "name": "pr-test-build", "path": ".github/workflows/pr-test-build.yml", "event": "pull_request", "head_branch": "bot/release-pr", "head_sha": sha, "repository": {"full_name": repo}, "head_repository": {"full_name": repo}, "status": "completed", "conclusion": "success", "html_url": "build"},
            {"id": 2, "name": "translator-path-guard", "path": ".github/workflows/pr-path-guard.yml", "event": "pull_request", "head_branch": "bot/release-pr", "head_sha": sha, "repository": {"full_name": repo}, "head_repository": {"full_name": repo}, "status": "completed", "conclusion": "success", "html_url": "translator"},
            {"id": 3, "name": "agents-md-guard", "path": ".github/workflows/agents-md-guard.yml", "event": "pull_request", "head_branch": "bot/release-pr", "head_sha": sha, "repository": {"full_name": repo}, "head_repository": {"full_name": repo}, "status": "completed", "conclusion": "success", "html_url": "agents"}
        ]}
    jobs = {"/1/jobs?per_page=100": ["build", "ops-kr01-fork-release"], "/2/jobs?per_page=100": ["ensure-no-translator-changes"], "/3/jobs?per_page=100": ["check-agents-md-changes"]}
    for suffix, names in jobs.items():
        if suffix in path:
            return {"total_count": len(names), "jobs": [{"name": name, "status": "completed", "conclusion": "success", "html_url": name} for name in names]}
    raise RuntimeError(path)
gh_json = api
state = snapshot(repo, sha, base, "12")
assert all(value["kind"] == "success" for value in state.values()), state
assert pulls == 1
os.environ["WRONG_SHA"] = "c" * 40
try:
    snapshot(repo, sha, base, "12")
except SystemExit:
    pass
else:
    raise SystemExit("wrong exact head accepted")
print("exact-head-and-repository-ok")
`
	cmd := exec.Command(python, "-c", fixture)
	if output, errRun := cmd.CombinedOutput(); errRun != nil || !strings.Contains(string(output), "exact-head-and-repository-ok") {
		t.Fatalf("snapshot evidence: %v\n%s", errRun, output)
	}
}

func waitDecision(t *testing.T, state map[string]string, timedOut bool) string {
	t.Helper()
	python, errLookup := exec.LookPath("python3")
	if errLookup != nil {
		t.Fatal("python3 required for CI decision fixtures")
	}
	program := "import importlib.util,json,sys; spec=importlib.util.spec_from_file_location('gate',sys.argv[1]); mod=importlib.util.module_from_spec(spec); spec.loader.exec_module(mod); print(mod.decide(json.loads(sys.argv[2]),sys.argv[3]=='true'))"
	encoded, errJSON := json.Marshal(state)
	if errJSON != nil {
		t.Fatal(errJSON)
	}
	cmd := exec.Command(python, "-c", program, waitReleasePRCIScriptPath(t), string(encoded), fmt.Sprint(timedOut))
	output, errRun := cmd.CombinedOutput()
	if errRun != nil {
		t.Fatalf("decision fixture: %v\n%s", errRun, output)
	}
	return strings.TrimSpace(string(output))
}

func readWaitReleasePRCIScript(t *testing.T) string {
	t.Helper()
	raw, errRead := os.ReadFile(waitReleasePRCIScriptPath(t))
	if errRead != nil {
		t.Fatalf("read required-check gate: %v", errRead)
	}
	return string(raw)
}
