package logging

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestLevelFiltering(t *testing.T) {
	cases := []struct {
		level string
		want  []string
	}{
		{"debug", []string{"d", "i", "w", "e"}},
		{"info", []string{"i", "w", "e"}},
		{"warn", []string{"w", "e"}},
		{"error", []string{"e"}},
	}
	for _, c := range cases {
		t.Run(c.level, func(t *testing.T) {
			var buf bytes.Buffer
			log, err := New(&buf, c.level, "json")
			if err != nil {
				t.Fatal(err)
			}
			log.Debug("d")
			log.Info("i")
			log.Warn("w")
			log.Error("e")
			var got []string
			for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
				var rec struct{ Msg string }
				if err := json.Unmarshal([]byte(line), &rec); err != nil {
					t.Fatalf("not JSON: %q", line)
				}
				got = append(got, rec.Msg)
			}
			if strings.Join(got, ",") != strings.Join(c.want, ",") {
				t.Fatalf("messages = %v, want %v", got, c.want)
			}
		})
	}
}

func TestFormats(t *testing.T) {
	var buf bytes.Buffer
	log, err := New(&buf, "info", "json")
	if err != nil {
		t.Fatal(err)
	}
	log.Info("starting", "version", "dev")
	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil || rec["msg"] != "starting" || rec["version"] != "dev" {
		t.Fatalf("json output = %q (%v)", buf.String(), err)
	}

	buf.Reset()
	log, err = New(&buf, "info", "text")
	if err != nil {
		t.Fatal(err)
	}
	log.Info("starting", "version", "dev")
	if out := buf.String(); !strings.Contains(out, "msg=starting") || !strings.Contains(out, "version=dev") {
		t.Fatalf("text output = %q", out)
	}
}

func TestInvalidSettings(t *testing.T) {
	if _, err := New(&bytes.Buffer{}, "trace", "json"); err == nil {
		t.Error("level trace accepted")
	}
	if _, err := New(&bytes.Buffer{}, "info", "xml"); err == nil {
		t.Error("format xml accepted")
	}
}
