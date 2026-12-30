package release

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var goodPR = PullRequest{
	Base:           PRBase{Ref: "main", Repo: PRRepo{FullName: "bart-sysf/vault-gate-mcp"}},
	MergedAt:       "2026-12-04T00:00:00Z",
	MergeCommitSHA: "abc",
}

func TestAuthorize(t *testing.T) {
	common := func() AuthorizeInput {
		return AuthorizeInput{Event: "push", Ref: "refs/heads/main", Repository: "bart-sysf/vault-gate-mcp",
			ExpectedRepository: "bart-sysf/vault-gate-mcp", Commit: "abc", CurrentMain: "abc",
			PullRequests: []PullRequest{goodPR}}
	}
	if !Authorize(common()) {
		t.Fatal("merged PR on current main denied")
	}
	for name, change := range map[string]func(*AuthorizeInput){
		"pull_request":      func(in *AuthorizeInput) { in.Event = "pull_request" },
		"workflow_dispatch": func(in *AuthorizeInput) { in.Event = "workflow_dispatch" },
		"other branch":      func(in *AuthorizeInput) { in.Ref = "refs/heads/topic" },
		"fork":              func(in *AuthorizeInput) { in.Repository = "fork/vault-gate-mcp" },
		"unrelated commit":  func(in *AuthorizeInput) { in.Commit = "unrelated" },
		"PR into develop": func(in *AuthorizeInput) {
			pr := goodPR
			pr.Base.Ref = "develop"
			in.PullRequests = []PullRequest{pr}
		},
		"unmerged PR": func(in *AuthorizeInput) {
			pr := goodPR
			pr.MergedAt = ""
			in.PullRequests = []PullRequest{pr}
		},
		"no PR":                 func(in *AuthorizeInput) { in.PullRequests = nil },
		"stale without release": func(in *AuthorizeInput) { in.CurrentMain = "newer" },
	} {
		in := common()
		change(&in)
		if Authorize(in) {
			t.Errorf("%s: authorized", name)
		}
	}
	in := common()
	in.CurrentMain, in.ExistingRelease = "newer", true
	if !Authorize(in) {
		t.Error("retry of an existing release after main advanced: denied")
	}
}

