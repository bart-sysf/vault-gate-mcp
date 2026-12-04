// Command release-gate applies the release rules in CI. It is not part of
// the server image. Inputs come from environment variables so workflow
// expressions never reach a shell command line.
//
//	release-gate next-version              print the version the next release gets
//	release-gate prior-release <sha>       print the release made for sha as JSON, or null
//	release-gate authorize                 exit 0 when this run may release
//	release-gate release-version           print the version whose image to publish, or nothing
//	release-gate image-action              print publish or preserve for a version tag
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/bart-sysf/vault-gate-mcp/internal/release"
)

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

func run(args []string, env func(string) string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: release-gate next-version|prior-release <sha>|authorize|release-version|image-action")
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "release-gate:", err)
		return 1
	}
	switch args[0] {
	case "next-version":
		v, err := release.NextVersionFromGit(".")
		if err != nil {
			return fail(err)
		}
		fmt.Fprintln(stdout, v)
	case "prior-release":
		if len(args) != 2 || args[1] == "" {
			return fail(fmt.Errorf("prior-release needs the approved commit SHA"))
		}
		c, err := release.PriorRelease(".", args[1], "gh")
		if err != nil {
			return fail(err)
		}
		out, _ := json.Marshal(c)
		fmt.Fprintln(stdout, string(out))
	case "authorize":
		var prs []release.PullRequest
		if err := json.Unmarshal([]byte(env("PRS_JSON")), &prs); err != nil {
			return fail(fmt.Errorf("PRS_JSON: %w", err))
		}
		prior, err := priorFromEnv(env)
		if err != nil {
			return fail(err)
		}
		ok := release.Authorize(release.AuthorizeInput{
			Event: env("EVENT_NAME"), Ref: env("EVENT_REF"), Repository: env("REPOSITORY"),
			ExpectedRepository: env("EXPECTED_REPOSITORY"), Commit: env("EVENT_SHA"),
			PullRequests: prs, CurrentMain: env("CURRENT_MAIN"), ExistingRelease: prior != nil,
		})
		if !ok {
			return fail(fmt.Errorf("release denied: no merged pull request into main for this commit, or main moved on with no release for it"))
		}
	case "release-version":
		prior, err := priorFromEnv(env)
		if err != nil {
			return fail(err)
		}
		if v, _ := release.ReleaseVersion(env("RELEASED") == "true", env("RELEASE_VERSION"), prior); v != "" {
			fmt.Fprintln(stdout, v)
		}
	case "image-action":
		action, err := release.ImageTagAction(env("MANIFEST_FOUND") == "true", env("MANIFEST_OUTPUT"))
		if err != nil {
			return fail(err)
		}
		fmt.Fprintln(stdout, action)
	default:
		fmt.Fprintf(stderr, "release-gate: unknown command %q\n", args[0])
		return 2
	}
	return 0
}

// priorFromEnv decodes PRIOR_RELEASE_JSON, the output of prior-release.
func priorFromEnv(env func(string) string) (*release.Candidate, error) {
	raw := env("PRIOR_RELEASE_JSON")
	if raw == "" || raw == "null" {
		return nil, nil
	}
	var c release.Candidate
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return nil, fmt.Errorf("PRIOR_RELEASE_JSON: %w", err)
	}
	return &c, nil
}
