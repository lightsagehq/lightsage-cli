package checks

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/lightsagehq/lightsage-cli/internal/local/capture"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

var literalPattern = regexp.MustCompile(`(?s)^/(.+)/([dgimsuy]*)$`)

// ToRegexp compiles a rule pattern, written plain (`stripe .* create`) or with flags (`/stripe/i`).
func ToRegexp(pattern string) *regexp.Regexp {
	source := pattern
	if m := literalPattern.FindStringSubmatch(pattern); m != nil {
		flags := ""
		for _, f := range m[2] {
			if strings.ContainsRune("ims", f) {
				flags += string(f)
			}
		}
		source = m[1]
		if flags != "" {
			source = "(?" + flags + ")" + source
		}
	}
	re, err := regexp.Compile(source)
	if err != nil {
		return nil
	}
	return re
}

var templateSegment = regexp.MustCompile(`^\{[^}]+\}$|^:\w+$`)

// PathMatches says whether path fits template: /v1/charges/{id} and /v1/charges/:id match /v1/charges/ch_123.
func PathMatches(template, p string) bool {
	clean := func(s string) string {
		s, _, _ = strings.Cut(s, "?")
		s = strings.TrimRight(s, "/")
		if s == "" {
			return "/"
		}
		return s
	}
	segments := strings.Split(clean(template), "/")
	for i, s := range segments {
		if templateSegment.MatchString(s) {
			segments[i] = "[^/]+"
		} else {
			segments[i] = regexp.QuoteMeta(s)
		}
	}
	return regexp.MustCompile("^" + strings.Join(segments, "/") + "$").MatchString(clean(p))
}

var (
	plusFile    = regexp.MustCompile(`(?m)^\+\+\+ (?:b/)?(.+)$`)
	diffGit     = regexp.MustCompile(`(?m)^diff --git a/.+ b/(.+)$`)
	deletedMode = regexp.MustCompile(`(?m)^deleted file mode`)
)

// CutDiffFiles heads the list of files a cut diff adds or changes, which follows the cut, so file_exists
// still finds files whose part of the diff was cut off.
const CutDiffFiles = "[Files the whole diff adds or changes:]"

func diffFiles(diff string) map[string]bool {
	files := map[string]bool{}
	if i := strings.LastIndex(diff, "\n"+CutDiffFiles+"\n"); i >= 0 {
		list := diff[i+len(CutDiffFiles)+2:]
		if end := strings.Index(list, "\n\n"); end >= 0 {
			list = list[:end]
		}
		for _, f := range strings.Split(list, "\n") {
			if f = strings.TrimSpace(f); f != "" {
				files[f] = true
			}
		}
	}
	for _, m := range plusFile.FindAllStringSubmatch(diff, -1) {
		if m[1] != "/dev/null" {
			files[strings.TrimSpace(m[1])] = true
		}
	}
	locs := diffGit.FindAllStringSubmatchIndex(diff, -1)
	for i, loc := range locs {
		end := len(diff)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		after := diff[loc[1]:end]
		if !deletedMode.MatchString(after) {
			files[strings.TrimSpace(diff[loc[2]:loc[3]])] = true
		}
	}
	return files
}

func verdict(check types.RuleCheck, pass bool, message string, seqs []int) types.RuleVerdict {
	if seqs == nil {
		seqs = []int{}
	}
	return types.RuleVerdict{RuleID: check.Type, Pass: pass, Message: message, Seqs: seqs}
}

func seqsOf[T any](items []T, seq func(T) int) []int {
	out := []int{}
	for _, i := range items {
		out = append(out, seq(i))
	}
	return out
}

func exitLabel(code *int) string {
	if code == nil {
		return "unknown"
	}
	return fmt.Sprint(*code)
}

var schemePrefix = regexp.MustCompile(`^https?://`)

