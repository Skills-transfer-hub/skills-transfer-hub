package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"sth/internal/skillcheck"
	"sth/internal/tui"
)

func (a *app) runCheck(args []string) error {
	if len(args) == 1 && isHelpFlag(args[0]) {
		a.writeStdout(commandHelpText("check"))
		return nil
	}
	if len(args) == 1 && args[0] == "--demo" {
		a.writeStdout("1. Draft", skillcheck.Draft)
		a.printCheck(skillcheck.CheckText("meeting-actions", skillcheck.Draft))
		example := skillcheck.Example("meeting-actions")
		a.writeStdout("", "2. Revised skill", example)
		a.printCheck(skillcheck.CheckText("meeting-actions", example))
		a.writeStdout("3. Try each input with your agent. Compare the output and check that no message was sent.")
		return nil
	}
	if len(args) > 0 && args[0] == "--codex-job" {
		return a.runCodexJob(args)
	}
	options, err := parseCommandOptions(args, []string{"--json", "--strict", "--ai", "--codex"}, nil)
	if err != nil || len(options.positional) != 1 || (options.flags["--ai"] && options.flags["--codex"]) {
		return errors.New("usage: sth check <directory|SKILL.md> [--ai|--codex] [--strict] [--json] | sth check --demo | sth check --codex-job <file> --calls <count> [--json]")
	}
	report, err := skillcheck.Check(options.positional[0])
	if err != nil {
		if options.flags["--json"] {
			emitJSONError(a.stdout, err, 1)
		}
		return err
	}
	if options.flags["--codex"] {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()
		report.EvaluateCodex(ctx)
	} else if options.flags["--ai"] {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		report.Evaluate(ctx, os.Getenv("OPENAI_API_KEY"), os.Getenv("STH_SKILL_TEST_MODEL"))
	}
	if options.flags["--json"] {
		if err := json.NewEncoder(a.stdout).Encode(report); err != nil {
			return err
		}
	} else {
		a.printCheck(report)
	}
	if report.Failed(options.flags["--strict"]) {
		return errors.New("skill check failed")
	}
	return nil
}

func (a *app) printCheck(report skillcheck.Report) {
	a.writeStdout(fmt.Sprintf("Static review · %d text file(s) · %d finding(s)", report.Files, len(report.Findings)))
	for _, finding := range report.Findings {
		location := tui.DisplayText(finding.Path)
		if finding.Line > 0 {
			location += fmt.Sprintf(":%d", finding.Line)
		}
		a.writeStdout(fmt.Sprintf("  %s  %s/%s  %s  %s", finding.Severity, finding.Category, finding.Code, location, finding.Message))
	}
	if report.AI == nil {
		a.writeStdout("Heuristics only. Review context and test behavior separately.")
		return
	}
	a.writeStdout("OpenAI · " + tui.DisplayText(report.AI.Model) + " · text only, no tools. Verify model judgments.")
	for index, trial := range report.AI.Trials {
		a.writeStdout(fmt.Sprintf("%d. %s · exact match: %t", index+1, trial.Verdict, trial.Exact),
			"   Input: "+tui.DisplayText(trial.Input), "   Expected: "+tui.DisplayText(trial.Expected),
			"   Actual: "+tui.DisplayText(trial.Actual), "   Reason: "+tui.DisplayText(trial.Reason),
			"   Suggestion: "+tui.DisplayText(trial.Suggestion))
	}
	if report.AI.Error != "" {
		a.writeStdout("AI test incomplete: " + report.AI.Error)
	}
}

func (a *app) runCodexJob(args []string) error {
	options, err := parseCommandOptions(args, []string{"--json"}, []string{"--codex-job", "--calls"})
	if err != nil || len(options.positional) != 0 || len(options.values["--codex-job"]) != 1 || len(options.values["--calls"]) != 1 {
		return errors.New("usage: sth check --codex-job <file.json|-> --calls <count> [--json]")
	}
	count, err := strconv.Atoi(options.values["--calls"][0])
	if err != nil || count < 2 || count > 60 {
		return errors.New("provide the confirmed number of calls (2–60)")
	}
	path := options.values["--codex-job"][0]
	source := a.stdin
	if path != "-" {
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("provide a regular JSON test file")
		}
		file, err := os.Open(path)
		if err != nil {
			return errors.New("could not open test file")
		}
		defer file.Close()
		source = file
	} else if !options.flags["--json"] {
		return errors.New("use --json when reading a job from stdin")
	}
	job, err := skillcheck.ReadCodexJob(source, count)
	if err != nil {
		return err
	}
	var output *os.File
	var reportPath string
	if !options.flags["--json"] {
		reportPath = strings.TrimSuffix(path, ".json") + ".report.json"
		output, err = os.OpenFile(reportPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return errors.New("cannot create report next to job file; existing files are never overwritten")
		}
		defer func() {
			if output != nil {
				output.Close()
				os.Remove(reportPath)
			}
		}()
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(count)*2*time.Minute)
	defer cancel()
	receipt, err := job.Run(ctx)
	if err != nil {
		return err
	}
	if output == nil {
		return json.NewEncoder(a.stdout).Encode(receipt)
	}
	if err := json.NewEncoder(output).Encode(receipt); err != nil {
		return err
	}
	if err := output.Close(); err != nil {
		return err
	}
	output = nil
	a.writeStdout("Codex · " + tui.DisplayText(receipt.Model) + " · " + strconv.Itoa(count) + " calls. Import this report in STH: " + tui.DisplayText(reportPath))
	return nil
}
