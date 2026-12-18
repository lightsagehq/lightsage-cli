package capture

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/lightsagehq/lightsage-cli/internal/local/testutil"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

type E = types.Event

func capt(events []E) types.Capture {
	c := testutil.Config()
	return Capture(testutil.Transcript(events), c.Brand, c.Competitors)
}

var expected = map[string]struct {
	count      int
	first      string
	firstTitle string
	last       string
}{
	"antigravity":    {16, "https://vertexaisearch.cloud.google.com/grounding-api-redirect/FAKE826D3368B9D2F6CB692585C09A32DA98242058163D42A983951F702AA38F1307551DDF3A99E069D885416D8E23423A67C613C5C074C4A311982621340B1737AFCE7CF9105BEF2ECEE3BC", "semrush.com", "https://vertexaisearch.cloud.google.com/grounding-api-redirect/FAKEE99E71654D7366186B55BF3C658B75DABC1981554A2B880284526FA4DAFDBB530CBBE3E1B2C64CF7310EE1B44FDDF76DCF2D59EF9CD14F238E60022EA536C782C894A230B91892F628799D64170A9D=="},
	"claude-code":    {17, "https://www.postgresql.org/docs/9/transaction-iso.html", "Supported Versions: Current (18) / 17 / 16 / 15 / 14", "https://www.vincentschmalbach.com/configuring-transaction-isolation-levels-in-postgresql/"},
	"codex":          {21, "https://sourcerankai.com/blog/profound-vs-scrunch-vs-otterly.ai/", "Profound vs Scrunch vs Otterly.ai Compared | SourceRank AI", "https://www.marketing91.com/best-geo-tools/"},
	"cursor":         {5, "https://help.otterly.ai/do-you-provide-an-api-for-otterlyai", "Do you provide an API for OtterlyAI?", "https://otterly.ai/"},
	"github-copilot": {9, "https://www.codecademy.com/", "Learn to Code - for Free | Codecademy", "https://www.codingame.com/"},
	"grok":           {69, "https://www.withgauge.com/resources/top-tools-for-agent-led-growth-alg-2026/", "", "https://getintel.ai/blog/peec-ai-pricing-2026/"},
	"hermes":         {5, "https://www.reddit.com/r/SaaS/comments/1rbv16m/ai_agents_are_picking_tools_for_developers_now/", "AI agents are picking tools for developers now, How ...", "https://addyosmani.com/blog/good-spec/"},
	"kilo":           {8, "https://www.harborfreight.com/", "Harbor Freight | Built for Tool People", "https://www.grainger.com/category/tools?msockid=00000000000040008000000000000003"},
	"muse":           {10, "https://www.bestgeosoftware.com/blog/tools-to-monitor-product-recommendations-in-ai-assistants/", "Tools to monitor product recommendations in AI assistants", "https://www.omg.ad/resources/best-geo-tools"},
	"openclaw":       {5, "https://scrimba.com/articles/best-ai-coding-assistants-2026/", "Best AI Coding Assistants 2026: Cursor vs Copilot vs Claude Code", "https://aitoolkitpro.blog/best-ai-coding-tools-2026/"},
	"opencode":       {8, "https://lightsage.com/docs/guides/agent-tracking-middleware", "Detect AI agent visits with agent tracking middleware", "https://github.com/team2027/track"},
	"pi":             {12, "https://kordy.io/", "Get your product recommended inside Claude Code.", "https://rankingbite.com/blog/generative-engine-optimization-tools/"},
}

func TestRecordedHarnessSearchCalls(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "testdata", "harness_search_calls.json"))
	if err != nil {
		t.Fatal(err)
	}
	var calls map[string]struct {
		Call struct {
			ToolName string `json:"tool_name"`
			Input    any    `json:"input"`
			Output   any    `json:"output"`
		} `json:"call"`
	}
	if err := json.Unmarshal(data, &calls); err != nil {
		t.Fatal(err)
	}
	for harness, c := range calls {
		t.Run(harness, func(t *testing.T) {
			output, ok := c.Call.Output.(string)
			if !ok {
				raw, _ := json.Marshal(c.Call.Output)
				output = string(raw)
			}
			result := capt([]E{
				{Type: "tool_call", CallID: "c1", Name: c.Call.ToolName, Input: c.Call.Input},
				{Type: "tool_result", CallID: "c1", Output: output},
			})
			want, ok := expected[harness]
			if !ok {
				t.Fatalf("no expectation for %s", harness)
			}
			if len(result.Searches) != 1 {
				t.Fatal(result.Searches)
			}
			pages := result.Searches[0].Results
			if len(pages) != want.count || pages[0].URL != want.first || pages[0].Title != want.firstTitle || pages[len(pages)-1].URL != want.last {
				t.Fatalf("got %d pages, first %+v, last %+v", len(pages), pages[0], pages[len(pages)-1])
			}
			if len(result.PagesRead) != 0 {
				t.Fatal(result.PagesRead)
			}
		})
	}
}

