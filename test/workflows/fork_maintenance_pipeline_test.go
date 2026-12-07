package workflows

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestForkMaintenancePipeline(t *testing.T) {
	t.Run("empty_release_pr_skips_pr_ci", func(t *testing.T) {
		build := loadWorkflow(t, "pr-test-build.yml")
		buildJob := requireChild(t, requireChild(t, build, "jobs"), "build")
		if got := strings.TrimSpace(requireScalar(t, buildJob, "if")); got != "github.head_ref != 'bot/release-pr'" {
			t.Fatalf("pr-test-build build if = %q, want skip bot/release-pr", got)
		}
		buildSkip := requireChild(t, requireChild(t, build, "jobs"), "skip-bot-release-pr")
		if got := strings.TrimSpace(requireScalar(t, buildSkip, "if")); got != "github.head_ref == 'bot/release-pr'" {
			t.Fatalf("pr-test-build skip-bot-release-pr if = %q, want success job for bot/release-pr", got)
		}

		guard := loadWorkflow(t, "pr-path-guard.yml")
		guardJob := requireChild(t, requireChild(t, guard, "jobs"), "ensure-no-translator-changes")
		if got := strings.TrimSpace(requireScalar(t, guardJob, "if")); got != "github.head_ref != 'bot/release-pr'" {
			t.Fatalf("translator-path-guard if = %q, want skip bot/release-pr", got)
		}
		guardSkip := requireChild(t, requireChild(t, guard, "jobs"), "skip-bot-release-pr")
		if got := strings.TrimSpace(requireScalar(t, guardSkip, "if")); got != "github.head_ref == 'bot/release-pr'" {
			t.Fatalf("translator-path-guard skip-bot-release-pr if = %q, want success job for bot/release-pr", got)
		}
	})

	t.Run("upstream_sync_dry_run_and_optional_token", func(t *testing.T) {
		upstream := loadWorkflow(t, "upstream-sync-pr.yml")

		env := requireChild(t, upstream, "env")
		if got := requireScalar(t, env, "DRY_RUN"); got != "${{ github.event_name == 'workflow_dispatch' && inputs.dry_run }}" {
			t.Fatalf("DRY_RUN = %q", got)
		}

		triggers := requireChild(t, upstream, "on")
		dispatch := requireChild(t, triggers, "workflow_dispatch")
		inputs := requireChild(t, dispatch, "inputs")
		dryRun := requireChild(t, inputs, "dry_run")
		if got := requireScalar(t, dryRun, "type"); got != "boolean" {
			t.Fatalf("dry_run.type = %q, want boolean", got)
		}

		_, dryRunStep := findStep(t, upstream, "sync-pr", func(step *yaml.Node) bool {
			return scalarValue(step, "name") == "Dry-run compare only"
		})
		if got := strings.TrimSpace(requireScalar(t, dryRunStep, "if")); got != "env.DRY_RUN == 'true'" {
			t.Fatalf("dry-run step if = %q", got)
		}

		_, syncStep := findStep(t, upstream, "sync-pr", func(step *yaml.Node) bool {
			return scalarValue(step, "id") == "sync_upstream"
		})
		if got := strings.TrimSpace(requireScalar(t, syncStep, "if")); got != "steps.compare.outputs.has_changes == 'true' && env.DRY_RUN != 'true'" {
			t.Fatalf("sync_upstream if = %q", got)
		}
		syncEnv := requireChild(t, syncStep, "env")
		if got := requireScalar(t, syncEnv, "GH_TOKEN"); got != "${{ secrets.FORK_SYNC_TOKEN || github.token }}" {
			t.Fatalf("sync_upstream GH_TOKEN = %q", got)
		}

		_, closeStep := findStep(t, upstream, "sync-pr", func(step *yaml.Node) bool {
			return scalarValue(step, "name") == "Close obsolete conflict review PR"
		})
		if !strings.Contains(requireScalar(t, closeStep, "if"), "env.DRY_RUN != 'true'") {
			t.Fatalf("close obsolete PR must skip dry-run: %q", scalarValue(closeStep, "if"))
		}

		_, reviewStep := findStep(t, upstream, "sync-pr", func(step *yaml.Node) bool {
			return scalarValue(step, "id") == "review_pr"
		})
		if !strings.Contains(requireScalar(t, reviewStep, "if"), "env.DRY_RUN != 'true'") {
			t.Fatalf("review_pr must skip dry-run: %q", scalarValue(reviewStep, "if"))
		}
		reviewEnv := requireChild(t, reviewStep, "env")
		if got := requireScalar(t, reviewEnv, "GH_TOKEN"); got != "${{ secrets.FORK_SYNC_TOKEN || github.token }}" {
			t.Fatalf("review_pr GH_TOKEN = %q", got)
		}
	})

	t.Run("release_pr_auto_merges_with_merge_commit", func(t *testing.T) {
		release := loadWorkflow(t, "release-pr.yml")
		permissions := requireChild(t, release, "permissions")
		if got := requireScalar(t, permissions, "actions"); got != "write" {
			t.Fatalf("release-pr permissions.actions = %q, want write", got)
		}

		_, upsert := findStep(t, release, "draft-release-pr", func(step *yaml.Node) bool {
			return scalarValue(step, "id") == "upsert_pr"
		})
		upsertRun := requireScalar(t, upsert, "run")
		if strings.Contains(upsertRun, "--draft") {
			t.Fatal("release PR create must not use --draft")
		}
		if strings.Contains(upsertRun, "--undo") {
			t.Fatal("release PR must stay ready, not return to draft")
		}

		_, checkout := findStep(t, release, "draft-release-pr", func(step *yaml.Node) bool {
			return strings.Contains(scalarValue(step, "uses"), "actions/checkout@")
		})
		checkoutWith := requireChild(t, checkout, "with")
		if got := requireScalar(t, checkoutWith, "token"); got != "${{ secrets.FORK_SYNC_TOKEN || github.token }}" {
			t.Fatalf("checkout token = %q, want FORK_SYNC_TOKEN fallback to github.token", got)
		}

		_, buildBranch := findStep(t, release, "draft-release-pr", func(step *yaml.Node) bool {
			return scalarValue(step, "id") == "build_branch"
		})
		buildRun := requireScalar(t, buildBranch, "run")
		if !strings.Contains(buildRun, `echo "head_sha=$(git rev-parse HEAD)" >> "${GITHUB_OUTPUT}"`) {
			t.Fatalf("build_branch must record the pushed HEAD SHA:\n%s", buildRun)
		}

		waitIdx, waitStep := findStep(t, release, "draft-release-pr", func(step *yaml.Node) bool {
			return scalarValue(step, "id") == "wait_pr_ci"
		})
		waitEnv := requireChild(t, waitStep, "env")
		if got := requireScalar(t, waitEnv, "EXPECTED_HEAD_SHA"); got != "${{ steps.build_branch.outputs.head_sha }}" {
			t.Fatalf("wait EXPECTED_HEAD_SHA = %q", got)
		}
		if got := requireScalar(t, waitEnv, "GH_TOKEN"); got != "${{ secrets.FORK_SYNC_TOKEN || github.token }}" {
			t.Fatalf("wait GH_TOKEN = %q", got)
		}
		if got := requireScalar(t, waitEnv, "FORK_SYNC_TOKEN"); got != "${{ secrets.FORK_SYNC_TOKEN }}" {
			t.Fatalf("wait FORK_SYNC_TOKEN = %q", got)
		}
		if got := strings.TrimSpace(requireScalar(t, waitStep, "run")); got != "python3 .github/scripts/wait-release-pr-ci.py" {
			t.Fatalf("wait run = %q, want python skip-job gate", got)
		}

		mergeIdx, mergeStep := findStep(t, release, "draft-release-pr", func(step *yaml.Node) bool {
			return scalarValue(step, "id") == "merge_release_pr"
		})
		if waitIdx >= mergeIdx {
			t.Fatalf("wait_pr_ci index %d must run before merge_release_pr index %d", waitIdx, mergeIdx)
		}
		mergeEnv := requireChild(t, mergeStep, "env")
		if got := requireScalar(t, mergeEnv, "FORK_SYNC_TOKEN"); got != "${{ secrets.FORK_SYNC_TOKEN }}" {
			t.Fatalf("merge FORK_SYNC_TOKEN env = %q", got)
		}
		mergeRun := requireScalar(t, mergeStep, "run")
		if got := requireScalar(t, mergeEnv, "EXPECTED_HEAD_SHA"); got != "${{ steps.build_branch.outputs.head_sha }}" {
			t.Fatalf("merge EXPECTED_HEAD_SHA = %q", got)
		}
		for _, want := range []string{
			"gh pr ready",
			"gh pr merge",
			"--merge",
			"--match-head-commit",
			"gh workflow run fork-tag.yml",
			`if [ -z "${FORK_SYNC_TOKEN}" ]`,
			`"${head_ref}" != "${RELEASE_BRANCH}"`,
			`"${pr_state}" != "OPEN"`,
			`"${pr_draft}" != "false"`,
		} {
			if !strings.Contains(mergeRun, want) {
				t.Fatalf("merge step missing %q:\n%s", want, mergeRun)
			}
		}
		if strings.Contains(mergeRun, "--squash") || strings.Contains(mergeRun, "--rebase") {
			t.Fatal("release PR must not squash or rebase")
		}
	})

	t.Run("release_create_retries_and_checksums_need_prepare", func(t *testing.T) {
		release := loadWorkflow(t, "release.yaml")
		_, create := findStep(t, release, "prepare-release", func(step *yaml.Node) bool {
			return scalarValue(step, "name") == "Create release"
		})
		createRun := requireScalar(t, create, "run")
		for _, want := range []string{
			`python3 .github/scripts/create-release-draft.py "$updated_notes_file"`,
			`test "$(git rev-parse HEAD)" = "${{ steps.source.outputs.source_sha }}"`,
		} {
			if !strings.Contains(createRun, want) {
				t.Fatalf("create release missing %q:\n%s", want, createRun)
			}
		}

		_, testFile, _, ok := runtime.Caller(0)
		if !ok {
			t.Fatal("runtime.Caller failed")
		}
		helperBytes, errRead := os.ReadFile(filepath.Join(filepath.Dir(testFile), "..", "..", ".github", "scripts", "create-release-draft.py"))
		if errRead != nil {
			t.Fatalf("read draft creator: %v", errRead)
		}
		helper := string(helperBytes)
		for _, want := range []string{
			"MAX_ATTEMPTS = 6", "MAX_DELAY = 40", "delay = 5", "retrying in",
			"delay = min(delay * 2, MAX_DELAY)", "attempted_create", "cpa-draft-owner:",
			"draft=True, prerelease=False", "existing tag must resolve to the tested source",
			`existing.get("body") == body`, `existing.get("assets") == []`,
			`existing.get("draft") is True`, `not existing.get("immutable")`,
			"existing release refused; no editing or overwriting is permitted",
		} {
			if !strings.Contains(helper, want) {
				t.Fatalf("draft creator missing resilience/ownership contract %q", want)
			}
		}
		if strings.Contains(helper, `request("PATCH"`) || strings.Contains(helper, `request("DELETE"`) || strings.Contains(createRun, "gh release edit") {
			t.Fatal("draft creation must preserve existing release content")
		}

		checksums := requireChild(t, requireChild(t, release, "jobs"), "publish-checksums")
		if got := strings.Join(strings.Fields(requireScalar(t, checksums, "if")), " "); !strings.Contains(got, "needs.prepare-release.result == 'success'") || !strings.Contains(got, "success()") || strings.Contains(got, "always()") {
			t.Fatalf("publish-checksums if = %q, want all dependencies and prepare-release successful", got)
		}
		needs := requireChild(t, checksums, "needs")
		if needs.Kind != yaml.SequenceNode {
			t.Fatalf("publish-checksums.needs kind = %d, want sequence", needs.Kind)
		}
		foundPrepare := false
		for _, item := range needs.Content {
			if item.Value == "prepare-release" {
				foundPrepare = true
				break
			}
		}
		if !foundPrepare {
			t.Fatal("publish-checksums.needs must include prepare-release")
		}
	})
}
