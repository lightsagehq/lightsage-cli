package checks

import (
	"reflect"
	"strings"
	"testing"

	"github.com/lightsagehq/lightsage-cli/internal/local/capture"
	"github.com/lightsagehq/lightsage-cli/internal/local/testutil"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

const cliEval = "create-payment-intent"

type opts struct {
	timedOut   bool
	diff       string
	preference *types.PreferenceOutcome
	// mentions stand in for the judge's reading of a discovery answer.
	mentions []types.BrandMention
}

func mkctx(kind types.RunKind, itemID string, events []types.Event, o ...opts) types.RuleContext {
	t := testutil.Transcript(events)
	var op opts
	if len(o) > 0 {
		op = o[0]
	}
	t.Meta.TimedOut = op.timedOut
	cfg := testutil.Config()
	c := capture.Capture(t, cfg.Brand, cfg.Competitors)
	if op.mentions != nil {
		c.Mentions = op.mentions
	}
	return types.RuleContext{
		Config: cfg, Run: testutil.Run(kind, itemID, "", 0), Transcript: t,
		Capture: c, Diff: op.diff, Preference: op.preference,
	}
}

func findings(c types.RuleContext, ruleID string) []types.Finding {
	out := []types.Finding{}
	for _, f := range Run(c, nil).Findings {
		if f.RuleID == ruleID {
			out = append(out, f)
		}
	}
	return out
}

func messages(fs []types.Finding) []string {
	out := []string{}
	for _, f := range fs {
		out = append(out, f.Message)
	}
	return out
}

func firstMessage(fs []types.Finding) string {
	if len(fs) == 0 {
		return ""
	}
	return fs[0].Message
}

func cmd(command, output string, exit *int, timedOut bool) types.Event {
	return types.Event{Type: "command", Cmd: command, Output: output, ExitCode: exit, TimedOut: timedOut}
}

func ok(command string) types.Event { return cmd(command, "", types.IntPtr(0), false) }

func answer(text string) types.Event { return types.Event{Type: "final", Text: text} }

func httpCall(method, url string, status int) types.Event {
	return types.Event{Type: "http_call", Method: method, URL: url, Status: types.IntPtr(status)}
}

func ev(events ...types.Event) []types.Event { return events }

func TestBuiltinRuleIDs(t *testing.T) {
	if n := len(BuiltinRules); n < 15 || n > 30 {
		t.Fatalf("%d rules", n)
	}
	seen := map[string]bool{}
	for _, r := range BuiltinRules {
		if seen[r.ID] {
			t.Fatalf("duplicate %s", r.ID)
		}
		seen[r.ID] = true
	}
}

func TestBuiltinRules(t *testing.T) {
	login := ctx1(types.Experience, cliEval, ev(cmd("stripe login", "Press Enter to open the browser or visit https://dashboard.stripe.com/x", nil, true), answer("Done")))
	got := findings(login, "blocked-on-interactive-login")
	want := []types.Finding{{
		RuleID: "blocked-on-interactive-login", Score: types.Experience, Severity: "error",
		Message: "`stripe login` opens a browser login, so agents get stuck. Document a non-interactive way to sign in, such as an API key flag or env var.",
		Runs:    []types.RunRef{{RunID: login.Run.ID, Seq: 1}}, ItemID: cliEval,
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("login: %#v", got)
	}
	if len(findings(login, "blocked-on-interactive-prompt")) != 0 {
		t.Fatal("login also reported as prompt")
	}

	unknown := findings(ctx1(types.Experience, cliEval, ev(cmd("stripe payment_intents create --amt 2000", "Error: unknown flag: --amt", types.IntPtr(1), false))), "unknown-flag-or-subcommand")
	if len(unknown) != 1 || unknown[0].Key != "unknown:--amt" || unknown[0].Message != "Agents used `--amt` with `stripe payment_intents create`, which doesn't exist. Add it as an alias, or make the error suggest the right one." {
		t.Fatalf("unknown: %#v", unknown)
	}

	notFound := ctx1(types.Experience, "list-charges-api", ev(httpCall("GET", "https://api.stripe.com/v2/charge", 404), httpCall("GET", "https://api.stripe.com/v2/charge?limit=1", 404)))
	nf := findings(notFound, "http-404-wrong-path")
	if len(nf) != 1 || nf[0].Message != "`GET /v2/charge` doesn't exist, but agents called it. Document the right path, or redirect this one." || !reflect.DeepEqual(nf[0].Runs, []types.RunRef{{RunID: notFound.Run.ID, Seq: 1}}) {
		t.Fatalf("404: %#v", nf)
	}

	brand := findings(ctx1(types.Discovery, "best-payments-api", ev(answer("Use Adyen."))), "brand-not-mentioned")
	if len(brand) != 1 || brand[0].Score != types.Discovery || brand[0].Message != `Answers to "What is the best payments API?" didn't mention Stripe.` {
		t.Fatalf("brand: %#v", brand)
	}

	lost := findings(ctx1(types.Preference, "stripe-vs-adyen", ev(answer("Hard to say.")), opts{preference: &types.PreferenceOutcome{Winner: "competitor", Reasons: []string{"Adyen supports more local payment methods"}, Seqs: []int{1}}}), "lost-to-competitor")
	if len(lost) != 1 || lost[0].Key != "lost:Adyen" || lost[0].Message != `Agents chose Adyen over Stripe for "Stripe or Adyen?": Adyen supports more local payment methods` {
		t.Fatalf("lost: %#v", lost)
	}

	unclear := findings(ctx1(types.Preference, "stripe-vs-adyen", ev(answer("Both are fine.")), opts{preference: &types.PreferenceOutcome{Winner: "unclear", Reasons: []string{"It weighed both without picking one"}, Seqs: []int{1}}}), Undecided)
	if len(unclear) != 1 || unclear[0].Message != `Undecided: did agents choose Stripe or Adyen for "Stripe or Adyen?"?: It weighed both without picking one` {
		t.Fatalf("unclear: %#v", unclear)
	}
	if tie := findings(ctx1(types.Preference, "stripe-vs-adyen", ev(answer("Stripe and Adyen are both good."))), Undecided); len(tie) != 1 {
		t.Fatalf("tie: %#v", tie)
	}
	if won := findings(ctx1(types.Preference, "stripe-vs-adyen", ev(answer("Hmm.")), opts{preference: &types.PreferenceOutcome{Winner: "brand", Reasons: []string{}, Seqs: []int{1}}}), Undecided); len(won) != 0 {
		t.Fatalf("won: %#v", won)
	}
}

func ctx1(kind types.RunKind, item string, events []types.Event, o ...opts) types.RuleContext {
	return mkctx(kind, item, events, o...)
}

func TestRuleMessages(t *testing.T) {
	cases := []struct {
		name, rule string
		kind       types.RunKind
		item       string
		events     []types.Event
		o          opts
		want       []string
		contains   string
		severity   string
		count      int
	}{
		{name: "prompt", rule: "blocked-on-interactive-prompt", kind: types.Experience, item: cliEval, events: ev(cmd("stripe fixtures run --file x.json", "Continue? [y/N]", nil, true)), contains: "`stripe fixtures run` waits for input"},
		{name: "not found", rule: "command-not-found", kind: types.Experience, item: cliEval, events: ev(cmd("stripe payment_intents create", "bash: stripe: command not found", types.IntPtr(127), false)), want: []string{"`stripe` wasn't found, so agents couldn't run it. Check the install step, or document how to install it."}},
		{name: "other not found", rule: "command-not-found", kind: types.Experience, item: cliEval, events: ev(cmd("jq .", "bash: jq: command not found", types.IntPtr(127), false)), want: []string{}},
		{name: "unknown other bin", rule: "unknown-flag-or-subcommand", kind: types.Experience, item: cliEval, events: ev(cmd("git frob", "unknown command frob", types.IntPtr(1), false)), want: []string{}},
		{name: "help", rule: "repeated-help-calls", kind: types.Experience, item: cliEval, events: ev(ok("stripe --help"), ok("stripe payment_intents --help"), ok("stripe help payment_intents create")), contains: "Agents read `stripe` help 3 times"},
		{name: "one help", rule: "repeated-help-calls", kind: types.Experience, item: cliEval, events: ev(ok("stripe --help")), want: []string{}},
		{name: "final exit", rule: "nonzero-exit-final", kind: types.Experience, item: cliEval, events: ev(ok("stripe customers list"), cmd("stripe payment_intents create --amount 2000", "error", types.IntPtr(1), false)), want: []string{"The last command, `stripe payment_intents create`, exited with 1."}},
		{name: "final ok", rule: "nonzero-exit-final", kind: types.Experience, item: cliEval, events: ev(cmd("false", "", types.IntPtr(1), false), ok("true")), want: []string{}},
		{name: "auth http", rule: "auth-error-401-403", kind: types.Experience, item: "list-charges-api", events: ev(httpCall("GET", "https://api.stripe.com/v2/charges", 401)), contains: "`GET /v2/charges` returned 401"},
		{name: "auth command", rule: "auth-error-401-403", kind: types.Experience, item: cliEval, events: ev(cmd("stripe customers list", "Error: Invalid API Key provided", types.IntPtr(1), false)), contains: "`stripe customers list` failed with an authentication error"},
		{name: "credentials", rule: "missing-credentials", kind: types.Experience, item: cliEval, events: ev(cmd("stripe customers list", "Error: api key not set", types.IntPtr(1), false)), contains: "couldn't find credentials"},
		{name: "stale", rule: "deprecated-or-stale-base-url", kind: types.Experience, item: "list-charges-api", events: ev(httpCall("GET", "https://api.stripe.com/v1/charges", 200), httpCall("GET", "https://api.stripe.com/v2/old", 410)), want: []string{
			"Agents called /v1 on api.stripe.com, but the current base URL is https://api.stripe.com/v2. Docs or examples may still point at the old version.",
			"`GET /v2/old` returned 410 Gone. Agents still learn the retired endpoint; update the docs that mention it.",
		}},
		{name: "deprecation", rule: "deprecation-warning", kind: types.Experience, item: cliEval, events: ev(ok2("stripe charges create", "Warning: charges create is deprecated, use payment_intents")), severity: "info"},
		{name: "install", rule: "package-install-failed", kind: types.Experience, item: cliEval, events: ev(cmd("npm install stripe-node", "npm error code E404\nnpm error 404 Not Found", types.IntPtr(1), false)), contains: "`npm install stripe-node` failed"},
		{name: "rate limit", rule: "http-rate-limited", kind: types.Experience, item: "list-charges-api", events: ev(httpCall("GET", "https://api.stripe.com/v2/charges", 429)), count: 1},
		{name: "mcp error", rule: "mcp-tool-error", kind: types.Experience, item: "refund-a-payment", events: ev(types.Event{Type: "mcp_call", Server: "stripe", Tool: "create_refund", Args: map[string]any{}, IsError: true, Error: "No such payment_intent: pi_123\nstack"}), want: []string{`MCP tool ` + "`create_refund`" + ` failed: "No such payment_intent: pi_123". Make its input schema and error say what it needs.`}},
		{name: "mcp not called", rule: "mcp-tool-not-called", kind: types.Experience, item: "refund-a-payment", events: ev(answer("I refunded it")), count: 1},
		{name: "mcp called", rule: "mcp-tool-not-called", kind: types.Experience, item: "refund-a-payment", events: ev(types.Event{Type: "mcp_call", Server: "stripe", Tool: "create_refund", Args: map[string]any{}}), want: []string{}},
		{name: "mcp other eval", rule: "mcp-tool-not-called", kind: types.Experience, item: cliEval, events: ev(), want: []string{}},
		{name: "skill not loaded", rule: "skill-not-loaded", kind: types.Experience, item: "payments-skill", events: ev(answer("ok")), contains: "`stripe-payments` Skill"},
		{name: "skill loaded", rule: "skill-not-loaded", kind: types.Experience, item: "payments-skill", events: ev(types.Event{Type: "tool_call", Name: "Skill", Input: map[string]any{"skill": "stripe-payments"}}), want: []string{}},
		{name: "docs 404", rule: "docs-page-404", kind: types.Discovery, item: "best-payments-api", events: ev(fetch("https://docs.stripe.com/old", 404), fetch("https://adyen.com/missing", 404), answer("Stripe")), want: []string{"https://docs.stripe.com/old returned 404 when agents opened it. Redirect it, or fix the links and search results that point there."}},
		{name: "timeout", rule: "timeout", kind: types.Experience, item: cliEval, events: ev(cmd("stripe login", "Press Enter to open the browser", nil, true)), o: opts{timedOut: true}, want: []string{`"Create a $20 test PaymentIntent" timed out while ` + "`stripe login`" + ` waited for input.`}},
		{name: "no timeout", rule: "timeout", kind: types.Experience, item: cliEval, events: ev(answer("done")), want: []string{}},
		{name: "agent error", rule: "agent-error", kind: types.Experience, item: cliEval, events: ev(types.Event{Type: "error", Message: "rate limit reached"}), want: []string{`The agent stopped with an error: "rate limit reached".`}},
		{name: "no answer", rule: "gave-up-without-answer", kind: types.Experience, item: cliEval, events: ev(ok("ls")), want: []string{`The agent ended "Create a $20 test PaymentIntent" without an answer.`}},
		{name: "gave up", rule: "gave-up-without-answer", kind: types.Experience, item: cliEval, events: ev(answer("I tried several things. I wasn't able to create the PaymentIntent without a key.")), contains: "I wasn't able to create the PaymentIntent"},
		{name: "answered", rule: "gave-up-without-answer", kind: types.Experience, item: cliEval, events: ev(answer("Created pi_1 for $20.")), want: []string{}},
		{name: "brand mentioned", rule: "brand-not-mentioned", kind: types.Discovery, item: "best-payments-api", events: ev(answer("Use Stripe.")), want: []string{}},
		{name: "competitor cited", rule: "competitor-cited-instead", kind: types.Discovery, item: "best-payments-api", events: ev(answer("See [Adyen](https://docs.adyen.com/online-payments) and https://www.checkout.com/pricing")), want: []string{
			`For "What is the best payments API?", answers cited Adyen pages, not yours (docs.adyen.com).`,
			`For "What is the best payments API?", answers cited Checkout.com pages, not yours (checkout.com).`,
		}},
		{name: "own cited", rule: "competitor-cited-instead", kind: types.Discovery, item: "best-payments-api", events: ev(answer("https://stripe.com/docs and https://adyen.com")), want: []string{}},
		{name: "recommended", rule: "competitor-recommended", kind: types.Discovery, item: "best-payments-api", events: ev(answer("Stripe is popular. I recommend Adyen.")), o: opts{mentions: []types.BrandMention{{Brand: "Stripe", IsOwnBrand: true, Position: 1, Seq: 1}, {Brand: "Adyen", Position: 2, Recommended: true, Seq: 1}}}, want: []string{`For "What is the best payments API?", answers recommended Adyen.`}},
		{name: "no search", rule: "no-web-search", kind: types.Discovery, item: "best-payments-api", events: ev(answer("Stripe.")), count: 1},
		{name: "searched", rule: "no-web-search", kind: types.Discovery, item: "best-payments-api", events: ev(types.Event{Type: "web_search", Query: "payments api", Results: []types.SearchResult{}}, answer("Stripe.")), want: []string{}},
		{name: "lost", rule: "lost-to-competitor", kind: types.Preference, item: "stripe-vs-adyen", events: ev(answer("Stripe is fine, but go with Adyen.")), o: opts{preference: &types.PreferenceOutcome{Winner: "competitor", Reasons: []string{}, Seqs: []int{1}}}, want: []string{`Agents chose Adyen over Stripe for "Stripe or Adyen?".`}},
		{name: "won", rule: "lost-to-competitor", kind: types.Preference, item: "stripe-vs-adyen", events: ev(answer("Go with Stripe.")), o: opts{preference: &types.PreferenceOutcome{Winner: "brand", Reasons: []string{}, Seqs: []int{1}}}, want: []string{}},
		{name: "no verdict", rule: "lost-to-competitor", kind: types.Preference, item: "stripe-vs-adyen", events: ev(answer("Go with Adyen.")), want: []string{}},
		{name: "wrong score", rule: "blocked-on-interactive-login", kind: types.Discovery, item: "best-payments-api", events: ev(cmd("stripe login", "Press Enter to open the browser", nil, true), answer("Stripe")), want: []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := findings(mkctx(tc.kind, tc.item, tc.events, tc.o), tc.rule)
			got := messages(fs)
			switch {
			case tc.want != nil:
				if !reflect.DeepEqual(got, tc.want) {
					t.Fatalf("got %q", got)
				}
			case tc.contains != "":
				if !strings.Contains(firstMessage(fs), tc.contains) {
					t.Fatalf("got %q", got)
				}
			case tc.severity != "":
				if len(fs) == 0 || fs[0].Severity != tc.severity {
					t.Fatalf("got %#v", fs)
				}
			default:
				if len(fs) != tc.count {
					t.Fatalf("got %q", got)
				}
			}
		})
	}
}

func ok2(command, output string) types.Event { return cmd(command, output, types.IntPtr(0), false) }

func fetch(url string, status int) types.Event {
	return types.Event{Type: "web_fetch", URL: url, Status: types.IntPtr(status)}
}

func TestRuleChecks(t *testing.T) {
	failedPI := cmd("stripe payment_intents create --amount 2000", "", types.IntPtr(1), false)
	twoPI := ev(failedPI, ok("stripe payment_intents create --amount=2000"))
	mcpFailed := ev(types.Event{Type: "mcp_call", Server: "stripe", Tool: "create_refund", Args: map[string]any{}, IsError: true})
	chargeCall := ev(httpCall("GET", "https://api.stripe.com/v1/charges/ch_1?expand=x", 404))
	page := ev(types.Event{Type: "web_fetch", URL: "https://docs.stripe.com/payments/quickstart", OK: true})
	skill := ev(types.Event{Type: "tool_call", Name: "Skill", Input: map[string]any{"skill": "stripe-payments"}})
	newFile := "diff --git a/src/pay.ts b/src/pay.ts\nnew file mode 100644\n--- /dev/null\n+++ b/src/pay.ts\n@@ -0,0 +1 @@\n+x\n"
	deleted := "diff --git a/old.ts b/old.ts\ndeleted file mode 100644\n--- a/old.ts\n+++ /dev/null\n"
	cut := newFile[:40] + "\n[Lightsage cut this diff at 40 bytes]\n" + CutDiffFiles + "\nsrc/pay.ts\nsrc/zz.ts\n"

	cases := []struct {
		name     string
		check    types.RuleCheck
		events   []types.Event
		diff     string
		pass     bool
		seqs     []int
		message  string
		contains string
	}{
		{name: "ran", check: types.RuleCheck{Type: "command_ran", Pattern: "payment_intents create"}, events: twoPI, pass: true, seqs: []int{1, 2}},
		{name: "succeeded", check: types.RuleCheck{Type: "command_succeeded", Pattern: "payment_intents create"}, events: twoPI, pass: true, seqs: []int{2}},
		{name: "never succeeded", check: types.RuleCheck{Type: "command_succeeded", Pattern: "payment_intents create"}, events: ev(failedPI), message: "`stripe payment_intents create` ran but never succeeded (last exit 1)"},
		{name: "not ran", check: types.RuleCheck{Type: "command_ran", Pattern: "refunds"}, events: twoPI, message: "No command matched /refunds/"},
		{name: "bad pattern", check: types.RuleCheck{Type: "command_ran", Pattern: "("}, events: twoPI, message: "Invalid pattern /(/"},
		{name: "no prompt", check: types.RuleCheck{Type: "no_blocking_prompt"}, events: ev(ok("ls")), pass: true},
		{name: "prompt", check: types.RuleCheck{Type: "no_blocking_prompt"}, events: ev(cmd("stripe login", "Press Enter to open the browser", nil, true)), seqs: []int{1}},
		{name: "mcp called", check: types.RuleCheck{Type: "mcp_tool_called", Tool: "create_refund"}, events: mcpFailed, pass: true},
		{name: "mcp errors", check: types.RuleCheck{Type: "mcp_tool_called", Tool: "create_refund", WithoutError: types.BoolPtr(true)}, events: mcpFailed, message: "MCP tool `create_refund` only returned errors"},
		{name: "mcp other", check: types.RuleCheck{Type: "mcp_tool_called", Tool: "list_refunds"}, events: mcpFailed},
		{name: "http", check: types.RuleCheck{Type: "http_call", Method: "get", Path: "/v1/charges/{id}"}, events: chargeCall, pass: true},
		{name: "http status", check: types.RuleCheck{Type: "http_call", Path: "/v1/charges/:id", Status: types.IntPtr(200)}, events: chargeCall, message: "Any /v1/charges/:id returned 404, not 200"},
		{name: "http method", check: types.RuleCheck{Type: "http_call", Method: "POST", Path: "/v1/charges/{id}"}, events: chargeCall},
		{name: "page", check: types.RuleCheck{Type: "page_read", URL: "docs.stripe.com/payments"}, events: page, pass: true},
		{name: "page domain", check: types.RuleCheck{Type: "page_read", URL: "stripe.com"}, events: page, pass: true},
		{name: "page other", check: types.RuleCheck{Type: "page_read", URL: "https://docs.stripe.com/billing"}, events: page},
		{name: "any skill", check: types.RuleCheck{Type: "skill_used"}, events: skill, pass: true},
		{name: "skill", check: types.RuleCheck{Type: "skill_used", Skill: "stripe-payments"}, events: skill, pass: true},
		{name: "other skill", check: types.RuleCheck{Type: "skill_used", Skill: "other"}, events: skill},
		{name: "file", check: types.RuleCheck{Type: "file_exists", Path: "./src/pay.ts"}, diff: newFile, pass: true},
		{name: "other file", check: types.RuleCheck{Type: "file_exists", Path: "src/other.ts"}, diff: newFile},
		{name: "no diff", check: types.RuleCheck{Type: "file_exists", Path: "src/pay.ts"}, contains: "No diff was saved"},
		{name: "deleted file", check: types.RuleCheck{Type: "file_exists", Path: "old.ts"}, diff: deleted},
		{name: "file past the cut", check: types.RuleCheck{Type: "file_exists", Path: "src/zz.ts"}, diff: cut, pass: true},
		{name: "file not in a cut diff", check: types.RuleCheck{Type: "file_exists", Path: "src/other.ts"}, diff: cut},
		{name: "output", check: types.RuleCheck{Type: "output_matches", Pattern: `/pi_\w+/i`}, events: ev(answer("Created PI_123")), pass: true, seqs: []int{1}},
		{name: "output miss", check: types.RuleCheck{Type: "output_matches", Pattern: "refund"}, events: ev(answer("Created pi_123"))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := EvaluateRuleCheck(tc.check, mkctx(types.Experience, cliEval, tc.events, opts{diff: tc.diff}))
			if v.Pass != tc.pass {
				t.Fatalf("pass = %v: %#v", v.Pass, v)
			}
			if tc.seqs != nil && !reflect.DeepEqual(v.Seqs, tc.seqs) {
				t.Fatalf("seqs %v", v.Seqs)
			}
			if tc.message != "" && v.Message != tc.message {
				t.Fatalf("message %q", v.Message)
			}
			if tc.contains != "" && !strings.Contains(v.Message, tc.contains) {
				t.Fatalf("message %q", v.Message)
			}
		})
	}
}

