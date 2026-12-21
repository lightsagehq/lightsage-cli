package checks

import (
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/lightsagehq/lightsage-cli/internal/local/capture"
	"github.com/lightsagehq/lightsage-cli/internal/local/config"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

type commandRun struct {
	types.CaptureCommand
	output string
}

func commandRuns(ctx types.RuleContext) []commandRun {
	results := map[string]string{}
	for _, e := range ctx.Transcript.Events {
		if e.Type == "tool_result" && e.CallID != "" {
			results[e.CallID] = e.Output
		}
	}
	outputs := map[int]string{}
	for _, e := range ctx.Transcript.Events {
		if e.Type == "command" {
			outputs[e.Seq] = e.Output
		} else if e.Type == "tool_call" && e.CallID != "" {
			outputs[e.Seq] = results[e.CallID]
		}
	}
	out := []commandRun{}
	for _, c := range ctx.Capture.Commands {
		out = append(out, commandRun{c, outputs[c.Seq]})
	}
	return out
}

func EvalFor(ctx types.RuleContext) *types.CustomEval {
	if ctx.Run.Kind != types.Experience {
		return nil
	}
	for i := range ctx.Config.Evals {
		if ctx.Config.Evals[i].ID == ctx.Run.ItemID {
			return &ctx.Config.Evals[i]
		}
	}
	return nil
}

func preferenceFor(ctx types.RuleContext) *types.PreferenceEval {
	if ctx.Run.Kind != types.Preference {
		return nil
	}
	for i := range ctx.Config.Preference {
		if ctx.Config.Preference[i].ID == ctx.Run.ItemID {
			return &ctx.Config.Preference[i]
		}
	}
	return nil
}

// ItemLabel names the item in messages: the eval name or the prompt text.
func ItemLabel(ctx types.RuleContext) string {
	switch ctx.Run.Kind {
	case types.Experience:
		if e := EvalFor(ctx); e != nil {
			return e.Name
		}
		return ctx.Run.ItemID
	case types.Preference:
		if p := preferenceFor(ctx); p != nil {
			return p.Prompt
		}
		return ctx.Run.Prompt
	}
	for _, p := range ctx.Config.Prompts {
		if p.ID == ctx.Run.ItemID {
			return p.Text
		}
	}
	return ctx.Run.Prompt
}

// productBin is the product's command name: the eval's cli.bin, any CLI eval's, or the brand's domain stem.
func productBin(ctx types.RuleContext) string {
	if e := EvalFor(ctx); e != nil && e.Kind == types.KindCLI && e.CLI.Bin != "" {
		return e.CLI.Bin
	}
	for _, e := range ctx.Config.Evals {
		if e.Kind == types.KindCLI && e.CLI.Bin != "" {
			return e.CLI.Bin
		}
	}
	return strings.ToLower(config.DomainStem(ctx.Config.Brand.Domain))
}

func isProductCommand(ctx types.RuleContext, cmd string) bool {
	bin := productBin(ctx)
	for _, part := range capture.SplitShell(cmd) {
		if capture.ProgramOf(part) == bin {
			return true
		}
	}
	return false
}

var argLike = regexp.MustCompile(`[=:/'"$]`)

// shortCommand turns `stripe payment_intents create --amount 2000 | jq .` into `stripe payment_intents create`.
func shortCommand(cmd, bin string) string {
	parts := capture.SplitShell(cmd)
	part := cmd
	if len(parts) > 0 {
		part = parts[0]
	}
	if bin != "" {
		for _, p := range parts {
			if capture.ProgramOf(p) == bin {
				part = p
				break
			}
		}
	}
	words := capture.ShellWords(part)
	program := capture.ProgramOf(part)
	start := 0
	for i, w := range words {
		if path.Base(w) == program {
			start = i
			break
		}
	}
	kept := []string{}
	for _, w := range words[min(start, len(words)):] {
		if len(kept) > 0 && (strings.HasPrefix(w, "-") || argLike.MatchString(w) || len(kept) >= 3) {
			break
		}
		if len(kept) == 0 {
			w = path.Base(w)
		}
		kept = append(kept, w)
	}
	return strings.Join(kept, " ")
}

var nonAlnum = regexp.MustCompile(`[^a-z0-9]`)

func competitorOnURL(u string, c types.Competitor) bool {
	if c.Domain != "" {
		return capture.OnDomain(u, c.Domain)
	}
	slug := nonAlnum.ReplaceAllString(strings.ToLower(c.Name), "")
	if len(slug) <= 2 {
		return false
	}
	labels := strings.Split(capture.HostOf(u), ".")
	for _, l := range labels[:max(0, len(labels)-1)] {
		if l == slug {
			return true
		}
	}
	return false
}

func answerText(t types.Transcript) string {
	text, _, _ := capture.FinalAnswer(t)
	return text
}

func firstLine(text string, maxLen int) string {
	if maxLen == 0 {
		maxLen = 160
	}
	line := ""
	for _, l := range strings.Split(strings.TrimSpace(text), "\n") {
		if strings.TrimSpace(l) != "" {
			line = l
			break
		}
	}
	if utf8.RuneCountInString(line) > maxLen {
		return string([]rune(line)[:maxLen-1]) + "…"
	}
	return strings.TrimSpace(line)
}

func eventsOf(t types.Transcript, kind string) []types.Event {
	out := []types.Event{}
	for _, e := range t.Events {
		if e.Type == kind {
			out = append(out, e)
		}
	}
	return out
}

// PreferenceUndecided says whether an outcome doesn't tell which product the agent chose.
func PreferenceUndecided(o *types.PreferenceOutcome) bool {
	return o == nil || o.Winner == "unclear"
}
