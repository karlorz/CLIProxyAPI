package workflows

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestForkMaintenancePipeline(t *testing.T) {
	t.Run("empty_release_pr_executes_real_required_checks", func(t *testing.T) {
		build := loadWorkflow(t, "pr-test-build.yml")
		jobs := requireChild(t, build, "jobs")
		for _, job := range requireStepsJobs(t, jobs, "build", "ops-kr01-fork-release") {
			if strings.Contains(scalarValue(job, "if"), "bot/release-pr") {
				t.Fatal("release PR required check must never skip by branch")
			}
		}
		for _, want := range []string{"go test ./...", "go build -o test-output ./cmd/server", "GOOS: solaris", "cpa-kr01-release-test.sh"} {
			if !strings.Contains(workflowText(t, "pr-test-build.yml"), want) {
				t.Fatalf("full release PR CI missing %q", want)
			}
		}
		guard := loadWorkflow(t, "pr-path-guard.yml")
		job := requireChild(t, requireChild(t, guard, "jobs"), "ensure-no-translator-changes")
		if strings.Contains(scalarValue(job, "if"), "bot/release-pr") || !strings.Contains(scalarValue(job, "run"), "exit 1") {
			t.Fatal("translator required check must always execute")
		}
		for _, text := range []string{workflowText(t, "pr-test-build.yml"), workflowText(t, "pr-path-guard.yml")} {
			if strings.Contains(text, "skip-bot-release-pr") {
				t.Fatal("release-PR success-by-skip must be removed")
			}
		}
	})

	t.Run("upstream_sync_prepares_reviewed_same_fork_pr_only", func(t *testing.T) {
		upstream := loadWorkflow(t, "upstream-sync-pr.yml")
		triggers := requireChild(t, upstream, "on")
		if len(requireChild(t, triggers, "schedule").Content) != 4 || !sequenceContains(requireChild(t, triggers, "schedule"), "17 2 * * *") {
			t.Fatal("twice-daily sync schedule must be preserved")
		}
		if got := requireScalar(t, requireChild(t, upstream, "env"), "SYNC_BRANCH"); got != "bot/upstream-sync" {
			t.Fatalf("same-fork branch = %q", got)
		}
		_, sync := findStep(t, upstream, "sync-pr", func(step *yaml.Node) bool { return scalarValue(step, "id") == "sync_upstream" })
		for _, want := range []string{"git merge --no-ff", "git merge --abort", "--diff-filter=U", "sync_outcome=clean", "sync_outcome=conflict", "origin/${BASE_BRANCH}"} {
			if !strings.Contains(requireScalar(t, sync, "run"), want) {
				t.Fatalf("sync missing %q", want)
			}
		}
		_, review := findStep(t, upstream, "sync-pr", func(step *yaml.Node) bool { return scalarValue(step, "id") == "review_pr" })
		reviewRun := requireScalar(t, review, "run")
		for _, want := range []string{"secrets.FORK_SYNC_TOKEN || github.token", "base_sha", "upstream_sha", ".head.repo.full_name", "head=\"${UPSTREAM_REPO_OWNER}:${UPSTREAM_BRANCH}\"", "head=\"${SYNC_BRANCH}\""} {
			if want == "secrets.FORK_SYNC_TOKEN || github.token" {
				if got := requireScalar(t, requireChild(t, review, "env"), "GH_TOKEN"); got != "${{ secrets.FORK_SYNC_TOKEN || github.token }}" {
					t.Fatal("optional existing token support missing")
				}
				continue
			}
			if !strings.Contains(reviewRun, want) {
				t.Fatalf("reviewed sync PR missing %q", want)
			}
		}
		for _, step := range requireSteps(t, requireChild(t, requireChild(t, upstream, "jobs"), "sync-pr")) {
			run := scalarValue(step, "run")
			for _, forbidden := range []string{"merge-upstream", "refs/heads/${BASE_BRANCH}", "origin ${BASE_BRANCH}", "gh pr merge"} {
				if strings.Contains(run, forbidden) {
					t.Fatalf("sync directly writes/merges main: %q", forbidden)
				}
			}
			if strings.Contains(scalarValue(step, "name"), "Compare-only") {
				for _, want := range []string{"no writes performed", "$BASE_SHA", "$UPSTREAM_SHA"} {
					if !strings.Contains(run, want) {
						t.Fatal("dry-run must compare exact refs without writes")
					}
				}
			}
		}
	})

	t.Run("release_pr_prepares_and_trusted_main_gates_merge", func(t *testing.T) {
		release := loadWorkflow(t, "release-pr.yml")
		if _, found := child(requireChild(t, release, "on"), "pull_request_target"); found {
			t.Fatal("restricted target trigger must be removed")
		}
		if strings.Contains(workflowText(t, "release-pr.yml"), "gh pr merge") || strings.Contains(workflowText(t, "release-pr.yml"), "gh workflow run") {
			t.Fatal("release preparation must not merge/dispatch before real checks")
		}
		_, upsert := findStep(t, release, "draft-release-pr", func(step *yaml.Node) bool { return scalarValue(step, "id") == "upsert_pr" })
		for _, want := range []string{"Expected base:", ".head.sha", ".head.repo.full_name", "--base \"$BASE_BRANCH\"", "Release Tag:"} {
			if !strings.Contains(requireScalar(t, upsert, "run"), want) {
				t.Fatalf("release PR exact identity missing %q", want)
			}
		}
		merge := loadWorkflow(t, "release-pr-merge.yml")
		job := requireChild(t, requireChild(t, merge, "jobs"), "merge-reviewed-release-pr")
		if !strings.Contains(scalarValue(job, "if"), "github.actor != 'github-actions[bot]'") {
			t.Fatal("merge gate must not trust bot-authored main pushes")
		}
		_, checkout := findStep(t, merge, "merge-reviewed-release-pr", func(step *yaml.Node) bool { return strings.Contains(scalarValue(step, "uses"), "actions/checkout@") })
		if requireScalar(t, requireChild(t, checkout, "with"), "ref") != "main" {
			t.Fatal("merge logic must be trusted main")
		}
	})

	t.Run("tag_handoff_requires_exact_merged_main_identity", func(t *testing.T) {
		handoff := loadWorkflow(t, "fork-tag.yml")
		triggers := requireChild(t, handoff, "on")
		if _, found := child(triggers, "pull_request_target"); found {
			t.Fatal("restricted target event removed")
		}
		if !sequenceContains(requireChild(t, requireChild(t, triggers, "push"), "branches"), "main") {
			t.Fatal("trusted-main push trigger missing")
		}
		_, resolve := findStep(t, handoff, "publish", func(step *yaml.Node) bool { return scalarValue(step, "id") == "resolve_release" })
		for _, want := range []string{"test \"$target_sha\" = \"$main_sha\"", "test \"$PUSH_SHA\" = \"$main_sha\"", ".head.ref == \"bot/release-pr\"", ".base.ref == \"main\"", ".merge_commit_sha == env.PUSH_SHA", "Release Tag:"} {
			if !strings.Contains(requireScalar(t, resolve, "run"), want) {
				t.Fatalf("tag provenance missing %q", want)
			}
		}
		_, tag := findStep(t, handoff, "publish", func(step *yaml.Node) bool { return scalarValue(step, "name") == "Create immutable existing-tag-checked release tag" })
		if !strings.Contains(requireScalar(t, tag, "run"), `"${tag}^{commit}"`) || !strings.Contains(requireScalar(t, tag, "run"), "git tag -a") {
			t.Fatal("tag must match exact source or be created once")
		}
		dispatch := workflowText(t, "fork-tag.yml")
		if strings.Count(dispatch, "gh workflow run release.yaml") != 1 || strings.Count(dispatch, "gh workflow run docker-image.yml") != 1 {
			t.Fatal("exactly one release and Docker dispatch required")
		}
	})

	t.Run("release_time_tests_and_checksums_preserved", func(t *testing.T) {
		release := workflowText(t, "release.yaml")
		for _, want := range []string{"go test ./...", "go build -o /tmp/cpa-release-compile ./cmd/server", "Test and compile exact release source", "needs.prepare-release.result == 'success'"} {
			if !strings.Contains(release, want) {
				t.Fatalf("release-time evidence missing %q", want)
			}
		}
	})
}

func workflowText(t *testing.T, name string) string {
	t.Helper()
	_, testFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	raw, errRead := os.ReadFile(filepath.Join(filepath.Dir(testFile), "..", "..", ".github", "workflows", name))
	if errRead != nil {
		t.Fatal(errRead)
	}
	return string(raw)
}

func requireStepsJobs(t *testing.T, jobs *yaml.Node, names ...string) []*yaml.Node {
	t.Helper()
	result := make([]*yaml.Node, 0, len(names))
	for _, name := range names {
		result = append(result, requireChild(t, jobs, name))
	}
	return result
}

func child(node *yaml.Node, key string) (*yaml.Node, bool) {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil, false
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		if node.Content[index].Value == key {
			return node.Content[index+1], true
		}
	}
	return nil, false
}