func TestTypedEvents(t *testing.T) {
	r := capt([]E{
		{Type: "web_search", Query: "best payments api", Results: []types.SearchResult{{URL: "https://stripe.com/docs"}}},
		{Type: "web_fetch", URL: "https://stripe.com/docs/api", OK: true, Status: types.IntPtr(200)},
		{Type: "web_fetch", URL: "https://www.google.com/search?q=stripe", OK: true},
		{Type: "command", Cmd: "curl -s -X POST https://api.stripe.com/v1/charges -d amount=2000", ExitCode: types.IntPtr(0), Output: "HTTP/2 401\n{}"},
		{Type: "mcp_call", Server: "stripe", Tool: "create_refund", Args: map[string]any{}, IsError: true, Error: "No such payment"},
		{Type: "http_call", Method: "get", URL: "https://api.stripe.com/v2/charges?limit=5", Status: types.IntPtr(200)},
		{Type: "final", Text: "Use [Stripe docs](https://stripe.com/docs/payments) or https://adyen.com/pricing."},
	})
	queries := []string{}
	for _, s := range r.Searches {
		queries = append(queries, s.Query)
	}
	if !slices.Equal(queries, []string{"best payments api", "stripe"}) {
		t.Fatal(queries)
	}
	if !reflect.DeepEqual(r.PagesRead, []types.CapturePage{{Seq: 2, URL: "https://stripe.com/docs/api"}, {Seq: 4, URL: "https://api.stripe.com/v1/charges"}}) {
		t.Fatal(r.PagesRead)
	}
	if !reflect.DeepEqual(r.Commands, []types.CaptureCommand{{Seq: 4, Cmd: "curl -s -X POST https://api.stripe.com/v1/charges -d amount=2000", ExitCode: types.IntPtr(0)}}) {
		t.Fatal(r.Commands)
	}
	if !reflect.DeepEqual(r.HTTPCalls, []types.CaptureHTTPCall{
		{Seq: 4, Method: "POST", URL: "https://api.stripe.com/v1/charges", Path: "/v1/charges", Status: types.IntPtr(401)},
		{Seq: 6, Method: "GET", URL: "https://api.stripe.com/v2/charges?limit=5", Path: "/v2/charges", Status: types.IntPtr(200)},
	}) {
		t.Fatal(r.HTTPCalls)
	}
	if !reflect.DeepEqual(r.MCPCalls, []types.CaptureMCPCall{{Seq: 5, Server: "stripe", Tool: "create_refund", IsError: true, Error: "No such payment"}}) {
		t.Fatal(r.MCPCalls)
	}
	if !reflect.DeepEqual(r.PagesCited, []types.CapturePage{{Seq: 7, URL: "https://stripe.com/docs/payments", Title: "Stripe docs"}, {Seq: 7, URL: "https://adyen.com/pricing"}}) {
		t.Fatal(r.PagesCited)
	}
	if len(r.Mentions) != 2 || r.Mentions[0].Brand != "Stripe" || r.Mentions[1].Brand != "Adyen" {
		t.Fatal(r.Mentions)
	}
}