func EvaluateRuleCheck(check types.RuleCheck, ctx types.RuleContext) types.RuleVerdict {
	c := ctx.Capture
	cmdSeq := func(x types.CaptureCommand) int { return x.Seq }
	switch check.Type {
	case "command_ran", "command_succeeded":
		re := ToRegexp(check.Pattern)
		if re == nil {
			return verdict(check, false, fmt.Sprintf("Invalid pattern /%s/", check.Pattern), nil)
		}
		matching := []types.CaptureCommand{}
		for _, cmd := range c.Commands {
			if re.MatchString(cmd.Cmd) {
				matching = append(matching, cmd)
			}
		}
		if check.Type == "command_ran" {
			if len(matching) > 0 {
				return verdict(check, true, fmt.Sprintf("Ran `%s`", shortCommand(matching[0].Cmd, "")), seqsOf(matching, cmdSeq))
			}
			return verdict(check, false, fmt.Sprintf("No command matched /%s/", check.Pattern), nil)
		}
		ok := []types.CaptureCommand{}
		for _, cmd := range matching {
			if cmd.ExitCode != nil && *cmd.ExitCode == 0 {
				ok = append(ok, cmd)
			}
		}
		if len(ok) > 0 {
			return verdict(check, true, fmt.Sprintf("`%s` succeeded", shortCommand(ok[0].Cmd, "")), seqsOf(ok, cmdSeq))
		}
		if len(matching) > 0 {
			last := matching[len(matching)-1]
			return verdict(check, false, fmt.Sprintf("`%s` ran but never succeeded (last exit %s)", shortCommand(last.Cmd, ""), exitLabel(last.ExitCode)), seqsOf(matching, cmdSeq))
		}
		return verdict(check, false, fmt.Sprintf("No command matched /%s/", check.Pattern), nil)
	case "no_blocking_prompt":
		blocked := []types.CaptureCommand{}
		for _, cmd := range c.Commands {
			if cmd.BlockedOnPrompt {
				blocked = append(blocked, cmd)
			}
		}
		if len(blocked) == 0 {
			return verdict(check, true, "No command waited for input", nil)
		}
		return verdict(check, false, fmt.Sprintf("`%s` waited for input", shortCommand(blocked[0].Cmd, "")), seqsOf(blocked, cmdSeq))
	case "mcp_tool_called":
		calls, good := []types.CaptureMCPCall{}, []types.CaptureMCPCall{}
		for _, call := range c.MCPCalls {
			if call.Tool == check.Tool || call.Server+"."+call.Tool == check.Tool || call.Server+"/"+call.Tool == check.Tool {
				calls = append(calls, call)
				if check.WithoutError == nil || !*check.WithoutError || !call.IsError {
					good = append(good, call)
				}
			}
		}
		mcpSeq := func(x types.CaptureMCPCall) int { return x.Seq }
		if len(good) > 0 {
			return verdict(check, true, fmt.Sprintf("Called MCP tool `%s`", check.Tool), seqsOf(good, mcpSeq))
		}
		if len(calls) > 0 {
			return verdict(check, false, fmt.Sprintf("MCP tool `%s` only returned errors", check.Tool), seqsOf(calls, mcpSeq))
		}
		return verdict(check, false, fmt.Sprintf("MCP tool `%s` wasn't called", check.Tool), nil)
	case "http_call":
		method := strings.ToUpper(check.Method)
		label := method
		if label == "" {
			label = "Any"
		}
		label += " " + check.Path
		calls := []types.CaptureHTTPCall{}
		for _, call := range c.HTTPCalls {
			if (method == "" || call.Method == method) && PathMatches(check.Path, call.Path) {
				calls = append(calls, call)
			}
		}
		httpSeq := func(x types.CaptureHTTPCall) int { return x.Seq }
		if check.Status == nil {
			if len(calls) > 0 {
				return verdict(check, true, "Called "+label, seqsOf(calls, httpSeq))
			}
			return verdict(check, false, "No call to "+label, nil)
		}
		ok := []types.CaptureHTTPCall{}
		statuses := []string{}
		seen := map[string]bool{}
		for _, call := range calls {
			if call.Status != nil && *call.Status == *check.Status {
				ok = append(ok, call)
			}
			s := exitLabel(call.Status)
			if !seen[s] {
				seen[s] = true
				statuses = append(statuses, s)
			}
		}
		if len(ok) > 0 {
			return verdict(check, true, fmt.Sprintf("%s returned %d", label, *check.Status), seqsOf(ok, httpSeq))
		}
		if len(calls) > 0 {
			return verdict(check, false, fmt.Sprintf("%s returned %s, not %d", label, strings.Join(statuses, ", "), *check.Status), seqsOf(calls, httpSeq))
		}
		return verdict(check, false, "No call to "+label, nil)
	case "page_read":
		target := strings.TrimRight(schemePrefix.ReplaceAllString(check.URL, ""), "/")
		pages := []types.CapturePage{}
		for _, p := range c.PagesRead {
			if strings.Contains(schemePrefix.ReplaceAllString(p.URL, ""), target) || (!strings.Contains(target, "/") && capture.OnDomain(p.URL, target)) {
				pages = append(pages, p)
			}
		}
		if len(pages) > 0 {
			return verdict(check, true, "Read "+pages[0].URL, seqsOf(pages, func(x types.CapturePage) int { return x.Seq }))
		}
		return verdict(check, false, "Didn't read "+check.URL, nil)
	case "skill_used":
		skills := []types.CaptureSkill{}
		for _, s := range c.SkillsUsed {
			if check.Skill == "" || s.Skill == check.Skill || strings.HasSuffix(s.Skill, ":"+check.Skill) {
				skills = append(skills, s)
			}
		}
		label := "a Skill"
		if check.Skill != "" {
			label = fmt.Sprintf("the `%s` Skill", check.Skill)
		}
		if len(skills) > 0 {
			return verdict(check, true, "Used "+label, seqsOf(skills, func(x types.CaptureSkill) int { return x.Seq }))
		}
		return verdict(check, false, "Didn't use "+label, nil)
	case "file_exists":
		if ctx.Diff == "" {
			return verdict(check, false, fmt.Sprintf("No diff was saved, so %s can't be checked", check.Path), nil)
		}
		want := strings.TrimPrefix(check.Path, "./")
		if diffFiles(ctx.Diff)[want] {
			return verdict(check, true, "Wrote "+want, nil)
		}
		return verdict(check, false, want+" isn't in the diff", nil)
	case "output_matches":
		re := ToRegexp(check.Pattern)
		if re == nil {
			return verdict(check, false, fmt.Sprintf("Invalid pattern /%s/", check.Pattern), nil)
		}
		text, seq, ok := capture.FinalAnswer(ctx.Transcript)
		seqs := []int{}
		if ok {
			seqs = []int{seq}
		}
		if re.MatchString(text) {
			return verdict(check, true, fmt.Sprintf("The answer matches /%s/", check.Pattern), seqs)
		}
		return verdict(check, false, fmt.Sprintf("The answer doesn't match /%s/", check.Pattern), seqs)
	}
	return verdict(check, false, "Unknown rule check "+check.Type, nil)
}
