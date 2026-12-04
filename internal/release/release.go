// Package release holds the rules that gate a release: which commits may be
// released, which version semantic-release will publish, and whether a
// container image tag may be pushed. The CI workflow calls them through
// cmd/release-gate.
package release

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

// PRRepo, PRBase and PullRequest mirror the fields of the GitHub API's
// "pull requests associated with a commit" response that the gate reads.
type PRRepo struct {
	FullName string `json:"full_name"`
}

// PRBase is a pull request's base branch.
type PRBase struct {
	Ref  string `json:"ref"`
	Repo PRRepo `json:"repo"`
}

// PullRequest is one pull request associated with a commit.
type PullRequest struct {
	Base           PRBase `json:"base"`
	MergedAt       string `json:"merged_at"`
	MergeCommitSHA string `json:"merge_commit_sha"`
}

// AuthorizeInput describes the workflow run asking to release.
type AuthorizeInput struct {
	Event, Ref, Repository, ExpectedRepository string
	Commit                                     string // the pushed commit
	PullRequests                               []PullRequest
	CurrentMain                                string // the current head of main
	ExistingRelease                            bool   // a release already exists for Commit
}

// Authorize allows a release only for a push to main in the expected
// repository whose commit is the merge commit of a merged pull request into
// main. A new release also needs main to still point at that commit; a retry
// of an existing release does not.
func Authorize(in AuthorizeInput) bool {
	if in.Event != "push" || in.Ref != "refs/heads/main" || in.Repository != in.ExpectedRepository {
		return false
	}
	merged := false
	for _, pr := range in.PullRequests {
		if pr.Base.Ref == "main" && pr.Base.Repo.FullName == in.ExpectedRepository && pr.MergedAt != "" &&
			pr.MergeCommitSHA == in.Commit {
			merged = true
		}
	}
	return merged && (in.ExistingRelease || in.CurrentMain == in.Commit)
}

// Candidate is a release tag considered as the release of an approved commit.
type Candidate struct {
	Tag           string `json:"tag"`
	Version       string `json:"version"`
	Parent        string `json:"-"` // parent of the tagged release commit
	Message       string `json:"-"` // message of the tagged release commit
	ReleaseExists bool   `json:"-"` // a GitHub release exists for the tag
}

func releaseMessage(version string) string { return "chore: release " + version + " [skip ci]" }

// ResolvePriorRelease returns the release made for approvedSHA: a tag on a
// release commit whose parent is approvedSHA, with a GitHub release.
func ResolvePriorRelease(approvedSHA string, candidates []Candidate) *Candidate {
	for _, c := range candidates {
		if c.Parent == approvedSHA && strings.TrimSpace(c.Message) == releaseMessage(c.Version) && c.ReleaseExists {
			return &c
		}
	}
	return nil
}

var notFoundRe = regexp.MustCompile(`(?i)HTTP 404|release not found`)

// ClassifyReleaseLookup interprets `gh release view`: exit 0 means the
// release exists, a 404 means it doesn't, anything else is an error so the
// gate fails closed.
func ClassifyReleaseLookup(status int, stderr string) (bool, error) {
	if status == 0 {
		return true, nil
	}
	if notFoundRe.MatchString(stderr) {
		return false, nil
	}
	if stderr == "" {
		stderr = "unknown gh error"
	}
	return false, fmt.Errorf("could not verify GitHub release: %s", stderr)
}

// ReleaseVersion picks the version whose image to publish: an existing
// release for the approved commit (a retry), else a release semantic-release
// just published, else "" (nothing to publish).
func ReleaseVersion(published bool, version string, existing *Candidate) (string, bool) {
	if existing != nil && existing.Version != "" {
		return existing.Version, true
	}
	if published && version != "" {
		return version, false
	}
	return "", false
}

var missingManifestRe = regexp.MustCompile(`(?i)no such manifest|manifest unknown|name unknown|: not found(\s|$)`)

// ImageTagAction decides from `docker manifest inspect` whether to push a
// version tag: "publish" when it is confirmed missing, "preserve" when it
// exists (tags are immutable), and an error otherwise.
func ImageTagAction(found bool, output string) (string, error) {
	if found {
		return "preserve", nil
	}
	if missingManifestRe.MatchString(output) {
		return "publish", nil
	}
	return "", fmt.Errorf("could not verify whether the image tag exists: %s", output)
}

