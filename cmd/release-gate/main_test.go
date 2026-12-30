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

func TestUsage(t *testing.T) {
	if code, _, _ := runWith(t, nil, nil); code != 2 {
		t.Errorf("no args: %d", code)
	}
}