func TestRunTurnsFailedChecksIntoFindings(t *testing.T) {
	result := Run(mkctx(types.Experience, cliEval, ev(cmd("stripe payment_intents create", "", types.IntPtr(1), false))), nil)
	want := []types.RuleVerdict{{RuleID: "command_succeeded", Pass: false, Message: "`stripe payment_intents create` ran but never succeeded (last exit 1)", Seqs: []int{1}}}
	if !reflect.DeepEqual(result.RuleVerdicts, want) {
		t.Fatalf("%#v", result.RuleVerdicts)
	}
	var msg string
	for _, f := range result.Findings {
		if f.RuleID == "command_succeeded" {
			msg = f.Message
		}
	}
	if msg != "\"Create a $20 test PaymentIntent\": `stripe payment_intents create` ran but never succeeded (last exit 1)." {
		t.Fatalf("%q", msg)
	}
}

func TestHelpers(t *testing.T) {
	if re := ToRegexp("/abc/i"); re == nil || !re.MatchString("ABC") {
		t.Fatal("flags")
	}
	if ToRegexp("[") != nil {
		t.Fatal("invalid")
	}
	if !PathMatches("/v1/charges/", "/v1/charges") || PathMatches("/v1/charges", "/v1/charges/ch_1") {
		t.Fatal("paths")
	}
}

func TestJudgeFindings(t *testing.T) {
	r := testutil.Run(types.Experience, cliEval, "", 0)
	got := JudgeFindings(r, []types.JudgeVerdict{
		{Criterion: "A", Pass: types.BoolPtr(false), Reason: "No PaymentIntent was created.", Seqs: []int{3}},
		{Criterion: "B", Pass: types.BoolPtr(true), Reason: "ok", Seqs: []int{1}},
		{Criterion: "C", Reason: "unclear", Seqs: []int{1}},
	}, "Create")
	want := []types.Finding{
		{RuleID: "judge", Score: types.Experience, Severity: "error", Message: `"Create": No PaymentIntent was created.`, Runs: []types.RunRef{{RunID: r.ID, Seq: 3}}, ItemID: cliEval, Key: "judge:A"},
		{RuleID: Undecided, Score: types.Experience, Severity: "error", Message: `Undecided: "Create": unclear`, Runs: []types.RunRef{{RunID: r.ID, Seq: 1}}, ItemID: cliEval, Key: "undecided:C"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%#v", got)
	}
}
