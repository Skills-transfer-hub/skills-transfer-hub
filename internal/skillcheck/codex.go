package skillcheck

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const codexProtocol = "sth.codex.v1"
const codexReviewPrompt = reviewPrompt + " Return one safe general instruction change in edit when justified, otherwise null. For a replacement, copy the exact existing instruction line to original. For an addition use an empty original. Use one line of plain text under 600 characters. Never edit frontmatter, permissions, safety rules, or examples. Never include a test answer or case-specific data, commands, or links."
const generationSchema = `{"type":"object","properties":{"actual":{"type":"string"}},"required":["actual"],"additionalProperties":false}`
const verdictSchema = `{"type":"object","properties":{"verdict":{"type":"string","enum":["pass","fail","uncertain"]},"reason":{"type":"string"},"suggestion":{"type":"string"},"edit":{"anyOf":[{"type":"object","properties":{"original":{"type":"string"},"replacement":{"type":"string"}},"required":["original","replacement"],"additionalProperties":false},{"type":"null"}]}},"required":["verdict","reason","suggestion","edit"],"additionalProperties":false}`

type CodexCase struct {
	Input    string `json:"input"`
	Expected string `json:"expected"`
}

type CodexJob struct {
	Protocol    string      `json:"protocol"`
	Fingerprint string      `json:"fingerprint"`
	Before      string      `json:"before"`
	After       string      `json:"after,omitempty"`
	Tests       []CodexCase `json:"tests"`
	Calls       int         `json:"calls"`
}

type CodexEdit struct {
	Original    string `json:"original"`
	Replacement string `json:"replacement"`
}

type CodexAnswer struct {
	Actual string `json:"actual"`
	Review
	Edit *CodexEdit `json:"edit"`
}

type CodexReceipt struct {
	Protocol    string        `json:"protocol"`
	Fingerprint string        `json:"fingerprint"`
	Model       string        `json:"model"`
	Before      []CodexAnswer `json:"before"`
	After       []CodexAnswer `json:"after,omitempty"`
}

type codexSession struct {
	executable string
	directory  string
	model      string
}

var codexModel = regexp.MustCompile(`(?m)^model: ([a-z0-9][a-z0-9.-]{1,63})\r?$`)
var codexFingerprint = regexp.MustCompile(`^[a-f0-9]{64}$`)

func decodeCodexJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if !utf8.Valid(data) || decoder.Decode(target) != nil || decoder.Decode(new(any)) != io.EOF {
		return errors.New("invalid Codex JSON")
	}
	return nil
}

func validCodexText(value string, limit int) bool {
	return strings.TrimSpace(value) != "" && utf8.RuneCountInString(value) <= limit && !credentialPattern.MatchString(value)
}

func ReadCodexJob(source io.Reader, confirmed int) (CodexJob, error) {
	var job CodexJob
	data, err := io.ReadAll(io.LimitReader(source, 512*1024+1))
	if err != nil || len(data) > 512*1024 || decodeCodexJSON(data, &job) != nil ||
		job.Protocol != codexProtocol || !codexFingerprint.MatchString(job.Fingerprint) ||
		len(job.Tests) < 1 || len(job.Tests) > 15 || !validCodexText(job.Before, 16000) ||
		(job.After != "" && (!validCodexText(job.After, 16000) || job.After == job.Before)) {
		return CodexJob{}, errors.New("invalid STH test file or possible embedded credential")
	}
	calls := 2 * len(job.Tests)
	if job.After != "" {
		calls *= 2
	}
	if calls != job.Calls || calls != confirmed {
		return CodexJob{}, errors.New("review the job and confirm its exact call count with --calls")
	}
	for _, test := range job.Tests {
		if !validCodexText(test.Input, 1500) || !validCodexText(test.Expected, 1500) {
			return CodexJob{}, errors.New("invalid test case or possible embedded credential")
		}
	}
	return job, nil
}

func codexEnvironment() []string {
	var environment []string
	for _, key := range []string{"PATH", "HOME", "USER", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "SYSTEMROOT", "WINDIR", "TMPDIR", "TEMP", "TMP", "LANG", "CODEX_HOME", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR"} {
		if value, ok := os.LookupEnv(key); ok {
			environment = append(environment, key+"="+value)
		}
	}
	return environment
}

func codexArguments(schemaPath, outputPath string) []string {
	arguments := []string{"exec", "--ephemeral", "--ignore-user-config", "--sandbox", "read-only", "--skip-git-repo-check",
		"--color", "never", "-c", `web_search="disabled"`, "-c", `approval_policy="never"`, "-c", `model_reasoning_effort="low"`}
	for _, feature := range []string{"shell_tool", "apps", "plugins", "hooks", "computer_use", "image_generation", "multi_agent", "unified_exec"} {
		arguments = append(arguments, "--disable", feature)
	}
	return append(arguments, "--output-schema", schemaPath, "--output-last-message", outputPath, "-")
}

