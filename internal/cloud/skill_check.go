package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	sthhttp "sth/internal/http"
)

type SkillResult struct {
	ID          string `json:"id,omitempty"`
	CheckID     string `json:"check_id,omitempty"`
	Calls       int    `json:"calls,omitempty"`
	ReviewURL   string `json:"review_url,omitempty"`
	State       string `json:"state,omitempty"`
	UpdatedAt   string `json:"updated_at,omitempty"`
	CodexJob    string `json:"codex_job,omitempty"`
	Status      string `json:"status,omitempty"`
	Model       string `json:"model,omitempty"`
	Before      *int   `json:"before,omitempty"`
	After       *int   `json:"after,omitempty"`
	Total       int    `json:"total,omitempty"`
	Regressions *int   `json:"regressions,omitempty"`
}

func RequestSkillCheck(ctx context.Context, tool string, arguments any) (SkillResult, error) {
	endpoint := sthhttp.SkillCheckURL()
	if endpoint == "" {
		return SkillResult{}, errors.New("skill corrections require the STH Cloud endpoint")
	}
	if tool != "skill_version" && tool != "skill_correction" && tool != "skill_regression" {
		return SkillResult{}, errors.New("unsupported skill check")
	}
	payload, err := json.Marshal(struct {
		Tool string `json:"tool"`
		Args any    `json:"args"`
	}{tool, arguments})
	if err != nil || len(payload) > 1550000 {
		return SkillResult{}, errors.New("invalid or oversized skill check")
	}
	request, err := authorizedRequest(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return SkillResult{}, err
	}
	client := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return SkillResult{}, errors.New("skill check unavailable, reopen the private review before retrying")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return SkillResult{}, skillCheckError(response)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	var result SkillResult
	if err != nil || len(data) > maxResponseBytes || json.Unmarshal(data, &result) != nil {
		return SkillResult{}, errors.New("invalid skill check response")
	}
	return result, nil
}

func skillCheckError(response *http.Response) error {
	var issue struct {
		Code string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(response.Body, 2048)).Decode(&issue)
	switch issue.Code {
	case "invalid":
		return errors.New("check the fictional cases, single instruction edit or Codex report")
	case "stale":
		return errors.New("reopen the private review, the version, receipt or call count changed")
	case "quota", "limit", "MCP_RATE_LIMIT":
		return errors.New("STH skill test or rate limit reached")
	case "MCP_PLAN_REQUIRED":
		return errors.New("the active organization needs the STH remote MCP capability for corrections")
	}
	if response.StatusCode == http.StatusForbidden || response.StatusCode == http.StatusUnauthorized {
		return errors.New("verify your assigned STH license, active organization and MCP permissions")
	}
	return fmt.Errorf("skill check unavailable (HTTP %d), reopen the private review before retrying", response.StatusCode)
}
