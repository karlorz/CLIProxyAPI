package workflows

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWaitReleasePRCIScriptIdentities(t *testing.T) {
	script := readWaitReleasePRCIScript(t)
	for _, want := range []string{
		`"pr-test-build": "skip-bot-release-pr"`,
		`"translator-path-guard": "skip-bot-release-pr"`,
		"head_sha={sha}&event=pull_request",
		"zero_job_failure",
		"job_failure",
		"proceed_fallback",
		"GITHUB_TOKEN fallback",
		"refusing merge",
		"EXPECTED_HEAD_SHA",
		"bot/release-pr",
		"OBSERVED_FAILURE_KINDS",
		`state != "open"`,
		"is still a draft",
		"--method",
		"POST",
		"/approve",
		"is_trusted_waiting_run",
		".github/workflows/pr-test-build.yml",
		".github/workflows/pr-path-guard.yml",
		`TRUSTED_HEAD_BRANCH = "bot/release-pr"`,
		"TrustedRunApprover",
		"approval already denied",
		"approval denied for trusted run",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("wait-release-pr-ci.py missing %q", want)
		}
	}
	if strings.Contains(script, "WAIT_PR_CI_DECIDE_JSON") {
		t.Fatal("production wait script must not keep a decide-test env bypass")
	}
}

func TestWaitReleasePRCIDecisionTable(t *testing.T) {
	python, errLook := exec.LookPath("python3")
	if errLook != nil {
		t.Skip("python3 is required to execute the production skip-job gate")
	}

	type testCase struct {
		name       string
		state      map[string]map[string]string
		tokenIsPAT bool
		timedOut   bool
		want       string
	}
	cases := []testCase{
		{
			name: "both_skip_jobs_success",
			state: map[string]map[string]string{
				"pr-test-build":         {"kind": "success"},
				"translator-path-guard": {"kind": "success"},
			},
			want: "success",
		},
		{
			name: "skip_job_failure_rejects_before_timeout",
			state: map[string]map[string]string{
				"pr-test-build":         {"kind": "job_failure"},
				"translator-path-guard": {"kind": "pending_job"},
			},
			want: "reject",
		},
		{
			name: "pending_jobs_keep_polling",
			state: map[string]map[string]string{
				"pr-test-build":         {"kind": "pending_job"},
				"translator-path-guard": {"kind": "missing"},
			},
			want: "continue",
		},
		{
			name: "zero_job_failure_rejects_immediately",
			state: map[string]map[string]string{
				"pr-test-build":         {"kind": "zero_job_failure"},
				"translator-path-guard": {"kind": "zero_job_failure"},
			},
			want: "reject",
		},
		{
			name: "timeout_without_pat_proceeds_only_when_all_runs_absent",
			state: map[string]map[string]string{
				"pr-test-build":         {"kind": "missing"},
				"translator-path-guard": {"kind": "missing"},
			},
			timedOut: true,
			want:     "proceed_fallback",
		},
		{
			name: "timeout_without_pat_rejects_observed_zero_job_failure",
			state: map[string]map[string]string{
				"pr-test-build":         {"kind": "missing"},
				"translator-path-guard": {"kind": "zero_job_failure"},
			},
			timedOut: true,
			want:     "reject",
		},
		{
			name: "timeout_without_pat_rejects_pending_unknown_checks",
			state: map[string]map[string]string{
				"pr-test-build":         {"kind": "pending_job"},
				"translator-path-guard": {"kind": "missing"},
			},
			timedOut: true,
			want:     "reject",
		},
		{
			name: "timeout_with_pat_rejects_unknown_checks",
			state: map[string]map[string]string{
				"pr-test-build":         {"kind": "pending_job"},
				"translator-path-guard": {"kind": "missing"},
			},
			tokenIsPAT: true,
			timedOut:   true,
			want:       "reject",
		},
		{
			name: "timeout_job_failure_still_rejects_without_pat",
			state: map[string]map[string]string{
				"pr-test-build":         {"kind": "job_failure"},
				"translator-path-guard": {"kind": "success"},
			},
			timedOut: true,
			want:     "reject",
		},
		{
			name:  "empty_state_does_not_succeed_before_timeout",
			state: map[string]map[string]string{},
			want:  "continue",
		},
		{
			name:     "empty_state_timeout_without_pat_is_suppression_fallback",
			state:    map[string]map[string]string{},
			timedOut: true,
			want:     "proceed_fallback",
		},
		{
			name:       "empty_state_timeout_with_pat_rejects",
			state:      map[string]map[string]string{},
			tokenIsPAT: true,
			timedOut:   true,
			want:       "reject",
		},
		{
			name: "action_required_pending_run_keeps_polling",
			state: map[string]map[string]string{
				"pr-test-build":         {"kind": "pending_run"},
				"translator-path-guard": {"kind": "pending_run"},
			},
			want: "continue",
		},
	}

	script := waitReleasePRCIScriptPath(t)
	importProg := "import importlib.util, json, sys\n" +
		"spec = importlib.util.spec_from_file_location('wait_release_pr_ci', sys.argv[1])\n" +
		"mod = importlib.util.module_from_spec(spec)\n" +
		"spec.loader.exec_module(mod)\n" +
		"print(mod.decide(json.loads(sys.argv[2]), sys.argv[3] == '1', sys.argv[4] == '1'))"
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(python, "-c", importProg, script, decisionStateJSON(tc.state), boolFlag(tc.tokenIsPAT), boolFlag(tc.timedOut))
			out, errRun := cmd.CombinedOutput()
			if errRun != nil {
				t.Fatalf("python decide: %v\n%s", errRun, out)
			}
			got := strings.TrimSpace(string(out))
			if got != tc.want {
				t.Fatalf("decide() = %q, want %q\n%s", got, tc.want, out)
			}
		})
	}
}

