package workflows

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestUpstreamReleaseHandoff(t *testing.T) {
	t.Run("sync_pr_waits_for_owner_merge_before_release_draft", func(t *testing.T) {
		upstream := loadWorkflow(t, "upstream-sync-pr.yml")
		for _, step := range requireSteps(t, requireChild(t, requireChild(t, upstream, "jobs"), "sync-pr")) {
			run := scalarValue(step, "run")
			if strings.Contains(run, "gh workflow run") || strings.Contains(run, "gh pr merge") || strings.Contains(run, "merge-upstream") {
				t.Fatalf("sync must stop at reviewed PR: %s", run)
			}
		}
		release := loadWorkflow(t, "release-pr.yml")
		if _, found := child(requireChild(t, release, "on"), "pull_request_target"); found {
			t.Fatal("restricted target event must be removed")
		}
		job := requireChild(t, requireChild(t, release, "jobs"), "draft-release-pr")
		guard := normalizeExpression(scalarValue(job, "if"))
		if guard != "github.repository == 'karlorz/CLIProxyAPI' && (github.event_name == 'schedule' || github.event_name == 'workflow_dispatch')" {
			t.Fatalf("release draft trusted trigger guard = %q", guard)
		}
		for _, step := range requireSteps(t, job) {
			run := scalarValue(step, "run")
			for _, forbidden := range []string{"git tag -a", "refs/tags/", "gh release create", "gh workflow run release.yaml", "gh workflow run docker-image.yml", "gh pr merge"} {
				if strings.Contains(run, forbidden) {
					t.Fatalf("release preparation performs privileged action %q", forbidden)
				}
			}
		}
	})

	t.Run("trusted_main_push_runs_real_ci_gate_then_exact_tag_handoff", func(t *testing.T) {
		merge := loadWorkflow(t, "release-pr-merge.yml")
		if !sequenceContains(requireChild(t, requireChild(t, merge, "on"), "push"), "main") && !sequenceContains(requireChild(t, requireChild(t, requireChild(t, merge, "on"), "push"), "branches"), "main") {
			t.Fatal("real-CI merge gate requires main push trigger")
		}
		_, gate := findStep(t, merge, "merge-reviewed-release-pr", func(step *yaml.Node) bool { return scalarValue(step, "name") == "Require real exact-head CI before owner-attended merge" })
		if got := strings.TrimSpace(requireScalar(t, gate, "run")); got != "python3 .github/scripts/wait-release-pr-ci.py" {
			t.Fatalf("merge gate = %q", got)
		}
		if got := requireScalar(t, requireChild(t, gate, "env"), "RELEASE_MERGE_SHA"); got != "${{ github.sha }}" {
			t.Fatalf("merge gate exact main source = %q", got)
		}
		handoff := loadWorkflow(t, "fork-tag.yml")
		if !sequenceContains(requireChild(t, requireChild(t, handoff, "on"), "push"), "main") && !sequenceContains(requireChild(t, requireChild(t, requireChild(t, handoff, "on"), "push"), "branches"), "main") {
			t.Fatal("release tag requires main push trigger")
		}
		for _, text := range []string{workflowText(t, "release-pr.yml"), workflowText(t, "fork-tag.yml"), workflowText(t, "release-pr-merge.yml")} {
			if strings.Contains(text, "pull_request_target") {
				t.Fatal("public-repository restricted target trigger must be removed")
			}
		}
	})
}
