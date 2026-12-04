package main

import (
	"bytes"
	"strings"
	"testing"
)

func runWith(t *testing.T, args []string, vars map[string]string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(args, func(k string) string { return vars[k] }, &out, &errb)
	return code, strings.TrimSpace(out.String()), errb.String()
}

func TestAuthorize(t *testing.T) {
	vars := map[string]string{
		"EVENT_NAME": "push", "EVENT_REF": "refs/heads/main", "REPOSITORY": "o/r", "EXPECTED_REPOSITORY": "o/r",
		"EVENT_SHA": "abc", "CURRENT_MAIN": "abc",
		"PRS_JSON": `[{"base":{"ref":"main","repo":{"full_name":"o/r"}},"merged_at":"2026-12-04T00:00:00Z","merge_commit_sha":"abc"}]`,
	}
	if code, _, errs := runWith(t, []string{"authorize"}, vars); code != 0 {
		t.Fatalf("merged PR: %d %s", code, errs)
	}
	vars["CURRENT_MAIN"] = "newer"
	if code, _, errs := runWith(t, []string{"authorize"}, vars); code != 1 || !strings.Contains(errs, "release denied") {
		t.Errorf("stale: %d %s", code, errs)
	}
	vars["PRIOR_RELEASE_JSON"] = `{"tag":"v1.0.0","version":"1.0.0"}`
	if code, _, errs := runWith(t, []string{"authorize"}, vars); code != 0 {
		t.Errorf("stale with prior release: %d %s", code, errs)
	}
	vars["PRS_JSON"] = "not json"
	if code, _, _ := runWith(t, []string{"authorize"}, vars); code != 1 {
		t.Errorf("bad JSON: %d", code)
	}
}

func TestReleaseVersionAndImageAction(t *testing.T) {
	if _, out, _ := runWith(t, []string{"release-version"}, map[string]string{"RELEASED": "true", "RELEASE_VERSION": "1.2.0"}); out != "1.2.0" {
		t.Errorf("published: %q", out)
	}
	if _, out, _ := runWith(t, []string{"release-version"}, map[string]string{"PRIOR_RELEASE_JSON": `{"tag":"v1.1.0","version":"1.1.0"}`}); out != "1.1.0" {
		t.Errorf("retry: %q", out)
	}
	if code, out, _ := runWith(t, []string{"release-version"}, map[string]string{"RELEASED": "false", "PRIOR_RELEASE_JSON": "null"}); code != 0 || out != "" {
		t.Errorf("none: %d %q", code, out)
	}
	if _, out, _ := runWith(t, []string{"image-action"}, map[string]string{"MANIFEST_OUTPUT": "manifest unknown"}); out != "publish" {
		t.Errorf("missing: %q", out)
	}
	if code, _, _ := runWith(t, []string{"image-action"}, map[string]string{"MANIFEST_OUTPUT": "unauthorized"}); code != 1 {
		t.Errorf("unknown output: %d", code)
	}
	if code, _, _ := runWith(t, nil, nil); code != 2 {
		t.Errorf("no args: %d", code)
	}
}
