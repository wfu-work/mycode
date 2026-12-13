package git

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const examplePR = "https://github.com/example-owner/mock-project/pull/42"

func TestPullRequestFromGitHub(t *testing.T) {
	raw := `{"data":{"repository":{"pullRequest":{
		"title":"Update widgets","state":"OPEN","headRefName":"feat/widgets","headRepository":{"nameWithOwner":"fixture-fork/mock-project"},"headRefOid":"abc123","reviewDecision":"CHANGES_REQUESTED",
		"commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"FAILURE","contexts":{"totalCount":6,"nodes":[
			{"context":"external","state":"SUCCESS","targetUrl":"https://ci.example.test/check"},
			{"name":"build","status":"COMPLETED","conclusion":"FAILURE","checkSuite":{"workflowRun":{"url":"https://github.com/example-owner/mock-project/actions/runs/9876543210"}}},
			{"name":"other","status":"IN_PROGRESS"},
			{"name":"skip","status":"COMPLETED","conclusion":"SKIPPED"},
			{"context":"legacy","state":"ERROR","targetUrl":"file:///tmp/unsafe"},
			{"name":"fork","status":"COMPLETED","conclusion":"TIMED_OUT","checkSuite":{"workflowRun":{"url":"https://github.com/example-owner/different/actions/runs/42"}}}
		]}}}}]},
		"reviewThreads":{"totalCount":3,"nodes":[
			{"isResolved":true,"comments":{"nodes":[{"body":"done"}]}},
			{"path":"widget.go","line":17,"comments":{"nodes":[{"body":"Check empty values","url":"https://github.com/example-owner/mock-project/pull/42#discussion_r1"}]}},
			{"isOutdated":true,"path":"old.go","comments":{"nodes":[{"body":"Still relevant?"}]}}
		]}
	}}}}`
	pr, err := parsePullRequest(examplePR, []byte(raw))
	if err != nil || pr.HeadRepo != "fixture-fork/mock-project" || pr.HeadRefName != "feat/widgets" || pr.ReviewDecision != "CHANGES_REQUESTED" || pr.CI != CheckFailed || pr.Partial {
		t.Fatalf("unexpected PR %+v, %v", pr, err)
	}
	if len(pr.Checks) != 6 || len(pr.Comments) != 2 || pr.Comments[0].Body != "Check empty values" || !pr.Comments[1].Outdated {
		t.Fatalf("unexpected details %+v", pr)
	}
	for i, want := range []CheckState{CheckPassed, CheckFailed, CheckPending, CheckSkipped, CheckFailed, CheckFailed} {
		if pr.Checks[i].State != want {
			t.Errorf("check %d = %+v, want %v", i, pr.Checks[i], want)
		}
	}
	if pr.Checks[0].Name != "external" || pr.Checks[0].URL == "" || pr.Checks[1].RunID != "9876543210" || pr.Checks[4].URL != "" || pr.Checks[5].RunID != "" {
		t.Fatalf("unsafe or missing actions %+v", pr.Checks)
	}
}

