package checks

import (
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/lightsagehq/lightsage-cli/internal/local/capture"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

var (
	notFound     = regexp.MustCompile(`(?i)(?:^|\n)(?:[\w/.-]+: )?(?:line \d+: )?([\w.@/-]+): (?:command )?not found|command not found: ([\w.@/-]+)|'([\w.@/-]+)' is not recognized as|exec: "?([\w.@/-]+)"?: executable file not found`)
	unknownToken = []*regexp.Regexp{
		regexp.MustCompile(`(?i)unknown (?:shorthand )?(?:flag|option)[:\s]+'?"?(-{0,2}[\w-]+)`),
		regexp.MustCompile(`(?i)unknown (?:sub)?command[:\s]+'?"?([\w:-]+)`),
		regexp.MustCompile(`(?i)unrecognized (?:option|argument)s?[:\s]+'?"?([^'"\s]+)`),
		regexp.MustCompile(`(?i)no such (?:option|command|subcommand)[:\s]+'?"?([^'"\s]+)`),
		regexp.MustCompile(`(?i)invalid choice: '([^']+)'`),
		regexp.MustCompile(`(?i)unexpected argument '([^']+)'`),
		regexp.MustCompile(`(?i)(?:flag|option) provided but not defined: -{0,2}([\w-]+)`),
	}
	unknownAny         = regexp.MustCompile(`(?i)unknown (?:shorthand )?(?:flag|option|command|subcommand)|unrecognized (?:option|argument|command)|no such (?:option|command|subcommand)|invalid choice|unexpected argument|provided but not defined`)
	helpFlag           = regexp.MustCompile(`(?:^|\s)(?:--help|-h|help)(?:\s|$)`)
	authText           = regexp.MustCompile(`(?i)\b(?:401 unauthori[sz]ed|403 forbidden|invalid api key|api key (?:is )?(?:invalid|expired)|authentication (?:failed|required)|not (?:logged|signed) in|you must (?:log|sign) in|unauthori[sz]ed)\b`)
	missingCredentials = regexp.MustCompile(`(?i)(?:api[_ ]?key|token|secret|credentials?)[^\n]{0,40}(?:not set|is missing|missing|not provided|not found|is required|required)|no (?:api key|credentials|token) (?:found|provided|set)`)
	installFailed      = regexp.MustCompile(`(?i)npm (?:ERR!|error) (?:code E404|404)|ERR_PNPM_FETCH_404|No matching distribution found|Could not find a version that satisfies|ModuleNotFoundError: No module named '[^']+'|Cannot find module '[^']+'|Cannot find package '[^']+'`)
	deprecated         = regexp.MustCompile(`(?i)\bdeprecat(?:ed|ion)\b`)
	gaveUp             = regexp.MustCompile(`(?i)\b(?:i (?:can(?:no|')t|could(?:n't| not)|was(?:n't| not) able to|am unable to|wasn't able to)|unable to (?:complete|finish|create|find|access|run)|i (?:have to|must) stop|giving up)\b`)
	versionPrefix      = regexp.MustCompile(`(?i)^/(v\d+(?:beta\d*|alpha\d*)?)(?:/|$)`)
	loginWords         = regexp.MustCompile(`(?i)\blog-?in\b|\bsign-?in\b|\bauth\b`)
	nonAlnumLower      = regexp.MustCompile(`[^a-z0-9]`)
)

func issue(message, severity string, seqs []int, key string) types.RuleIssue {
	if seqs == nil {
		seqs = []int{}
	}
	return types.RuleIssue{Message: message, Severity: severity, Seqs: seqs, Key: key}
}

func promptKind(c commandRun) string {
	kind := capture.BlockingPrompt(c.Cmd, c.output, c.ExitCode, false)
	if kind != "" || !c.BlockedOnPrompt {
		return kind
	}
	if loginWords.MatchString(c.Cmd) {
		return "login"
	}
	return "input"
}

func quote(text string) string { return `"` + text + `"` }

func exitIs(code *int, n int) bool { return code != nil && *code == n }

// grouped keeps seqs per key in first-seen order.
type grouped struct {
	keys []string
	seqs map[string][]int
}

func (g *grouped) add(key string, seq int) {
	if g.seqs == nil {
		g.seqs = map[string][]int{}
	}
	if _, ok := g.seqs[key]; !ok {
		g.keys = append(g.keys, key)
	}
	g.seqs[key] = append(g.seqs[key], seq)
}

func commandRule(kinds ...string) func(ctx types.RuleContext) grouped {
	return func(ctx types.RuleContext) grouped {
		g := grouped{}
		for _, c := range commandRuns(ctx) {
			k := promptKind(c)
			for _, want := range kinds {
				if k == want {
					g.add(shortCommand(c.Cmd, productBin(ctx)), c.Seq)
					break
				}
			}
		}
		return g
	}
}

var experience = []types.RunKind{types.Experience}
var everyKind = []types.RunKind{types.Discovery, types.Preference, types.Experience}

var BuiltinRules = []types.Rule{
	{
		ID: "blocked-on-interactive-login", Description: "A command waited for a browser or device login that agents can't complete.", AppliesTo: experience,
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			g := commandRule("login")(ctx)
			out := []types.RuleIssue{}
			for _, short := range g.keys {
				out = append(out, issue(fmt.Sprintf("`%s` opens a browser login, so agents get stuck. Document a non-interactive way to sign in, such as an API key flag or env var.", short), "error", g.seqs[short], ""))
			}
			return out
		},
	},
	{
		ID: "blocked-on-interactive-prompt", Description: "A command waited for keyboard input or a terminal that agents don't have.", AppliesTo: experience,
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			g := commandRule("input", "tty")(ctx)
			out := []types.RuleIssue{}
			for _, short := range g.keys {
				out = append(out, issue(fmt.Sprintf("`%s` waits for input agents can't give. Add a flag such as --yes, or skip prompts when there's no terminal.", short), "error", g.seqs[short], ""))
			}
			return out
		},
	},
	{
		ID: "command-not-found", Description: "The product's CLI wasn't installed or on PATH.", AppliesTo: experience,
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			bin := productBin(ctx)
			seqs := []int{}
			for _, c := range commandRuns(ctx) {
				missing := ""
				if m := notFound.FindStringSubmatch(c.output); m != nil {
					for _, g := range m[1:] {
						if g != "" {
							missing = path.Base(g)
							break
						}
					}
				}
				ranBin := false
				for _, p := range capture.SplitShell(c.Cmd) {
					if capture.ProgramOf(p) == bin {
						ranBin = true
					}
				}
				if missing == bin || (exitIs(c.ExitCode, 127) && ranBin) {
					seqs = append(seqs, c.Seq)
				}
			}
			if len(seqs) == 0 {
				return nil
			}
			return []types.RuleIssue{issue(fmt.Sprintf("`%s` wasn't found, so agents couldn't run it. Check the install step, or document how to install it.", bin), "error", seqs, "")}
		},
	},
	{
		ID: "unknown-flag-or-subcommand", Description: "An agent used a flag or subcommand the product's CLI doesn't have.", AppliesTo: experience,
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			bin := productBin(ctx)
			g := grouped{}
			shorts := map[string]string{}
			for _, c := range commandRuns(ctx) {
				if exitIs(c.ExitCode, 0) || !isProductCommand(ctx, c.Cmd) || !unknownAny.MatchString(c.output) {
					continue
				}
				token := ""
				for _, re := range unknownToken {
					if m := re.FindStringSubmatch(c.output); m != nil && m[1] != "" {
						token = m[1]
						break
					}
				}
				if _, ok := shorts[token]; !ok {
					shorts[token] = shortCommand(c.Cmd, bin)
				}
				g.add(token, c.Seq)
			}
			out := []types.RuleIssue{}
			for _, token := range g.keys {
				short := shorts[token]
				msg := fmt.Sprintf("Agents ran `%s` with a flag or subcommand that doesn't exist. Make the error suggest the right one.", short)
				key := token
				if token != "" {
					msg = fmt.Sprintf("Agents used `%s` with `%s`, which doesn't exist. Add it as an alias, or make the error suggest the right one.", token, short)
				} else {
					key = short
				}
				out = append(out, issue(msg, "warning", g.seqs[token], "unknown:"+key))
			}
			return out
		},
	},
	{
		ID: "repeated-help-calls", Description: "Agents needed the product's help output many times.", AppliesTo: experience,
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			seqs := []int{}
			for _, c := range commandRuns(ctx) {
				if isProductCommand(ctx, c.Cmd) && helpFlag.MatchString(c.Cmd) {
					seqs = append(seqs, c.Seq)
				}
			}
			if len(seqs) < 3 {
				return nil
			}
			return []types.RuleIssue{issue(fmt.Sprintf("Agents read `%s` help %d times. Put the common commands and flags, with examples, in the top-level help and docs.", productBin(ctx), len(seqs)), "info", seqs, "repeated-help")}
		},
	},
	{
		ID: "nonzero-exit-final", Description: "The last command the agent ran failed.", AppliesTo: experience,
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			cmds := ctx.Capture.Commands
			if len(cmds) == 0 {
				return nil
			}
			last := cmds[len(cmds)-1]
			if last.ExitCode == nil || *last.ExitCode == 0 {
				return nil
			}
			short := shortCommand(last.Cmd, productBin(ctx))
			return []types.RuleIssue{issue(fmt.Sprintf("The last command, `%s`, exited with %d.", short, *last.ExitCode), "warning", []int{last.Seq}, "exit:"+short)}
		},
	},
	{
		ID: "auth-error-401-403", Description: "Calls failed with an authentication or permission error.", AppliesTo: experience,
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			out := []types.RuleIssue{}
			calls := []types.CaptureHTTPCall{}
			for _, c := range ctx.Capture.HTTPCalls {
				if exitIs(c.Status, 401) || exitIs(c.Status, 403) {
					calls = append(calls, c)
				}
			}
			httpSeqs := map[int]bool{}
			if len(calls) > 0 {
				seqs := []int{}
				for _, c := range calls {
					seqs = append(seqs, c.Seq)
					httpSeqs[c.Seq] = true
				}
				f := calls[0]
				out = append(out, issue(fmt.Sprintf("`%s %s` returned %d. Make it clearer how to authenticate: which env var or header holds the key.", f.Method, f.Path, *f.Status), "error", seqs, "auth-http"))
			}
			cmds := []commandRun{}
			for _, c := range commandRuns(ctx) {
				if !exitIs(c.ExitCode, 0) && authText.MatchString(c.output) && !httpSeqs[c.Seq] {
					cmds = append(cmds, c)
				}
			}
			if len(cmds) > 0 {
				short := shortCommand(cmds[0].Cmd, productBin(ctx))
				seqs := []int{}
				for _, c := range cmds {
					seqs = append(seqs, c.Seq)
				}
				out = append(out, issue(fmt.Sprintf("`%s` failed with an authentication error: \"%s\". Make it clearer how to authenticate.", short, firstLine(authText.FindString(cmds[0].output), 0)), "error", seqs, "auth-command"))
			}
			return out
		},
	},
	{
		ID: "missing-credentials", Description: "A command couldn't find an API key or token.", AppliesTo: experience,
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			runs := []commandRun{}
			for _, c := range commandRuns(ctx) {
				if !exitIs(c.ExitCode, 0) && missingCredentials.MatchString(c.output) {
					runs = append(runs, c)
				}
			}
			if len(runs) == 0 {
				return nil
			}
			return []types.RuleIssue{issue(fmt.Sprintf("`%s` couldn't find credentials. Document which env var or flag it reads the key from.", shortCommand(runs[0].Cmd, productBin(ctx))), "warning", runSeqs(runs), "missing-credentials")}
		},
	},
	{
		ID: "http-404-wrong-path", Description: "Agents called API paths that don't exist.", AppliesTo: experience,
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			g := grouped{}
			for _, c := range ctx.Capture.HTTPCalls {
				if exitIs(c.Status, 404) || exitIs(c.Status, 405) {
					g.add(c.Method+" "+c.Path, c.Seq)
				}
			}
			out := []types.RuleIssue{}
			for _, call := range g.keys {
				out = append(out, issue(fmt.Sprintf("`%s` doesn't exist, but agents called it. Document the right path, or redirect this one.", call), "error", g.seqs[call], ""))
			}
			return out
		},
	},
	{
		ID: "deprecated-or-stale-base-url", Description: "Agents called an old API version or a retired endpoint.", AppliesTo: experience,
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			out := []types.RuleIssue{}
			baseURL := ""
			if e := EvalFor(ctx); e != nil && e.Kind == types.KindAPI {
				baseURL = e.API.BaseURL
			}
			if base := capture.ParseURL(baseURL); base != nil {
				if m := versionPrefix.FindStringSubmatch(base.Path); m != nil {
					current := strings.ToLower(m[1])
					stale := []types.CaptureHTTPCall{}
					for _, c := range ctx.Capture.HTTPCalls {
						v := versionPrefix.FindStringSubmatch(c.Path)
						if capture.HostOf(c.URL) == capture.HostOf(base.String()) && v != nil && strings.ToLower(v[1]) != current {
							stale = append(stale, c)
						}
					}
					if len(stale) > 0 {
						version := versionPrefix.FindStringSubmatch(stale[0].Path)[1]
						out = append(out, issue(fmt.Sprintf("Agents called /%s on %s, but the current base URL is %s. Docs or examples may still point at the old version.", version, capture.HostOf(base.String()), baseURL), "error", httpSeqs(stale), "stale:"+version))
					}
				}
			}
			gone := []types.CaptureHTTPCall{}
			for _, c := range ctx.Capture.HTTPCalls {
				if exitIs(c.Status, 410) {
					gone = append(gone, c)
				}
			}
			if len(gone) > 0 {
				out = append(out, issue(fmt.Sprintf("`%s %s` returned 410 Gone. Agents still learn the retired endpoint; update the docs that mention it.", gone[0].Method, gone[0].Path), "error", httpSeqs(gone), "gone:"+gone[0].Path))
			}
			return out
		},
	},
	{
		ID: "deprecation-warning", Description: "The product printed a deprecation warning while agents used it.", AppliesTo: experience,
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			runs := []commandRun{}
			for _, c := range commandRuns(ctx) {
				if isProductCommand(ctx, c.Cmd) && deprecated.MatchString(c.output) {
					runs = append(runs, c)
				}
			}
			if len(runs) == 0 {
				return nil
			}
			line := ""
			for _, l := range strings.Split(runs[0].output, "\n") {
				if deprecated.MatchString(l) {
					line = l
					break
				}
			}
			short := shortCommand(runs[0].Cmd, productBin(ctx))
			return []types.RuleIssue{issue(fmt.Sprintf("`%s` printed a deprecation warning: \"%s\". Agents learned the old usage somewhere; update those docs.", short, firstLine(line, 0)), "info", runSeqs(runs), "deprecated:"+short)}
		},
	},
	{
		ID: "package-install-failed", Description: "Installing or importing the product's package failed.", AppliesTo: experience,
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			runs := []commandRun{}
			for _, c := range commandRuns(ctx) {
				if !exitIs(c.ExitCode, 0) && installFailed.MatchString(c.output) {
					runs = append(runs, c)
				}
			}
			if len(runs) == 0 {
				return nil
			}
			match := installFailed.FindString(runs[0].output)
			return []types.RuleIssue{issue(fmt.Sprintf("`%s` failed: %s. Check that the package name agents use matches the published one.", shortCommand(runs[0].Cmd, ""), match), "warning", runSeqs(runs), "install:"+match)}
		},
	},
	{
		ID: "http-rate-limited", Description: "API calls were rate limited.", AppliesTo: experience,
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			calls := []types.CaptureHTTPCall{}
			for _, c := range ctx.Capture.HTTPCalls {
				if exitIs(c.Status, 429) {
					calls = append(calls, c)
				}
			}
			if len(calls) == 0 {
				return nil
			}
			return []types.RuleIssue{issue(fmt.Sprintf("`%s %s` returned 429. Test keys may need a higher rate limit.", calls[0].Method, calls[0].Path), "info", httpSeqs(calls), "rate-limited")}
		},
	},
	{
		ID: "mcp-tool-error", Description: "An MCP tool call returned an error.", AppliesTo: experience,
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			g := grouped{}
			errs := map[string]string{}
			for _, c := range ctx.Capture.MCPCalls {
				if !c.IsError {
					continue
				}
				key := c.Server + "/" + c.Tool
				if _, ok := errs[key]; !ok {
					errs[key] = firstLine(c.Error, 0)
				}
				g.add(key, c.Seq)
			}
			out := []types.RuleIssue{}
			for _, key := range g.keys {
				_, tool, _ := strings.Cut(key, "/")
				detail := ""
				if errs[key] != "" {
					detail = fmt.Sprintf(": \"%s\"", errs[key])
				}
				out = append(out, issue(fmt.Sprintf("MCP tool `%s` failed%s. Make its input schema and error say what it needs.", tool, detail), "warning", g.seqs[key], "mcp-error:"+key))
			}
			return out
		},
	},
	{
		ID: "mcp-tool-not-called", Description: "Agents never called the MCP server under test.", AppliesTo: experience,
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			e := EvalFor(ctx)
			if e == nil || e.Kind != types.KindMCP {
				return nil
			}
			norm := func(s string) string { return nonAlnumLower.ReplaceAllString(strings.ToLower(s), "") }
			name := e.MCP.Name
			for _, c := range ctx.Capture.MCPCalls {
				a, b := norm(c.Server), norm(name)
				if a == b || strings.Contains(a, b) || strings.Contains(b, a) {
					return nil
				}
			}
			return []types.RuleIssue{issue(fmt.Sprintf("Agents didn't call any `%s` MCP tool. Check the server starts, and that its tool names and descriptions match tasks like this one.", name), "error", nil, "")}
		},
	},
	{
		ID: "skill-not-loaded", Description: "Agents didn't load the Skill under test.", AppliesTo: experience,
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			e := EvalFor(ctx)
			if e == nil || e.Kind != types.KindSkill {
				return nil
			}
			skill := path.Base(strings.TrimRight(e.Skill.Path, "/"))
			for _, s := range ctx.Capture.SkillsUsed {
				if s.Skill == skill || strings.HasSuffix(s.Skill, ":"+skill) {
					return nil
				}
			}
			return []types.RuleIssue{issue(fmt.Sprintf("Agents didn't load the `%s` Skill. Make its description name the tasks it covers, in the words people use.", skill), "error", nil, "")}
		},
	},
	{
		ID: "docs-page-404", Description: "Agents opened pages on the brand's site that don't exist.", AppliesTo: everyKind,
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			g := grouped{}
			for _, f := range eventsOf(ctx.Transcript, "web_fetch") {
				if (exitIs(f.Status, 404) || exitIs(f.Status, 410)) && capture.OnDomain(f.URL, ctx.Config.Brand.Domain) {
					g.add(f.URL, f.Seq)
				}
			}
			for _, c := range ctx.Capture.HTTPCalls {
				if c.Method == "GET" && exitIs(c.Status, 404) && capture.OnDomain(c.URL, ctx.Config.Brand.Domain) && ctx.Run.Kind != types.Experience {
					g.add(c.URL, c.Seq)
				}
			}
			out := []types.RuleIssue{}
			for _, u := range g.keys {
				out = append(out, issue(u+" returned 404 when agents opened it. Redirect it, or fix the links and search results that point there.", "warning", g.seqs[u], ""))
			}
			return out
		},
	},
	{
		ID: "timeout", Description: "The agent ran out of time.", AppliesTo: everyKind,
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			if !ctx.Transcript.Meta.TimedOut {
				return nil
			}
			for _, c := range ctx.Capture.Commands {
				if c.BlockedOnPrompt {
					return []types.RuleIssue{issue(fmt.Sprintf("%s timed out while `%s` waited for input.", quote(ItemLabel(ctx)), shortCommand(c.Cmd, productBin(ctx))), "error", []int{c.Seq}, "timeout")}
				}
			}
			seqs := []int{}
			if n := len(ctx.Transcript.Events); n > 0 {
				seqs = []int{ctx.Transcript.Events[n-1].Seq}
			}
			return []types.RuleIssue{issue(quote(ItemLabel(ctx))+" timed out before the agent finished.", "error", seqs, "timeout")}
		},
	},
	{
		ID: "agent-error", Description: "The agent stopped with an error.", AppliesTo: everyKind,
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			errs := eventsOf(ctx.Transcript, "error")
			if len(errs) == 0 {
				return nil
			}
			seqs := []int{}
			for _, e := range errs {
				seqs = append(seqs, e.Seq)
			}
			return []types.RuleIssue{issue(fmt.Sprintf("The agent stopped with an error: \"%s\".", firstLine(errs[0].Message, 0)), "warning", seqs, "agent-error")}
		},
	},
	{
		ID: "gave-up-without-answer", Description: "The agent ended without an answer, or said it couldn't do the task.", AppliesTo: everyKind,
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			if ctx.Transcript.Meta.TimedOut {
				return nil
			}
			text, seq, ok := capture.FinalAnswer(ctx.Transcript)
			if !ok {
				return []types.RuleIssue{issue(fmt.Sprintf("The agent ended %s without an answer.", quote(ItemLabel(ctx))), "error", nil, "no-answer")}
			}
			if len(text) > 2000 {
				return nil
			}
			for _, s := range capture.Sentences(text) {
				if gaveUp.MatchString(s) {
					return []types.RuleIssue{issue(fmt.Sprintf("The agent gave up on %s: \"%s\"", quote(ItemLabel(ctx)), firstLine(s, 0)), "error", []int{seq}, "gave-up")}
				}
			}
			return nil
		},
	},
	{
		ID: "brand-not-mentioned", Description: "The answer didn't mention the brand.", AppliesTo: []types.RunKind{types.Discovery},
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			for _, m := range ctx.Capture.Mentions {
				if m.IsOwnBrand {
					return nil
				}
			}
			seqs := []int{}
			if _, seq, ok := capture.FinalAnswer(ctx.Transcript); ok {
				seqs = []int{seq}
			}
			return []types.RuleIssue{issue(fmt.Sprintf("Answers to %s didn't mention %s.", quote(ItemLabel(ctx)), ctx.Config.Brand.Name), "error", seqs, "")}
		},
	},
	{
		ID: "competitor-cited-instead", Description: "The answer cited competitors' pages and none of the brand's.", AppliesTo: []types.RunKind{types.Discovery},
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			cited := ctx.Capture.PagesCited
			for _, p := range cited {
				if capture.OnDomain(p.URL, ctx.Config.Brand.Domain) {
					return nil
				}
			}
			out := []types.RuleIssue{}
			for _, comp := range ctx.Config.Competitors {
				pages := []types.CapturePage{}
				for _, p := range cited {
					if competitorOnURL(p.URL, comp) {
						pages = append(pages, p)
					}
				}
				if len(pages) == 0 {
					continue
				}
				seqs := []int{}
				for _, p := range pages {
					seqs = append(seqs, p.Seq)
				}
				out = append(out, issue(fmt.Sprintf("For %s, answers cited %s pages, not yours (%s).", quote(ItemLabel(ctx)), comp.Name, capture.HostOf(pages[0].URL)), "warning", seqs, "cited:"+comp.Name))
			}
			return out
		},
	},
	{
		ID: "competitor-recommended", Description: "The answer recommended a competitor and not the brand.", AppliesTo: []types.RunKind{types.Discovery},
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			for _, m := range ctx.Capture.Mentions {
				if m.IsOwnBrand && m.Recommended {
					return nil
				}
			}
			out := []types.RuleIssue{}
			for _, m := range ctx.Capture.Mentions {
				if !m.IsOwnBrand && m.Recommended {
					out = append(out, issue(fmt.Sprintf("For %s, answers recommended %s.", quote(ItemLabel(ctx)), m.Brand), "info", []int{m.Seq}, "recommended:"+m.Brand))
				}
			}
			return out
		},
	},
	{
		ID: "no-web-search", Description: "The agent answered from memory without searching or reading pages.", AppliesTo: []types.RunKind{types.Discovery},
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			if len(ctx.Capture.Searches) > 0 || len(ctx.Capture.PagesRead) > 0 || answerText(ctx.Transcript) == "" {
				return nil
			}
			return []types.RuleIssue{issue(fmt.Sprintf("Agents answered %s from memory without searching, so only what they learned in training counted.", quote(ItemLabel(ctx))), "info", nil, "no-web-search")}
		},
	},
	{
		ID: "lost-to-competitor", Description: "The agent chose the competitor in a head-to-head eval.", AppliesTo: []types.RunKind{types.Preference},
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			pref := preferenceFor(ctx)
			if pref == nil {
				return nil
			}
			outcome := ctx.Preference
			if outcome == nil || outcome.Winner != "competitor" {
				return nil
			}
			tail := "."
			if len(outcome.Reasons) > 0 && outcome.Reasons[0] != "" {
				tail = ": " + outcome.Reasons[0]
			}
			return []types.RuleIssue{issue(fmt.Sprintf("Agents chose %s over %s for %s%s", pref.Competitor, ctx.Config.Brand.Name, quote(pref.Prompt), tail), "error", outcome.Seqs, "lost:"+pref.Competitor)}
		},
	},
	{
		ID: Undecided, Description: "Neither the answer nor the judge made clear which product the agent chose.", AppliesTo: []types.RunKind{types.Preference},
		Check: func(ctx types.RuleContext) []types.RuleIssue {
			pref := preferenceFor(ctx)
			if pref == nil || len(ctx.Transcript.Events) == 0 {
				return nil
			}
			outcome := ctx.Preference
			if !PreferenceUndecided(outcome) {
				return nil
			}
			reason, seqs := "", []int{}
			if outcome != nil {
				seqs = outcome.Seqs
				if len(outcome.Reasons) > 0 {
					reason = outcome.Reasons[0]
				}
			}
			what := fmt.Sprintf("did agents choose %s or %s for %s?", ctx.Config.Brand.Name, pref.Competitor, quote(pref.Prompt))
			return []types.RuleIssue{issue(undecidedMessage(what, reason), "error", seqs, Undecided+":"+pref.Competitor)}
		},
	},
}

func runSeqs(runs []commandRun) []int {
	out := []int{}
	for _, r := range runs {
		out = append(out, r.Seq)
	}
	return out
}

func httpSeqs(calls []types.CaptureHTTPCall) []int {
	out := []int{}
	for _, c := range calls {
		out = append(out, c.Seq)
	}
	return out
}