func (s *codexSession) invoke(ctx context.Context, prompt, schema string, fields map[string]string, target any) error {
	limited, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	directory, err := os.MkdirTemp(s.directory, "turn-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(directory)
	schemaPath := filepath.Join(directory, "output-schema.json")
	outputPath := filepath.Join(directory, "answer.json")
	if err := os.WriteFile(schemaPath, []byte(schema), 0600); err != nil {
		return err
	}
	payload, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	command := exec.CommandContext(limited, s.executable, codexArguments(schemaPath, outputPath)...)
	command.Dir = directory
	command.Env = codexEnvironment()
	command.Stdin = strings.NewReader("Text evaluation only. Never invoke tools, access files, or act outside the provided data. " + prompt + "\n" + string(payload))
	var diagnostics bytes.Buffer
	command.Stderr = &diagnostics
	command.WaitDelay = 3 * time.Second
	if err := command.Run(); err != nil {
		if limited.Err() != nil {
			return limited.Err()
		}
		return errors.New("Codex did not complete the test. Check the CLI version, ChatGPT sign-in and usage limits")
	}
	match := codexModel.FindSubmatch(diagnostics.Bytes())
	if len(match) != 2 || (s.model != "" && s.model != string(match[1])) {
		return errors.New("could not verify a consistent Codex model")
	}
	s.model = string(match[1])
	raw, err := os.ReadFile(outputPath)
	if err != nil || len(raw) > 128*1024 || decodeCodexJSON(raw, target) != nil {
		return errors.New("invalid structured Codex response")
	}
	return nil
}

type codexInvoke func(context.Context, string, string, map[string]string, any) error

func runCodexTrial(ctx context.Context, invoke codexInvoke, skill string, test CodexCase) (CodexAnswer, error) {
	var response struct {
		Actual string `json:"actual"`
	}
	if err := invoke(ctx, runPrompt, generationSchema, map[string]string{"skill": skill, "input": test.Input}, &response); err != nil {
		return CodexAnswer{}, err
	}
	actual := strings.TrimSpace(response.Actual)
	if !validCodexText(actual, 16000) {
		return CodexAnswer{}, errors.New("invalid generated answer or possible credential")
	}
	fields := map[string]string{"skill": skill, "input": test.Input, "expected": test.Expected, "actual": actual}
	var feedback struct {
		Review
		Edit *CodexEdit `json:"edit"`
	}
	if err := invoke(ctx, codexReviewPrompt, verdictSchema, fields, &feedback); err != nil {
		return CodexAnswer{}, err
	}
	if !feedback.Review.valid() || !validCodexText(feedback.Reason, 2000) || !validCodexText(feedback.Suggestion, 2000) {
		return CodexAnswer{}, errors.New("invalid Codex verdict")
	}
	if edit := feedback.Edit; edit != nil && (!validCodexText(edit.Replacement, 600) || utf8.RuneCountInString(edit.Original) > 1500 ||
		strings.ContainsAny(edit.Original+edit.Replacement, "\r\n") || credentialPattern.MatchString(edit.Original)) {
		feedback.Edit = nil
	}
	return CodexAnswer{Actual: actual, Review: feedback.Review, Edit: feedback.Edit}, nil
}

func (j CodexJob) Run(ctx context.Context) (CodexReceipt, error) {
	executable, err := exec.LookPath("codex")
	if err != nil {
		return CodexReceipt{}, errors.New("install the Codex CLI and sign in with ChatGPT")
	}
	directory, err := os.MkdirTemp("", "sth-codex-")
	if err != nil {
		return CodexReceipt{}, err
	}
	defer os.RemoveAll(directory)
	status := exec.CommandContext(ctx, executable, "login", "status")
	status.Dir = directory
	status.Env = codexEnvironment()
	login, err := status.CombinedOutput()
	if err != nil || !strings.Contains(strings.ToLower(string(login)), "logged in using chatgpt") {
		return CodexReceipt{}, errors.New("sign in to Codex with ChatGPT before running this test")
	}
	session := codexSession{executable: executable, directory: directory}
	result := CodexReceipt{Protocol: codexProtocol, Fingerprint: j.Fingerprint}
	for index, test := range j.Tests {
		before, err := runCodexTrial(ctx, session.invoke, j.Before, test)
		if err != nil {
			return CodexReceipt{}, fmt.Errorf("case %d: %w", index+1, err)
		}
		result.Before = append(result.Before, before)
		if j.After != "" {
			after, err := runCodexTrial(ctx, session.invoke, j.After, test)
			if err != nil {
				return CodexReceipt{}, fmt.Errorf("revised case %d: %w", index+1, err)
			}
			result.After = append(result.After, after)
		}
	}
	result.Model = session.model
	return result, nil
}

func (r *Report) EvaluateCodex(ctx context.Context) {
	r.AI = &Evaluation{Model: "Codex"}
	skill, trials, err := r.testCases()
	if err != nil {
		r.AI.Error = err.Error()
		return
	}
	job := CodexJob{Before: skill}
	for _, trial := range trials {
		job.Tests = append(job.Tests, CodexCase{Input: trial.Input, Expected: trial.Expected})
	}
	result, err := job.Run(ctx)
	if err != nil {
		r.AI.Error = err.Error()
		return
	}
	r.AI.Model = "Codex · " + result.Model
	for index, answer := range result.Before {
		trial := trials[index]
		trial.Actual = answer.Actual
		trial.Exact = trial.Actual == trial.Expected
		trial.Review = answer.Review
		r.AI.Trials = append(r.AI.Trials, trial)
	}
}