func TestResolvePriorRelease(t *testing.T) {
	valid := Candidate{Tag: "v1.2.3", Version: "1.2.3", Commit: "abc", ReleaseExists: true}
	if got := ResolvePriorRelease("abc", []Candidate{valid}); got == nil || *got != valid {
		t.Errorf("valid: %+v", got)
	}
	for name, c := range map[string]Candidate{
		"other commit": {Tag: "v1.2.3", Version: "1.2.3", Commit: "unrelated", ReleaseExists: true},
		"no release":   {Tag: "v1.2.3", Version: "1.2.3", Commit: "abc"},
		"pre-release":  {Tag: "v1.2.3-beta", Version: "1.2.3-beta", Commit: "abc", ReleaseExists: true},
	} {
		if got := ResolvePriorRelease("abc", []Candidate{c}); got != nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if ResolvePriorRelease("abc", nil) != nil {
		t.Error("empty")
	}
}

func TestClassifyReleaseLookup(t *testing.T) {
	if ok, err := ClassifyReleaseLookup(0, ""); !ok || err != nil {
		t.Error("status 0")
	}
	if ok, err := ClassifyReleaseLookup(1, "HTTP 404: Not Found"); ok || err != nil {
		t.Error("404")
	}
	for _, stderr := range []string{"could not resolve host", "HTTP 403: Forbidden"} {
		if _, err := ClassifyReleaseLookup(1, stderr); err == nil || !strings.Contains(err.Error(), "could not verify GitHub release") {
			t.Errorf("%s: err = %v", stderr, err)
		}
	}
}

func TestReleaseConfig(t *testing.T) {
	data, err := os.ReadFile("../../.releaserc.json")
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Branches  []string          `json:"branches"`
		TagFormat string            `json:"tagFormat"`
		Plugins   []json.RawMessage `json:"plugins"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.TagFormat != "v${version}" || !reflect.DeepEqual(cfg.Branches, []string{"main"}) {
		t.Errorf("tagFormat %q, branches %q", cfg.TagFormat, cfg.Branches)
	}
	var analyzer struct {
		Preset       string `json:"preset"`
		ReleaseRules []struct {
			Type, Release string
		} `json:"releaseRules"`
	}
	for _, p := range cfg.Plugins {
		var pair []json.RawMessage
		var name string
		if json.Unmarshal(p, &pair) == nil && len(pair) == 2 && json.Unmarshal(pair[0], &name) == nil &&
			name == "@semantic-release/commit-analyzer" {
			if err := json.Unmarshal(pair[1], &analyzer); err != nil {
				t.Fatal(err)
			}
		}
	}
	rules := map[string]string{}
	for _, r := range analyzer.ReleaseRules {
		rules[r.Type] = r.Release
	}
	if analyzer.Preset != "angular" || !reflect.DeepEqual(rules, map[string]string{"breaking": "major", "feat": "minor", "fix": "patch", "chore": "patch"}) {
		t.Errorf("preset %q, rules %v", analyzer.Preset, rules)
	}
}

func TestReleaseVersion(t *testing.T) {
	if v, retry := ReleaseVersion(true, "1.2.3", nil); v != "1.2.3" || retry {
		t.Errorf("new release: %q %v", v, retry)
	}
	if v, retry := ReleaseVersion(false, "", &Candidate{Version: "1.2.3"}); v != "1.2.3" || !retry {
		t.Errorf("existing: %q %v", v, retry)
	}
	if v, _ := ReleaseVersion(false, "", nil); v != "" {
		t.Errorf("none: %q", v)
	}
}

func TestImageTagAction(t *testing.T) {
	if a, err := ImageTagAction(false, "no such manifest: ghcr.io/x/y:1.0.0"); a != "publish" || err != nil {
		t.Errorf("missing: %q %v", a, err)
	}
	if a, err := ImageTagAction(false, "manifest unknown"); a != "publish" || err != nil {
		t.Errorf("manifest unknown: %q %v", a, err)
	}
	if a, err := ImageTagAction(true, "{}"); a != "preserve" || err != nil {
		t.Errorf("found: %q %v", a, err)
	}
	if _, err := ImageTagAction(false, "denied"); err == nil {
		t.Error("denied: no error")
	}
}

func TestNextVersion(t *testing.T) {
	for _, c := range []struct {
		last     string
		messages []string
		want     string
	}{
		{"1.12.0", []string{"fix: a", "Merge pull request #19 from x"}, "1.12.1"},
		{"1.12.0", []string{"feat: x", "fix: y"}, "1.13.0"},
		{"1.12.0", []string{"breaking: drop"}, "2.0.0"},
		{"1.12.0", []string{"feat: x\n\nBREAKING CHANGE: y"}, "2.0.0"},
		{"1.12.0", []string{"chore(deps): bump"}, "1.12.1"},
		{"1.12.0", []string{"docs: x"}, "1.12.0"},
		{"1.9.3", []string{"feat: x"}, "1.10.0"},
	} {
		if got := NextVersion(c.last, c.messages); got != c.want {
			t.Errorf("NextVersion(%s, %q) = %s, want %s", c.last, c.messages, got, c.want)
		}
	}
}

// TestGitLookups runs the git-backed lookups against a scratch repository:
// an original run can recover its own release after main advances.
func TestGitLookups(t *testing.T) {
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false",
			"-c", "user.name=Release Fixtures", "-c", "user.email=release@example.invalid"}, args...)...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "--initial-branch=main")
	git("commit", "--allow-empty", "-m", "feat: first")
	if v, err := NextVersionFromGit(repo); err != nil || v != "1.0.0" {
		t.Errorf("no tag: %q %v", v, err)
	}
	git("tag", "v0.0.1")
	git("commit", "--allow-empty", "-m", "chore: release 1.0.0 [skip ci]")
	git("tag", "v1.0.0")
	git("commit", "--allow-empty", "-m", "fix: later main")
	if v, err := NextVersionFromGit(repo); err != nil || v != "1.0.1" {
		t.Errorf("after v1.0.0: %q %v", v, err)
	}

	// Two released tags, one tag without a release and a pre-release tag, all on the approved commit.
	git("commit", "--allow-empty", "-m", "feat: approved merge")
	approved := git("rev-parse", "HEAD")
	for _, tag := range []string{"v1.9.0", "v1.10.0", "v1.11.0", "v2.0.0-beta"} {
		git("tag", tag)
	}
	git("commit", "--allow-empty", "-m", "docs: later main")

	gh := filepath.Join(t.TempDir(), "gh")
	script := "#!/bin/sh\ncase \"$3\" in v1.9.0|v1.10.0|v2.0.0-beta) exit 0 ;; esac\necho 'release not found' >&2\nexit 1\n"
	if err := os.WriteFile(gh, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := PriorRelease(repo, approved, gh)
	if err != nil || got == nil || got.Version != "1.10.0" {
		t.Errorf("approved: %+v %v", got, err)
	}
	if got, err := PriorRelease(repo, git("rev-parse", "HEAD"), gh); err != nil || got != nil {
		t.Errorf("later main: %+v %v", got, err)
	}
}