func TestIsTrustedWaitingRun(t *testing.T) {
	python, errLook := exec.LookPath("python3")
	if errLook != nil {
		t.Skip("python3 is required to execute the production skip-job gate")
	}
	script := waitReleasePRCIScriptPath(t)
	importProg := "import importlib.util, json, sys\n" +
		"spec = importlib.util.spec_from_file_location('wait_release_pr_ci', sys.argv[1])\n" +
		"mod = importlib.util.module_from_spec(spec)\n" +
		"spec.loader.exec_module(mod)\n" +
		"print('1' if mod.is_trusted_waiting_run(json.loads(sys.argv[2]), sys.argv[3]) else '0')"
	sha := "39188f2efb7dc76ce37e80ae741366716d63c770"
	trusted := `{"name":"pr-test-build","path":".github/workflows/pr-test-build.yml","head_branch":"bot/release-pr","head_sha":"` + sha + `","event":"pull_request","conclusion":"action_required","id":1}`
	wrongName := `{"name":"release-pr","path":".github/workflows/release-pr.yml","head_branch":"bot/release-pr","head_sha":"` + sha + `","event":"pull_request","conclusion":"action_required","id":1}`
	wrongPath := `{"name":"pr-test-build","path":".github/workflows/release-pr.yml","head_branch":"bot/release-pr","head_sha":"` + sha + `","event":"pull_request","conclusion":"action_required","id":1}`
	wrongBranch := `{"name":"pr-test-build","path":".github/workflows/pr-test-build.yml","head_branch":"main","head_sha":"` + sha + `","event":"pull_request","conclusion":"action_required","id":1}`
	wrongSHA := `{"name":"pr-test-build","path":".github/workflows/pr-test-build.yml","head_branch":"bot/release-pr","head_sha":"deadbeef","event":"pull_request","conclusion":"action_required","id":1}`
	notWaiting := `{"name":"pr-test-build","path":".github/workflows/pr-test-build.yml","head_branch":"bot/release-pr","head_sha":"` + sha + `","event":"pull_request","conclusion":"failure","id":1}`
	cases := []struct {
		name string
		run  string
		want string
	}{
		{"trusted_action_required", trusted, "1"},
		{"rejects_other_workflow", wrongName, "0"},
		{"rejects_other_path", wrongPath, "0"},
		{"rejects_other_head_branch", wrongBranch, "0"},
		{"rejects_other_sha", wrongSHA, "0"},
		{"rejects_non_waiting_conclusion", notWaiting, "0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(python, "-c", importProg, script, tc.run, sha)
			out, errRun := cmd.CombinedOutput()
			if errRun != nil {
				t.Fatalf("python is_trusted_waiting_run: %v\n%s", errRun, out)
			}
			if got := strings.TrimSpace(string(out)); got != tc.want {
				t.Fatalf("is_trusted_waiting_run() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTrustedRunApproverOnceAndDenied(t *testing.T) {
	python, errLook := exec.LookPath("python3")
	if errLook != nil {
		t.Skip("python3 is required to execute the production skip-job gate")
	}
	script := waitReleasePRCIScriptPath(t)
	prog := "import importlib.util, json, subprocess, sys\n" +
		"spec = importlib.util.spec_from_file_location('wait_release_pr_ci', sys.argv[1])\n" +
		"mod = importlib.util.module_from_spec(spec)\n" +
		"spec.loader.exec_module(mod)\n" +
		"sha = sys.argv[2]\n" +
		"run = json.loads(sys.argv[3])\n" +
		"calls = []\n" +
		"def ok(*args, **kwargs):\n" +
		"    calls.append(args)\n" +
		"mod.subprocess.check_call = ok\n" +
		"approver = mod.TrustedRunApprover()\n" +
		"approver.approve('karlorz/CLIProxyAPI', sha, run)\n" +
		"approver.approve('karlorz/CLIProxyAPI', sha, run)\n" +
		"print(len(calls))\n" +
		"def deny(*args, **kwargs):\n" +
		"    raise subprocess.CalledProcessError(1, args)\n" +
		"mod.subprocess.check_call = deny\n" +
		"denied = mod.TrustedRunApprover()\n" +
		"try:\n" +
		"    denied.approve('karlorz/CLIProxyAPI', sha, run)\n" +
		"except SystemExit as err:\n" +
		"    first = str(err)\n" +
		"else:\n" +
		"    raise SystemExit('expected denied SystemExit')\n" +
		"try:\n" +
		"    denied.approve('karlorz/CLIProxyAPI', sha, run)\n" +
		"except SystemExit as err:\n" +
		"    second = str(err)\n" +
		"else:\n" +
		"    raise SystemExit('expected second denied SystemExit')\n" +
		"print('denied-once' if 'already denied' in second else second)\n"
	sha := "39188f2efb7dc76ce37e80ae741366716d63c770"
	run := `{"name":"pr-test-build","path":".github/workflows/pr-test-build.yml","head_branch":"bot/release-pr","head_sha":"` + sha + `","event":"pull_request","conclusion":"action_required","id":99}`
	cmd := exec.Command(python, "-c", prog, script, sha, run)
	out, errRun := cmd.CombinedOutput()
	if errRun != nil {
		t.Fatalf("python TrustedRunApprover: %v\n%s", errRun, out)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) < 2 || lines[len(lines)-2] != "1" || lines[len(lines)-1] != "denied-once" {
		t.Fatalf("TrustedRunApprover output = %q, want trailing 1 then denied-once", string(out))
	}
}

func boolFlag(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

func decisionStateJSON(state map[string]map[string]string) string {
	if len(state) == 0 {
		return "{}"
	}
	parts := make([]string, 0, len(state))
	for workflow, fields := range state {
		parts = append(parts, fmt.Sprintf("%q:{%q:%q}", workflow, "kind", fields["kind"]))
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func readWaitReleasePRCIScript(t *testing.T) string {
	t.Helper()
	raw, errRead := os.ReadFile(waitReleasePRCIScriptPath(t))
	if errRead != nil {
		t.Fatalf("read wait-release-pr-ci.py: %v", errRead)
	}
	return string(raw)
}

func waitReleasePRCIScriptPath(t *testing.T) string {
	t.Helper()
	_, testFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(testFile), "..", "..", ".github", "scripts", "wait-release-pr-ci.py"))
}
