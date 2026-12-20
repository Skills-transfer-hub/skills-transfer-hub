package cmd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"sth/internal/fs"
	"sth/internal/skillcheck"
)

func TestCheckAuthorFlow(t *testing.T) {
	chdirToTemp(t)
	withTempUserConfig(t)
	if _, err := fs.SetTelemetryMode(fs.TelemetryAnonymous, "test"); err != nil {
		t.Fatal(err)
	}
	hits, server := newTelemetryHits(t)
	application := newTestApp(t, server)
	var stdout bytes.Buffer
	application.stdout = &stdout
	if err := application.run([]string{"check", "--demo"}); err != nil || !strings.Contains(stdout.String(), "security/override") {
		t.Fatalf("%v: %s", err, stdout.String())
	}
	if err := application.runNew([]string{"skills/custom"}); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	if err := application.run([]string{"check", "skills/custom", "--strict", "--json"}); err == nil {
		t.Fatal("expected unfinished draft to fail in strict mode")
	}
	var report skillcheck.Report
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || len(report.Findings) == 0 || report.Findings[0].Code != "placeholder" {
		t.Fatalf("%v: %s", err, stdout.String())
	}
	for layout, path := range map[string]string{packLayoutFlat: "flat/sample-skill", packLayoutMultiStack: "multi-stack/skills/sample"} {
		if err := scaffoldPack(layout, "demo", layout); err != nil {
			t.Fatal(err)
		}
		if err := application.run([]string{"check", path, "--strict"}); err != nil {
			t.Fatal(err)
		}
	}
	if hits.anon != 0 || hits.auth != 0 {
		t.Fatal("check sent telemetry")
	}
}
