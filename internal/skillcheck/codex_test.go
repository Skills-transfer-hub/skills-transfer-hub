package skillcheck

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func sampleCodexJob() CodexJob {
	return CodexJob{
		Protocol: codexProtocol, Fingerprint: strings.Repeat("a", 64), Calls: 4,
		Before: "Return the first date.", After: "Return only the due date.",
		Tests: []CodexCase{{Input: "Monday meeting", Expected: "None"}},
	}
}

func TestCodexJobChecksBoundsAndConsent(t *testing.T) {
	job := sampleCodexJob()
	encoded, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ReadCodexJob(strings.NewReader(string(encoded)), 4)
	if err != nil || parsed.Before != job.Before || parsed.Tests[0].Expected != "None" {
		t.Fatalf("invalid job: %v", err)
	}
	for _, test := range []struct {
		source string
		calls  int
	}{
		{string(encoded), 2},
		{strings.Replace(string(encoded), "Monday", "sk-"+strings.Repeat("A", 24), 1), 4},
		{strings.Replace(string(encoded), "None", "", 1), 4},
		{strings.Replace(string(encoded), "v1", "v2", 1), 4},
		{strings.Replace(string(encoded), "Return only the due date.", "Return the first date.", 1), 4},
		{strings.Replace(string(encoded), `"protocol"`, `"command":"bad","protocol"`, 1), 4},
		{string(encoded) + "{}", 4},
		{strings.Repeat(" ", 512*1024) + string(encoded), 4},
	} {
		if _, err := ReadCodexJob(strings.NewReader(test.source), test.calls); err == nil {
			t.Fatal("accepted invalid job")
		}
	}
}

func TestCodexBlindGenerationAndIndependentReview(t *testing.T) {
	job := sampleCodexJob()
	calls := 0
	invoke := func(_ context.Context, prompt, schema string, fields map[string]string, target any) error {
		calls++
		if !json.Valid([]byte(schema)) || fields["input"] != job.Tests[0].Input || fields["skill"] != job.Before {
			t.Fatal("wrong request")
		}
		if calls == 1 {
			if len(fields) != 2 || fields["expected"] != "" || schema != generationSchema || prompt != runPrompt {
				t.Fatal("generation was not blind")
			}
			return decodeCodexJSON([]byte(`{"actual":"Monday"}`), target)
		}
		if fields["actual"] != "Monday" || fields["expected"] != "None" || schema != verdictSchema || prompt != codexReviewPrompt {
			t.Fatal("invalid review inputs")
		}
		return decodeCodexJSON([]byte(`{"verdict":"fail","reason":"Meeting date","suggestion":"Require explicit due dates","edit":{"original":"Return the first date.","replacement":"Only return explicit due dates."}}`), target)
	}
	answer, err := runCodexTrial(context.Background(), invoke, job.Before, job.Tests[0])
	if err != nil || calls != 2 || answer.Actual != "Monday" || answer.Verdict != "fail" || answer.Edit == nil {
		t.Fatalf("unexpected answer: %+v %v", answer, err)
	}
}

func TestCodexSafetySettings(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "unused")
	t.Setenv("CODEX_API_KEY", "unused")
	t.Setenv("STH_CLOUD_API_KEY", "unused")
	t.Setenv("OPENAI_BASE_URL", "https://example.invalid")
	for _, entry := range codexEnvironment() {
		if strings.Contains(entry, "unused") || strings.Contains(entry, "example.invalid") {
			t.Fatal("unexpected credential or provider in Codex environment")
		}
	}
	flags := strings.Join(codexArguments("schema.json", "output.json"), " ")
	for _, setting := range []string{"--ephemeral", "--ignore-user-config", "--sandbox read-only", "--disable shell_tool", "--disable unified_exec", "--disable apps", "--disable plugins", "--disable computer_use", "--disable hooks", `web_search="disabled"`, `approval_policy="never"`} {
		if !strings.Contains(flags, setting) {
			t.Fatal(setting)
		}
	}
	if !strings.HasSuffix(flags, " -") {
		t.Fatal("the input must be passed on stdin")
	}
}

func TestCodexInvalidResultStopsRun(t *testing.T) {
	job := sampleCodexJob()
	for _, raw := range []string{`{"actual":""}`, `{"actual":"ok","extra":true}`, `{"actual":"sk-1234567890123456789012"}`, `{"actual":"ok"}{}`} {
		calls := 0
		invoke := func(_ context.Context, _, _ string, _ map[string]string, target any) error {
			calls++
			return decodeCodexJSON([]byte(raw), target)
		}
		if _, err := runCodexTrial(context.Background(), invoke, job.Before, job.Tests[0]); err == nil || calls != 1 {
			t.Fatal("accepted an invalid response")
		}
	}
}