func TestPullRequestMissingDataAndLimits(t *testing.T) {
	for _, raw := range []string{"{}", "bad json", `{"errors":[{"message":"denied"}],"data":{"repository":{"pullRequest":{"state":"OPEN"}}}}`} {
		if _, err := parsePullRequest(examplePR, []byte(raw)); err == nil {
			t.Errorf("accepted incomplete response %q", raw)
		}
	}
	pr, err := parsePullRequest(examplePR, []byte(`{"data":{"repository":{"pullRequest":{"state":"MERGED","reviewThreads":{"totalCount":120}}}}}`))
	if err != nil || pr.State != "MERGED" || pr.CI != "" || !pr.Partial {
		t.Fatalf("merged with no checks %+v, %v", pr, err)
	}
	for _, raw := range []string{examplePR + "?x", "https://github.com.evil.test/org/repo/pull/42", "https://github.com/org/../pull/45", "https://github.com/owner/repo/pull/-2"} {
		if _, _, ok := ParseGitHubPR(raw); ok {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestFailedLogTail(t *testing.T) {
	var tail logTail
	for _, chunk := range []string{"first\n", strings.Repeat("x", 50000), "\n\x1b[31mexample failure\x1b[0m\n"} {
		if n, err := tail.Write([]byte(chunk)); err != nil || n != len(chunk) {
			t.Fatal(n, err)
		}
	}
	if s := tail.String(); !strings.HasSuffix(s, "example failure") || strings.Contains(s, "first") || strings.Contains(s, "\x1b") || len(s) > 16384 {
		t.Fatalf("bad log tail of length %d", len(s))
	}
}

func TestPullRequestCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("synthetic POSIX CLI")
	}
	dir := t.TempDir()
	err := os.WriteFile(filepath.Join(dir, "gh"), []byte(`#!/bin/sh
[ "$GH_PROMPT_DISABLED" = 1 ] || exit 2
case "$*" in
"api --hostname github.com graphql -f query="*" -f owner=example-owner -f repo=mock-project -F number=42")
  echo '{"data":{"repository":{"pullRequest":{"state":"OPEN","title":"Fixture"}}}}' ;;
"run view 123 --log-failed --repo github.com/example-owner/mock-project") echo 'broken fixture' ;;
"run rerun 123 --failed --repo github.com/example-owner/mock-project") exit 0 ;;
*) exit 3 ;;
esac
`), 0700)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	ctx := t.Context()
	if pr, err := ReadPullRequest(ctx, examplePR); err != nil || pr.Title != "Fixture" {
		t.Fatalf("unexpected response %v %v", pr, err)
	}
	if log, err := FailedRun(ctx, examplePR, "123", false); err != nil || log != "broken fixture" {
		t.Fatalf("logs %q %v", log, err)
	}
	if _, err := FailedRun(ctx, examplePR, "123", true); err != nil {
		t.Fatal(err)
	}
	if _, err := FailedRun(ctx, examplePR, "--help", true); err == nil {
		t.Fatal("accepted flag as run ID")
	}
}

func TestCheckoutHead(t *testing.T) {
	ctx := t.Context()
	dir := initSyntheticRepo(t)
	want := HeadSHA(ctx, dir)
	if _, err := runGit(ctx, dir, "switch", "-c", "fix/widgets"); err != nil {
		t.Fatal(err)
	}
	branch, head, err := CheckoutHead(ctx, dir)
	if err != nil || branch != "fix/widgets" || head != want {
		t.Fatalf("branch=%q head=%q err=%v", branch, head, err)
	}
	if _, err := runGit(ctx, dir, "switch", "--detach"); err != nil {
		t.Fatal(err)
	}
	branch, head, err = CheckoutHead(ctx, dir)
	if err != nil || branch != "" || head != want {
		t.Fatalf("detached branch=%q head=%q err=%v", branch, head, err)
	}
}

func TestFindBranchPR(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("synthetic POSIX CLI")
	}
	dir := t.TempDir()
	err := os.WriteFile(filepath.Join(dir, "gh"), []byte(`#!/bin/sh
case "$*" in
"api --hostname github.com graphql -f query="*"associatedPullRequests"*" -f owner=mock-fork -f repo=mock-project -f ref=refs/heads/fix/widgets")
echo '{"data":{"repository":{"ref":{"associatedPullRequests":{"nodes":[
{"url":"https://github.com/example-owner/mock-project/pull/33","headRepository":{"nameWithOwner":"other/mock-project"},"headRefName":"fix/widgets"},
{"url":"https://github.com/example-owner/mock-project/pull/41","headRepository":{"nameWithOwner":"mock-fork/mock-project"},"headRefName":"main"},
{"url":"https://github.com/example-owner/mock-project/pull/42","headRepository":{"nameWithOwner":"Mock-Fork/mock-project"},"headRefName":"fix/widgets"}
]}}}}}' ;;
*"ref=refs/heads/empty") echo '{"data":{"repository":{"ref":null}}}' ;;
*"ref=refs/heads/error") echo '{"errors":[{"message":"fixture"}]}' ;;
*) exit 3 ;;
esac
`), 0700)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	for _, tc := range []struct {
		branch, want string
		fail         bool
	}{
		{"fix/widgets", examplePR, false}, {"empty", "", false}, {"error", "", true},
	} {
		got, err := FindBranchPR(t.Context(), "mock-fork/mock-project", tc.branch)
		if got != tc.want || (err != nil) != tc.fail {
			t.Errorf("%s: %q %v", tc.branch, got, err)
		}
	}
}

func TestReadCommitCI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("synthetic POSIX CLI")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(`#!/bin/sh
case "$*" in
"api --hostname github.com graphql -f query="*"statusCheckRollup"*" -f owner=example-owner -f repo=mock-project -f oid="*)
echo '{"data":{"repository":{"object":{"oid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","statusCheckRollup":{"state":"SUCCESS"}}}}}' ;;
*) exit 3 ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	if got, err := ReadCommitCI(t.Context(), examplePR, strings.Repeat("a", 40)); err != nil || got != CheckPassed {
		t.Fatal(got, err)
	}
	if _, err := ReadCommitCI(t.Context(), examplePR, strings.Repeat("b", 40)); err == nil {
		t.Fatal("accepted verdict for a different commit")
	}
}

func TestCIPushRequiresRemoteUpdate(t *testing.T) {
	dir := initSyntheticRepo(t)
	remote := t.TempDir()
	ctx := t.Context()
	if _, err := runGit(ctx, remote, "init", "--bare"); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, dir, "remote", "add", "origin", remote); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ push, updated bool }{{false, false}, {true, true}, {true, false}} {
		summary, updated, err := CommitWithPushStatus(ctx, dir, "main", "fixture", tc.push)
		if err != nil || updated != tc.updated || summary == "" {
			t.Fatalf("push %v: updated=%v %q %v", tc.push, updated, summary, err)
		}
	}
}
