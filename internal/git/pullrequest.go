package git

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

type CheckState string

const (
	CheckPassed  CheckState = "passed"
	CheckFailed  CheckState = "failed"
	CheckPending CheckState = "pending"
	CheckSkipped CheckState = "skipped"
)

type PRCheck struct {
	Name, URL, RunID string
	State            CheckState
}

type PRComment struct {
	Path, Body, URL string
	Line            int
	Outdated        bool
}

type PullRequest struct {
	Title, State, ReviewDecision      string
	HeadRepo, HeadRefName, HeadRefOID string
	IsDraft                           bool
	CI                                CheckState
	Checks                            []PRCheck
	Comments                          []PRComment
	Partial                           bool
}

const slugPattern = `([a-zA-Z0-9-]+)/([a-zA-Z0-9_.-]+)`

var githubSlug = regexp.MustCompile("^" + slugPattern + "$")
var githubPR = regexp.MustCompile(`^https://github\.com/` + slugPattern + `/pull/([1-9][0-9]*)$`)
var runNumber = regexp.MustCompile(`^[1-9][0-9]*$`)

func ParseGitHubPR(raw string) (slug, number string, ok bool) {
	m := githubPR.FindStringSubmatch(raw)
	if m == nil || m[2] == "." || m[2] == ".." {
		return "", "", false
	}
	return m[1] + "/" + m[2], m[3], true
}

// CheckoutHead returns an empty branch for a detached HEAD.
func CheckoutHead(ctx context.Context, dir string) (branch, oid string, err error) {
	out, err := runGit(ctx, expandHome(dir), "rev-parse", "HEAD", "--symbolic-full-name", "HEAD")
	if err != nil {
		return "", "", err
	}
	oid, ref, ok := strings.Cut(strings.TrimSpace(out), "\n")
	if !ok {
		return "", "", errors.New("missing git ref")
	}
	branch, ok = strings.CutPrefix(strings.TrimSpace(ref), "refs/heads/")
	if !ok {
		branch = ""
	}
	return branch, strings.TrimSpace(oid), nil
}

const branchPRQuery = `query($owner:String!, $repo:String!, $ref:String!) {
  repository(owner:$owner, name:$repo) {
    ref(qualifiedName:$ref) {
      associatedPullRequests(first:10, states:[OPEN], orderBy:{field:UPDATED_AT, direction:DESC}) {
        nodes { url headRefName headRepository { nameWithOwner } }
      }
    }
  }
}`

// FindBranchPR looks up the source ref, which can belong to a fork of the PR's base repo.
func FindBranchPR(ctx context.Context, slug, branch string) (string, error) {
	owner, repo, _ := strings.Cut(slug, "/")
	if !githubSlug.MatchString(slug) || repo == "." || repo == ".." || branch == "" {
		return "", errors.New("invalid GitHub branch")
	}
	out, err := githubCommand(ctx, "api", "--hostname", "github.com", "graphql",
		"-f", "query="+branchPRQuery, "-f", "owner="+owner, "-f", "repo="+repo, "-f", "ref=refs/heads/"+branch).Output()
	if err != nil {
		return "", err
	}
	var response struct {
		Data struct {
			Repository *struct {
				Ref struct {
					AssociatedPullRequests ghConnection[struct {
						URL, HeadRefName string
						HeadRepository   struct{ NameWithOwner string }
					}]
				}
			}
		}
		Errors []json.RawMessage
	}
	if err := json.Unmarshal(out, &response); err != nil {
		return "", err
	}
	if len(response.Errors) > 0 || response.Data.Repository == nil {
		return "", errors.New("incomplete GitHub response")
	}
	for _, pr := range response.Data.Repository.Ref.AssociatedPullRequests.Nodes {
		if _, _, ok := ParseGitHubPR(pr.URL); ok && pr.HeadRefName == branch && strings.EqualFold(pr.HeadRepository.NameWithOwner, slug) {
			return pr.URL, nil
		}
	}
	return "", nil
}