var typeRe = regexp.MustCompile(`^(\w+)(?:\([^)]*\))?: `)
var breakingRe = regexp.MustCompile(`(?m)^BREAKING CHANGE`)

// NextVersion returns the version semantic-release publishes after last for
// these commit messages: breaking → major, feat → minor, fix, chore, perf and
// revert → patch, anything else → no release (last is returned).
func NextVersion(last string, messages []string) string {
	bump := 0 // 0 none, 1 patch, 2 minor, 3 major
	for _, m := range messages {
		typ := ""
		if sm := typeRe.FindStringSubmatch(m); sm != nil {
			typ = sm[1]
		}
		next := 0
		switch {
		case typ == "breaking" || breakingRe.MatchString(m):
			next = 3
		case typ == "feat":
			next = 2
		case typ == "fix" || typ == "chore" || typ == "perf" || typ == "revert":
			next = 1
		}
		bump = max(bump, next)
	}
	if bump == 0 {
		return last
	}
	parts := strings.Split(last, ".")
	n := make([]int, 3)
	for i := 0; i < 3 && i < len(parts); i++ {
		n[i], _ = strconv.Atoi(parts[i])
	}
	switch bump {
	case 3:
		return fmt.Sprintf("%d.0.0", n[0]+1)
	case 2:
		return fmt.Sprintf("%d.%d.0", n[0], n[1]+1)
	}
	return fmt.Sprintf("%d.%d.%d", n[0], n[1], n[2]+1)
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(ee.Stderr)))
		}
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}

// NextVersionFromGit returns the version the next release of HEAD in dir
// gets: 1.0.0 without a v* tag, otherwise NextVersion over the commits since
// the latest tag reachable from HEAD.
func NextVersionFromGit(dir string) (string, error) {
	tag, err := git(dir, "describe", "--tags", "--abbrev=0", "--match", "v*", "HEAD")
	if err != nil || tag == "" {
		return "1.0.0", nil
	}
	log, err := git(dir, "log", "--format=%B%x00", tag+"..HEAD")
	if err != nil {
		return "", err
	}
	var messages []string
	for _, m := range strings.Split(log, "\x00") {
		if m = strings.TrimSpace(m); m != "" {
			messages = append(messages, m)
		}
	}
	return NextVersion(strings.TrimPrefix(tag, "v"), messages), nil
}

// PriorRelease finds the release already made for approvedSHA in the
// repository at dir, checking candidate tags with `<gh> release view`.
func PriorRelease(dir, approvedSHA, gh string) (*Candidate, error) {
	list, err := git(dir, "tag", "--list", "v*", "--sort=-version:refname")
	if err != nil {
		return nil, err
	}
	var candidates []Candidate
	for _, tag := range strings.Fields(list) {
		commit, err := git(dir, "rev-list", "-n", "1", tag)
		if err != nil {
			return nil, err
		}
		parent, _ := git(dir, "rev-parse", commit+"^") // a root commit has no parent
		message, err := git(dir, "show", "-s", "--format=%B", commit)
		if err != nil {
			return nil, err
		}
		c := Candidate{Tag: tag, Version: strings.TrimPrefix(tag, "v"), Parent: parent, Message: message}
		if parent == approvedSHA && strings.TrimSpace(message) == releaseMessage(c.Version) {
			cmd := exec.Command(gh, "release", "view", tag)
			cmd.Dir = dir
			var stderr strings.Builder
			cmd.Stderr = &stderr
			status := 0
			if err := cmd.Run(); err != nil {
				var ee *exec.ExitError
				if !errors.As(err, &ee) {
					return nil, fmt.Errorf("could not verify GitHub release: %w", err)
				}
				status = ee.ExitCode()
			}
			if c.ReleaseExists, err = ClassifyReleaseLookup(status, stderr.String()); err != nil {
				return nil, err
			}
		}
		candidates = append(candidates, c)
	}
	return ResolvePriorRelease(approvedSHA, candidates), nil
}
