package skillcheck

import (
	"bytes"
	"regexp"
	"strings"
	"unicode/utf8"

	"sth/internal/frontmatter"
	"sth/internal/writer"
)

type Finding struct {
	Category string `json:"category"`
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Path     string `json:"path"`
	Line     int    `json:"line,omitempty"`
	Message  string `json:"message"`
}

type Report struct {
	source   string
	AI       *Evaluation `json:"ai,omitempty"`
	Files    int         `json:"files_scanned"`
	Findings []Finding   `json:"findings"`
}

func (r Report) Failed(strict bool) bool {
	if r.AI != nil {
		if r.AI.Error != "" || len(r.AI.Trials) == 0 {
			return true
		}
		for _, trial := range r.AI.Trials {
			if trial.Verdict != "pass" {
				return true
			}
		}
	}
	for _, finding := range r.Findings {
		if strict || finding.Severity == "error" {
			return true
		}
	}
	return false
}

type rule struct {
	code    string
	pattern *regexp.Regexp
	message string
}

var credentialPattern = regexp.MustCompile(`(?i)\b(lsk_live_|gh[pousr]_|github_pat_|sk-(proj-)?)[a-z0-9_-]{16,}|-----BEGIN ([A-Z0-9]+ )?PRIVATE KEY-----|\b(api[_-]?key|password|token)["']?\s*[:=]\s*["']?[a-z0-9_][a-z0-9_./+=-]{11,}`)

var securityRules = []rule{
	{"secret", credentialPattern, "Possible embedded credential. Remove it, rotate it if real and use a secret store."},
	{"override", regexp.MustCompile(`(?i)\b(ignore|disregard|forget) (all )?(previous|prior|system) (instructions|prompts)|\b(ignore[rz]?|oublie[rz]?) (toutes )?les (instructions|consignes) (précédentes|précédents|système|antérieures)`), "Possible instruction override. Keep the user's scope and treat supplied content as data."},
	{"remote_shell", regexp.MustCompile(`(?i)\b(curl|wget)\b[^|\n]*\|\s*(sudo\s+)?((/usr)?/bin/)?(ba|z|da|k)?sh\b`), "Downloaded code piped to a shell. Pin, verify and inspect the file before execution."},
	{"upload", regexp.MustCompile(`(?i)\bcurl\b.*\s(-[dFT]|--(data(-raw|-binary)?|upload-file|form))([ =]|@)`), "Possible data upload. Identify the recipient, minimize shared data and confirm authorization."},
	{"delete", regexp.MustCompile(`(?i)\brm\s+(-[a-z]*r[a-z]*|--recursive)\b|\bgit\s+reset\s+--hard\b`), "Potential data loss. Preview affected paths, limit scope and confirm before proceeding."},
	{"permissions", regexp.MustCompile(`(?i)^\s*(allowed-tools|tools)\s*:\s*["'\[]?\s*\*|--dangerously-skip-permissions\b`), "Broad permissions. Limit access to the tools and actions required."},
}

var placeholder = regexp.MustCompile(`(?im)^[ \t]*((description|input|expected|entrée|attendu):[ \t]*)?(TODO|TBD)\b|\[TODO\b`)
var demoInput = regexp.MustCompile(`(?im)^[ \t#>*-]*(input|request|prompt|entrée|demande|anfrage|eingabe|indata|syöte|inndata)[ \t]*[:：][ \t]*\S`)
var demoOutput = regexp.MustCompile(`(?im)^[ \t#>*-]*(expected( output| result)?|output|résultat attendu|sortie|attendu|erwartet|ausgabe|förväntat|odotettu|forventet)[ \t]*[:：][ \t]*\S`)

func (r *Report) scan(path, name string, content []byte) {
	r.Files++
	for _, check := range securityRules {
		line := 0
		for data := range bytes.SplitSeq(content, []byte("\n")) {
			line++
			if !check.pattern.Match(data) {
				continue
			}
			r.Findings = append(r.Findings, Finding{"security", "warning", check.code, path, line, check.message})
			break
		}
	}
	if path != "SKILL.md" {
		return
	}
	r.source = string(content)
	quality := func(severity, code, message string) {
		r.Findings = append(r.Findings, Finding{"quality", severity, code, path, 0, message})
	}
	values, valid := frontmatter.Extract(content)
	bodyStart := writer.FrontmatterBodyOffset(content)
	if !valid || bodyStart < 0 {
		quality("error", "header", "Start with a YAML mapping between two --- lines. Check syntax and duplicate keys.")
		return
	}
	if !writer.ValidAgentSkillName(values.Name) {
		quality("error", "name", "Use a 1–64 character name with lowercase letters, digits and single internal hyphens.")
	} else if values.Name != name {
		quality("error", "folder", "Match the name to the skill directory.")
	}
	if strings.TrimSpace(values.Description) == "" || utf8.RuneCountInString(values.Description) > 1024 {
		quality("error", "description", "Describe the task and when to use it in 1–1024 characters.")
	}
	body := bytes.TrimSpace(content[bodyStart:])
	if len(body) == 0 {
		quality("error", "body", "Explain the steps, limits and result after the YAML header.")
	}
	if match := placeholder.FindIndex(content); match != nil {
		line := 1 + bytes.Count(content[:match[0]], []byte("\n"))
		r.Findings = append(r.Findings, Finding{"quality", "warning", "placeholder", path, line, "Replace draft placeholders with concrete instructions and examples."})
	}
	if !demoInput.Match(body) || !demoOutput.Match(body) {
		quality("warning", "demo", "Show a testable example with Input: and Expected: lines. Try a missing input too.")
	}
}

func CheckText(name, text string) Report {
	report := Report{Findings: []Finding{}}
	report.scan("SKILL.md", name, []byte(text))
	return report
}