const pullRequestQuery = `query($owner:String!, $repo:String!, $number:Int!) {
  repository(owner:$owner, name:$repo) {
    pullRequest(number:$number) {
      title state isDraft reviewDecision headRefName headRefOid headRepository { nameWithOwner }
      commits(last:1) { nodes { commit { statusCheckRollup {
        state contexts(first:100) {
          totalCount nodes {
            ... on CheckRun { name conclusion detailsUrl checkSuite { workflowRun { url } } }
            ... on StatusContext { context state targetUrl }
          }
        }
      } } } }
      reviewThreads(last:100) {
        totalCount nodes {
          isResolved isOutdated path line comments(first:1) { nodes { body url } }
        }
      }
    }
  }
}`

func githubCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := backgroundCommand(ctx, "gh", args...)
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_PAGER=cat", "NO_COLOR=1")
	return cmd
}

func ReadPullRequest(ctx context.Context, raw string) (PullRequest, error) {
	slug, number, ok := ParseGitHubPR(raw)
	if !ok {
		return PullRequest{}, errors.New("invalid GitHub pull request")
	}
	owner, repo, _ := strings.Cut(slug, "/")
	out, err := githubCommand(ctx, "api", "--hostname", "github.com", "graphql",
		"-f", "query="+pullRequestQuery, "-f", "owner="+owner, "-f", "repo="+repo, "-F", "number="+number).Output()
	if err != nil {
		return PullRequest{}, err
	}
	return parsePullRequest(raw, out)
}

type ghConnection[T any] struct {
	Nodes      []T
	TotalCount int
}

type ghCheck struct {
	Name, Conclusion, DetailsURL string
	Context, State, TargetURL    string
	CheckSuite                   struct{ WorkflowRun struct{ URL string } }
}

type ghReviewThread struct {
	IsResolved, IsOutdated bool
	Path                   string
	Line                   int
	Comments               ghConnection[struct{ Body, URL string }]
}

type ghPullRequest struct {
	PullRequest
	HeadRepository struct{ NameWithOwner string }
	Commits        ghConnection[struct {
		Commit struct {
			StatusCheckRollup struct {
				State    string
				Contexts ghConnection[ghCheck]
			}
		}
	}]
	ReviewThreads ghConnection[ghReviewThread]
}

func checkState(value string) CheckState {
	switch value {
	case "SUCCESS":
		return CheckPassed
	case "NEUTRAL", "SKIPPED":
		return CheckSkipped
	case "FAILURE", "ERROR", "TIMED_OUT", "CANCELLED", "ACTION_REQUIRED", "STALE", "STARTUP_FAILURE":
		return CheckFailed
	default:
		return CheckPending
	}
}

func webLink(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return ""
	}
	return raw
}

func parsePullRequest(raw string, data []byte) (PullRequest, error) {
	var response struct {
		Data struct {
			Repository struct{ PullRequest ghPullRequest }
		}
		Errors []json.RawMessage
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return PullRequest{}, err
	}
	result := response.Data.Repository.PullRequest
	pr := result.PullRequest
	pr.HeadRepo = result.HeadRepository.NameWithOwner
	if len(response.Errors) > 0 || pr.State == "" {
		return PullRequest{}, errors.New("incomplete GitHub response")
	}
	threads := result.ReviewThreads
	pr.Partial = threads.TotalCount > len(threads.Nodes)
	for _, thread := range threads.Nodes {
		if thread.IsResolved || len(thread.Comments.Nodes) == 0 {
			continue
		}
		comment := thread.Comments.Nodes[0]
		pr.Comments = append(pr.Comments, PRComment{Path: thread.Path, Line: thread.Line, Outdated: thread.IsOutdated, Body: comment.Body, URL: webLink(comment.URL)})
	}
	if len(result.Commits.Nodes) == 0 {
		return pr, nil
	}
	rollup := result.Commits.Nodes[0].Commit.StatusCheckRollup
	if rollup.State != "" {
		pr.CI = checkState(rollup.State)
	}
	pr.Partial = pr.Partial || rollup.Contexts.TotalCount > len(rollup.Contexts.Nodes)
	slug, _, _ := ParseGitHubPR(raw)
	for _, node := range rollup.Contexts.Nodes {
		check := PRCheck{Name: node.Name, URL: webLink(node.DetailsURL), State: checkState(node.Conclusion)}
		if node.Context != "" {
			check = PRCheck{Name: node.Context, URL: webLink(node.TargetURL), State: checkState(node.State)}
		}
		// Use the workflow run URL supplied by GitHub, never a check provider's
		// arbitrary details URL or the job number displayed in the browser.
		id, ok := strings.CutPrefix(node.CheckSuite.WorkflowRun.URL, "https://github.com/"+slug+"/actions/runs/")
		if ok && runNumber.MatchString(id) {
			check.RunID = id
		}
		pr.Checks = append(pr.Checks, check)
	}
	return pr, nil
}