func TestRawToolCalls(t *testing.T) {
	r := capt([]E{
		{Type: "tool_call", CallID: "a", Name: "Bash", Input: map[string]any{"command": "stripe login"}},
		{Type: "tool_result", CallID: "a", Output: "Your pairing code is: humble-lark\nPress Enter to open the browser (^C to quit)", IsError: true},
		{Type: "tool_call", CallID: "b", Name: "mcp__stripe__create_refund", Input: map[string]any{"payment_intent": "pi_123"}},
		{Type: "tool_result", CallID: "b", Output: "Unknown payment", IsError: true},
		{Type: "tool_call", CallID: "c", Name: "Skill", Input: map[string]any{"skill": "stripe-payments"}},
		{Type: "tool_call", CallID: "d", Name: "Read", Input: map[string]any{"file_path": "/home/agent/.claude/skills/stripe-checkout/SKILL.md"}},
		{Type: "tool_call", CallID: "e", Name: "Bash", Input: map[string]any{"command": "stripe --help"}},
		{Type: "tool_result", CallID: "e", Output: "Exit code 2\nunknown flag", IsError: true},
	})
	if !reflect.DeepEqual(r.Commands, []types.CaptureCommand{{Seq: 1, Cmd: "stripe login", ExitCode: types.IntPtr(1), BlockedOnPrompt: true}, {Seq: 7, Cmd: "stripe --help", ExitCode: types.IntPtr(2)}}) {
		t.Fatal(r.Commands)
	}
	if !reflect.DeepEqual(r.MCPCalls, []types.CaptureMCPCall{{Seq: 3, Server: "stripe", Tool: "create_refund", IsError: true, Error: "Unknown payment"}}) {
		t.Fatal(r.MCPCalls)
	}
	if !reflect.DeepEqual(r.SkillsUsed, []types.CaptureSkill{{Seq: 5, Skill: "stripe-payments"}, {Seq: 6, Skill: "stripe-checkout"}}) {
		t.Fatal(r.SkillsUsed)
	}
}

func TestNoDoubleCount(t *testing.T) {
	r := capt([]E{
		{Type: "tool_call", CallID: "a", Name: "Bash", Input: map[string]any{"command": "ls"}},
		{Type: "command", CallID: "a", Cmd: "ls", ExitCode: types.IntPtr(0)},
	})
	if len(r.Commands) != 1 {
		t.Fatal(r.Commands)
	}
}

func TestFallbackAnswer(t *testing.T) {
	r := capt([]E{{Type: "message", Role: "assistant", Text: "Paddle is fine."}})
	if !reflect.DeepEqual(r.Mentions, []types.BrandMention{{Brand: "Paddle", Position: 1, Seq: 1}}) {
		t.Fatal(r.Mentions)
	}
}

func mentions(text string) []types.BrandMention {
	c := testutil.Config()
	return BrandMentions(text, 9, c.Brand, c.Competitors)
}

func TestBrandMentions(t *testing.T) {
	got := mentions("Adyen is enterprise-focused. Paddle is a merchant of record.\n\nI'd recommend Stripe for most startups.")
	want := []types.BrandMention{
		{Brand: "Adyen", Position: 1, Seq: 9},
		{Brand: "Paddle", Position: 2, Seq: 9},
		{Brand: "Stripe", IsOwnBrand: true, Position: 3, Recommended: true, Seq: 9},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	ranked := mentions("Top options:\n1. **Adyen** - global coverage\n2. **Stripe** - best docs\n3. Paddle - handles tax")
	if len(ranked) != 3 || ranked[0].Brand != "Adyen" || ranked[0].Rank != 1 || !ranked[0].Recommended || ranked[1].Rank != 2 || ranked[1].Recommended || ranked[2].Brand != "Paddle" || ranked[2].Rank != 3 {
		t.Fatal(ranked)
	}
	if m := mentions("See stripe.com"); len(m) != 1 || m[0].Brand != "Stripe" {
		t.Fatal(m)
	}
	if len(mentions("Nothing here")) != 0 {
		t.Fatal("none")
	}
}

func TestNegatedRecommendations(t *testing.T) {
	recommended := func(text string) map[string]bool {
		out := map[string]bool{}
		for _, m := range mentions(text) {
			out[m.Brand] = m.Recommended
		}
		return out
	}
	cases := []struct {
		text string
		want map[string]bool
	}{
		{"I wouldn't recommend Stripe for this; go with Adyen.", map[string]bool{"Stripe": false, "Adyen": true}},
		{"I would not recommend Stripe here. Adyen is the best choice.", map[string]bool{"Stripe": false, "Adyen": true}},
		{"I don't think I'd recommend Stripe for marketplaces.", map[string]bool{"Stripe": false}},
		{"Stripe isn't the best fit for marketplaces.", map[string]bool{"Stripe": false}},
		{"Options:\n1. Stripe - popular\n2. Adyen - enterprise\n\nI wouldn't recommend Stripe for this team.", map[string]bool{"Stripe": false, "Adyen": false}},
		{"Rather than Adyen, I'd go with Stripe.", map[string]bool{"Stripe": true, "Adyen": false}},
		{"Adyen works, but I'd recommend Stripe.", map[string]bool{"Stripe": true, "Adyen": false}},
		{"I wouldn't use Adyen but recommend Stripe.", map[string]bool{"Stripe": true, "Adyen": false}},
		{"Verdict: I wouldn't recommend Stripe.", map[string]bool{"Stripe": false}},
		{"Adyen is fine, but the winner is clearly my pick: Stripe.", map[string]bool{"Stripe": true, "Adyen": false}},
		{"Stripe is the winner and my pick.", map[string]bool{"Stripe": true}},
	}
	for _, c := range cases {
		if got := recommended(c.text); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: got %v, want %v", c.text, got, c.want)
		}
	}
}

