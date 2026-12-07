package workflows

import (
	"os/exec"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestAgentsMDGuardReadOnlyContract(t *testing.T) {
	workflow := loadWorkflow(t, "agents-md-guard.yml")
	triggers := requireChild(t, workflow, "on")
	if len(triggers.Content) != 2 || triggers.Content[0].Value != "pull_request" {
		t.Fatal("guard must use only pull_request")
	}
	types := requireChild(t, requireChild(t, triggers, "pull_request"), "types")
	if len(types.Content) != 3 || !sequenceContains(types, "opened") || !sequenceContains(types, "synchronize") || !sequenceContains(types, "reopened") {
		t.Fatal("guard must enforce opened, synchronize and reopened events")
	}
	permissions := requireChild(t, workflow, "permissions")
	if len(permissions.Content) != 2 || requireScalar(t, permissions, "pull-requests") != "read" {
		t.Fatal("guard token must have only pull-requests read permission")
	}
	job := requireChild(t, requireChild(t, workflow, "jobs"), "check-agents-md-changes")
	steps := requireSteps(t, job)
	if len(steps) != 1 || scalarValue(steps[0], "uses") != "actions/github-script@v7" {
		t.Fatal("guard must execute only inline github-script with no PR checkout")
	}
	script := requireScalar(t, requireChild(t, steps[0], "with"), "script")
	for _, forbidden := range []string{"createComment", "pulls.update", "issues.", "secrets.", "require(", "exec(", "${{"} {
		if strings.Contains(script, forbidden) {
			t.Fatalf("guard contains forbidden write/source execution %q", forbidden)
		}
	}
	for _, required := range []string{"github.paginate", "github.rest.pulls.listFiles", "per_page: 100", "file.previous_filename", "files.length !== after.changed_files", "before.head.sha !== after.head.sha", "before.base.sha !== after.base.sha", "core.setFailed"} {
		if !strings.Contains(script, required) {
			t.Fatalf("guard missing complete read-only enforcement %q", required)
		}
	}
}

func TestAgentsMDGuardChangedFileDecisions(t *testing.T) {
	node, errLookup := exec.LookPath("node")
	if errLookup != nil {
		t.Fatal("node is required to execute the inline PR guard")
	}
	workflow := loadWorkflow(t, "agents-md-guard.yml")
	_, step := findStep(t, workflow, "check-agents-md-changes", func(step *yaml.Node) bool {
		return scalarValue(step, "uses") == "actions/github-script@v7"
	})
	script := requireScalar(t, requireChild(t, step, "with"), "script")
	cases := []struct {
		name     string
		fixture  string
		wantFail bool
	}{
		{"ordinary_fork_pr", `files = [{filename: "src/main.go"}];`, false},
		{"root_add", `files = [{filename: "AGENTS.md", status: "added"}];`, true},
		{"nested_edit", `files = [{filename: "a/b/AGENTS.md", status: "modified"}];`, true},
		{"nested_delete", `files = [{filename: "a/AGENTS.md", status: "removed"}];`, true},
		{"rename_away", `files = [{filename: "notes.md", previous_filename: "a/AGENTS.md", status: "renamed"}];`, true},
		{"rename_to", `files = [{filename: "AGENTS.md", previous_filename: "notes.md", status: "renamed"}];`, true},
		{"later_page", `files = Array.from({length: 201}, (_, i) => ({filename: "src/" + i})); files.push({filename: "nested/AGENTS.md"});`, true},
		{"truncated_inventory", `files = [{filename: "src/main.go"}]; count = 3001;`, true},
		{"duplicate_inventory", `files = [{filename: "src/main.go"}, {filename: "src/main.go"}];`, true},
		{"head_changed", `files = []; drift = "head";`, true},
		{"base_changed", `files = []; drift = "base";`, true},
		{"api_error", `apiError = true;`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			harness := `
let files = [], count = null, drift = "", apiError = false;
` + tc.fixture + `
let failed = false, reads = 0, listings = 0;
const context = {repo: {owner: "base-owner", repo: "repository"}, payload: {pull_request: {number: 215, head: {repo: {full_name: "fork-owner/repository"}}}}};
const core = {setFailed: () => {failed = true;}, info: () => {}};
const listFiles = Symbol("listFiles");
const github = {
  rest: {pulls: {listFiles, get: async (parameters) => {
    if (parameters.owner !== "base-owner" || parameters.repo !== "repository" || parameters.pull_number !== 215) throw Error("wrong base PR identity");
    reads++;
    return {data: {head: {sha: drift === "head" && reads === 2 ? "changed" : "head"}, base: {sha: drift === "base" && reads === 2 ? "changed" : "base"}, changed_files: count === null ? files.length : count}};
  }}},
  paginate: async (method, parameters) => {
    listings++;
    if (method !== listFiles || parameters.per_page !== 100 || parameters.owner !== "base-owner" || parameters.pull_number !== 215) throw Error("pagination contract broken");
    if (apiError) throw Error("API denied");
    return files;
  },
};
const AsyncFunction = Object.getPrototypeOf(async function(){}).constructor;
(async () => {
  try { await new AsyncFunction("github", "context", "core", process.argv[1])(github, context, core); }
  catch (error) { if (!apiError) throw error; failed = true; }
  if (failed !== (process.argv[2] === "true")) throw Error("wrong guard decision");
  if (listings !== 1 || (!apiError && reads !== 2)) throw Error("missing complete inspection");
})().catch(error => { console.error(error); process.exitCode = 1; });
`
			wantFail := "false"
			if tc.wantFail {
				wantFail = "true"
			}
			cmd := exec.Command(node, "-e", harness, script, wantFail)
			if output, errRun := cmd.CombinedOutput(); errRun != nil {
				t.Fatalf("inline guard fixture: %v\n%s", errRun, output)
			}
		})
	}
}