// FailedRun reads or reruns the failed jobs in one GitHub Actions workflow.
func FailedRun(ctx context.Context, raw, id string, rerun bool) (string, error) {
	slug, _, ok := ParseGitHubPR(raw)
	if !ok || !runNumber.MatchString(id) {
		return "", errors.New("invalid workflow run")
	}
	repo := "github.com/" + slug
	if rerun {
		return "", githubCommand(ctx, "run", "rerun", id, "--failed", "--repo", repo).Run()
	}
	var tail logTail
	cmd := githubCommand(ctx, "run", "view", id, "--log-failed", "--repo", repo)
	cmd.Stdout = &tail
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return tail.String(), nil
}

// Drain stdout even for very large CI jobs without retaining the entire log.
type logTail []byte

func (tail *logTail) Write(p []byte) (int, error) {
	const limit = 16 << 10
	n := len(p)
	if n >= limit {
		*tail = append((*tail)[:0], p[n-limit:]...)
	} else {
		*tail = append(*tail, p...)
		if len(*tail) > limit {
			*tail = (*tail)[len(*tail)-limit:]
		}
	}
	return n, nil
}

var logEscape = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

func (tail logTail) String() string {
	return strings.TrimSpace(logEscape.ReplaceAllString(strings.ToValidUTF8(string(tail), ""), ""))
}

// ReadCommitCI reads only the rollup for an earlier push, leaving current PR
// details and workflow actions tied to the latest head.
func ReadCommitCI(ctx context.Context, raw, head string) (CheckState, error) {
	slug, _, ok := ParseGitHubPR(raw)
	if !ok || len(head) != 40 || strings.Trim(head, "0123456789abcdef") != "" {
		return "", errors.New("invalid GitHub commit")
	}
	const query = `query($owner:String!, $repo:String!, $oid:GitObjectID!) {
	  repository(owner:$owner, name:$repo) {
	    object(oid:$oid) { ... on Commit { oid statusCheckRollup { state } } }
	  }
	}`
	owner, repo, _ := strings.Cut(slug, "/")
	out, err := githubCommand(ctx, "api", "--hostname", "github.com", "graphql", "-f", "query="+query, "-f", "owner="+owner, "-f", "repo="+repo, "-f", "oid="+head).Output()
	if err != nil {
		return "", err
	}
	var data struct {
		Data struct {
			Repository struct {
				Object struct {
					OID               string
					StatusCheckRollup struct{ State string }
				}
			}
		}
		Errors []json.RawMessage
	}
	if err := json.Unmarshal(out, &data); err != nil {
		return "", err
	}
	obj := data.Data.Repository.Object
	if obj.OID != head || len(data.Errors) > 0 {
		return "", errors.New("incomplete GitHub commit response")
	}
	return checkState(obj.StatusCheckRollup.State), nil
}
