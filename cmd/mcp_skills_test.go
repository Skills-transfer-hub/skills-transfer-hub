package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/zalando/go-keyring"

	"sth/internal/cloud"
	sthhttp "sth/internal/http"
)

func newSkillClient(t *testing.T) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := newLibraryMCPServer().Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { serverSession.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "skill-test", Version: "1"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

func TestMCPCloudSkillTools(t *testing.T) {
	keyring.MockInit()
	changeMCPWorkingDirectory(t, t.TempDir())
	t.Setenv("STH_CLOUD_API_KEY", "test-only")
	t.Setenv("STH_CLOUD_BASE_URL", "")
	t.Setenv("STH_MCP_LOCAL_ONLY", "")
	const date = "2026-12-20T15:40:00.123456+00:00"
	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	http.DefaultTransport = initRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.Header.Get("Authorization") != "Bearer test-only" || request.Header.Get("X-STH-Client") != "mcp" {
			return nil, fmt.Errorf("unauthenticated request")
		}
		data := ""
		switch request.URL.String() {
		case sthhttp.CloudBaseURL() + "/v1/library/item":
			data = `{"item":{"id":"item","kind":"artifact","title":"Test","body":"---\nname: qa\n---\nSkill"}}`
		case sthhttp.CloudBaseURL() + "/v1/library/item/events":
			data = `{}`
		case sthhttp.SkillCheckURL():
			var input struct {
				Tool string         `json:"tool"`
				Args map[string]any `json:"args"`
			}
			if err := json.NewDecoder(request.Body).Decode(&input); err != nil {
				return nil, err
			}
			switch input.Tool {
			case "skill_version":
				if input.Args["item_id"] != "item" || len(fmt.Sprint(input.Args["body_hash"])) != 64 || len(input.Args) != 2 {
					return nil, fmt.Errorf("bad body check")
				}
				data = `{"updated_at":"` + date + `"}`
			case "skill_correction":
				if input.Args["updated_at"] != date || input.Args["item_id"] != "item" {
					return nil, fmt.Errorf("bad version")
				}
				data = `{"id":"draft","check_id":"receipt","calls":8,"state":"private","review_url":"https://www.skillsth.com/review"}`
			case "skill_regression":
				if input.Args["export_codex"] == true {
					data = `{"id":"draft","check_id":"receipt","total":2,"status":"codex_ready","codex_job":"opaque data","review_url":"https://www.skillsth.com/review"}`
				} else if input.Args["codex_report"] == "report data" {
					data = `{"id":"draft","check_id":"next","total":2,"status":"improved","before":1,"after":2,"regressions":0,"review_url":"https://www.skillsth.com/review"}`
				}
			}
		}
		if data == "" {
			return nil, fmt.Errorf("unexpected request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data)), Header: make(http.Header)}, nil
	})
	ctx := context.Background()
	session := newSkillClient(t)
	tools, err := session.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 7 {
		t.Fatalf("connected tools: %v %v", tools, err)
	}
	call := func(name string, args any) *mcp.CallToolResult {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		if result.IsError {
			t.Fatalf("%s failed: %s", name, toolText(t, result))
		}
		return result
	}
	read := call("library_get", map[string]string{"id": "item"})
	if !strings.Contains(toolText(t, read), "updated_at: "+date) {
		t.Fatalf("missing timestamp: %s", toolText(t, read))
	}
	draft := call("skill_correction", skillCorrectionArgs{ItemID: "item", UpdatedAt: date, Test: correctionCase{Input: "alpha", Expected: "bravo"}, Replacement: "Use lowercase"})
	if !strings.Contains(toolText(t, draft), "8 calls") {
		t.Fatal("missing call count")
	}
	request := skillRegressionArgs{ID: "draft", CheckID: "receipt", ConfirmedCalls: 8, ExportCodex: true}
	job := call("skill_regression", request)
	data, err := json.Marshal(job.StructuredContent)
	if err != nil || !strings.Contains(string(data), `"codex_job":"opaque data"`) {
		t.Fatalf("missing structured job: %s", data)
	}
	request.ExportCodex = false
	request.CodexReport = "report data"
	report := call("skill_regression", request)
	if !strings.Contains(toolText(t, report), "1/2 → 2/2 · regressions: 0") {
		t.Fatalf("unexpected report: %s", toolText(t, report))
	}
}

func TestMCPNoSkillJobsOutsideCloud(t *testing.T) {
	keyring.MockInit()
	t.Setenv("STH_CLOUD_API_KEY", "test-only")
	t.Setenv("STH_CLOUD_BASE_URL", "")
	t.Setenv("STH_MCP_LOCAL_ONLY", "1")
	ctx := context.Background()
	for _, mode := range []string{"local", "custom", "offline"} {
		if mode == "custom" {
			t.Setenv("STH_MCP_LOCAL_ONLY", "")
			t.Setenv("STH_CLOUD_BASE_URL", "https://example.test/cli")
		}
		if mode == "offline" {
			t.Setenv("STH_CLOUD_BASE_URL", "")
			t.Setenv("STH_CLOUD_API_KEY", "")
		}
		tools, err := newSkillClient(t).ListTools(ctx, nil)
		if err != nil || len(tools.Tools) != 5 {
			t.Fatalf("unexpected %s tools: %v", mode, err)
		}
		result, _, err := handleSkillRegression(ctx, nil, skillRegressionArgs{ExportCodex: true, ConfirmedCalls: 8})
		if err != nil || !result.IsError {
			t.Fatalf("offered a job in %s mode", mode)
		}
	}
}

func TestMCPComparisonOnlyAllowsExplicitLocalExchanges(t *testing.T) {
	keyring.MockInit()
	t.Setenv("STH_CLOUD_API_KEY", "test-only")
	t.Setenv("STH_CLOUD_BASE_URL", "")
	t.Setenv("STH_MCP_LOCAL_ONLY", "")
	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	calls := 0
	http.DefaultTransport = initRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 307, Header: http.Header{"Location": {"https://example.invalid/elsewhere"}}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})
	for _, input := range []skillRegressionArgs{
		{ConfirmedCalls: 8}, {ConfirmedCalls: 8, ExportCodex: true, CodexReport: "data"}, {ConfirmedCalls: 0, ExportCodex: true}, {ConfirmedCalls: 6, ExportCodex: true}, {ConfirmedCalls: 64, ExportCodex: true},
	} {
		result, _, err := handleSkillRegression(context.Background(), nil, input)
		if err != nil || !result.IsError || calls != 0 {
			t.Fatal("ambiguous request reached STH")
		}
	}
	if _, err := cloud.RequestSkillCheck(context.Background(), "skill_version", nil); err == nil || calls != 1 {
		t.Fatal("unexpected redirect or accepted response")
	}
}
