package skillcheck

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type testTransport func(*http.Request) (*http.Response, error)

func (transport testTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func interceptOpenAI(t *testing.T, reply func(string) string) {
	t.Helper()
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	http.DefaultTransport = testTransport(func(request *http.Request) (*http.Response, error) {
		if request.URL.String() != "https://api.openai.com/v1/responses" || request.Header.Get("Authorization") != "Bearer test-api-token" {
			t.Fatal("unexpected destination or authorization")
		}
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), `"store":false`) || strings.Contains(string(body), "test-api-token") {
			t.Fatal("unsafe request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply(string(body))))}, nil
	})
}

func TestAIBlindTrials(t *testing.T) {
	calls := 0
	interceptOpenAI(t, func(payload string) string {
		calls++
		text := "actual"
		if calls%2 == 1 {
			if strings.Contains(payload, "hidden") || strings.Contains(payload, "json_schema") {
				t.Fatal("generation saw the answer")
			}
		} else {
			if !strings.Contains(payload, "hidden") || !strings.Contains(payload, "json_schema") || !strings.Contains(payload, "actual") {
				t.Fatal("missing evaluation input")
			}
			text = `{"verdict":"fail","reason":"Missing field","suggestion":"Require a date."}`
		}
		encoded, _ := json.Marshal(text)
		return `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":` + string(encoded) + `}]}]}`
	})
	report := CheckText("sample", strings.Split(Example("sample"), "## Demo")[0]+"## Démo\nEntrée : test\nAttendu : hidden\nEntrée : autre\nAttendu : hidden2")
	report.Evaluate(context.Background(), "test-api-token", "")
	if calls != 4 || !report.Failed(false) || len(report.AI.Trials) != 2 || report.AI.Trials[0].Suggestion != "Require a date." {
		t.Fatal(report.AI)
	}
}

func TestAIRejectsInvalidInputBeforeNetwork(t *testing.T) {
	interceptOpenAI(t, func(string) string { t.Fatal("unexpected call"); return "" })
	for _, source := range []string{Draft, Example("sample") + "\nInput: orphan", Example("sample") + "\n## Files\ntoken=123456789012345", Example("sample") + strings.Repeat("Input: more\nExpected: value\n", 3)} {
		report := CheckText("sample", source)
		report.Evaluate(context.Background(), "test-api-token", "")
		if report.AI.Error == "" || !report.Failed(false) {
			t.Fatal("unsafe or malformed case accepted")
		}
	}
}

func TestAIRejectsIncompleteResult(t *testing.T) {
	interceptOpenAI(t, func(string) string { return `{"status":"incomplete","output":[]}` })
	report := CheckText("sample", Example("sample"))
	report.Evaluate(context.Background(), "test-api-token", "")
	if report.AI.Error == "" || !report.Failed(false) {
		t.Fatal(report.AI)
	}
}

func TestAIVerdictAndExactMatch(t *testing.T) {
	verdict := "pass"
	interceptOpenAI(t, func(payload string) string {
		text := "Friday"
		if strings.Contains(payload, "json_schema") {
			text = `{"verdict":"` + verdict + `","reason":"Date matches","suggestion":"Test a missing date."}`
		}
		encoded, _ := json.Marshal(text)
		return `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":` + string(encoded) + `}]}]}`
	})
	report := CheckText("sample", strings.Split(Example("sample"), "## Demo")[0]+"## Demo\nInput: Deadline Friday\nExpected: Friday")
	report.Evaluate(context.Background(), "test-api-token", "")
	if report.Failed(true) || !report.AI.Trials[0].Exact {
		t.Fatal(report.AI)
	}
	verdict = "uncertain"
	report.Evaluate(context.Background(), "test-api-token", "")
	if !report.Failed(false) {
		t.Fatal("uncertain review must not pass even on an exact match")
	}
}