func TestBlockingPrompt(t *testing.T) {
	cases := []struct {
		cmd, out string
		exit     *int
		timedOut bool
		want     string
	}{
		{"stripe login", "Press Enter to open the browser or visit https://dashboard.stripe.com", nil, true, "login"},
		{"npm init", "package name: (app)\nIs this OK? (yes) [y/N]", nil, true, "input"},
		{"gh auth login", "error: input device is not a TTY", types.IntPtr(1), false, "tty"},
		{"acme login", "", nil, true, "login"},
		{"ls", "Press Enter to continue appears in a README", types.IntPtr(0), false, ""},
		{"make", "", types.IntPtr(2), false, ""},
	}
	for _, c := range cases {
		if got := BlockingPrompt(c.cmd, c.out, c.exit, c.timedOut); got != c.want {
			t.Fatalf("%s: got %q", c.cmd, got)
		}
	}
}

func TestHTTPCallsInCommand(t *testing.T) {
	if got := HTTPCallsInCommand(`curl -sS https://api.stripe.com/v1/charges?limit=5 -u ":" -w "%{http_code}"`, `{"data":[]}200`); !reflect.DeepEqual(got, []HTTPCall{{"GET", "https://api.stripe.com/v1/charges?limit=5", types.IntPtr(200)}}) {
		t.Fatal(got)
	}
	if got := HTTPCallsInCommand("curl -I https://stripe.com/docs", "HTTP/1.1 301 Moved\nHTTP/2 404")[0]; !reflect.DeepEqual(got, HTTPCall{"HEAD", "https://stripe.com/docs", types.IntPtr(404)}) {
		t.Fatal(got)
	}
	if got := HTTPCallsInCommand("http POST api.stripe.com/v1/refunds charge=ch_1", "HTTP/1.1 200 OK")[0]; got.Method != "POST" || got.URL != "https://api.stripe.com/v1/refunds" || *got.Status != 200 {
		t.Fatal(got)
	}
	if got := HTTPCallsInCommand("wget https://stripe.com/x.json", "HTTP request sent, awaiting response... 404 Not Found")[0]; *got.Status != 404 {
		t.Fatal(got)
	}
	if got := HTTPCallsInCommand(`node -e "fetch('https://api.stripe.com/v1/customers', { method: 'POST' })"`, ""); !reflect.DeepEqual(got, []HTTPCall{{"POST", "https://api.stripe.com/v1/customers", nil}}) {
		t.Fatal(got)
	}
	if got := HTTPCallsInCommand(`python -c "import requests; requests.delete('https://api.stripe.com/v1/customers/cus_1')"`, ""); got[0].Method != "DELETE" {
		t.Fatal(got)
	}
	if got := HTTPCallsInCommand("echo hi && ls", ""); len(got) != 0 {
		t.Fatal(got)
	}
	several := HTTPCallsInCommand("curl https://a.stripe.com/1 && curl https://a.stripe.com/2", "HTTP/2 200")
	if len(several) != 2 || several[0].Status != nil || several[1].Status != nil {
		t.Fatal(several)
	}
}
