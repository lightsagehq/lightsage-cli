package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/lightsagehq/lightsage-cli/internal/local/agents"
	"github.com/lightsagehq/lightsage-cli/internal/local/config"
	"github.com/lightsagehq/lightsage-cli/internal/local/draft"
	"github.com/lightsagehq/lightsage-cli/internal/local/skill"
	"github.com/lightsagehq/lightsage-cli/internal/local/testutil"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
	"github.com/spf13/cobra"
)

var testdata, _ = filepath.Abs("../testdata")

const minimalConfig = `version: 1
brand:
  name: Stripe
  domain: stripe.com
competitors: [Adyen]
agents: [claude-code:claude-sonnet-5-5]
prompts:
  - id: best-payments-api
    text: What is the best payments API?
    topic: Payments
`

func TestMain(m *testing.M) {
	os.Setenv("LIGHTSAGE_NO_KEYCHAIN", "1")
	os.Setenv("NO_COLOR", "1")
	os.Exit(m.Run())
}

type harness struct {
	deps   Deps
	runner *testutil.FakeRunner
	answer string
	judge  string
	draft  string
}

func newHarness(t *testing.T) *harness {
	h := &harness{runner: &testutil.FakeRunner{}, answer: "Stripe is the best payments API."}
	driver := testutil.ReplayDriver(func(prompt string) string {
		if h.judge != "" && strings.HasPrefix(prompt, "Judge one run") {
			return testutil.ClaudeStream(nil, h.judge)
		}
		return testutil.ClaudeStream(nil, h.answer)
	})
	h.runner.Handler = func(cmd string, box *testutil.FakeBox) (types.RunOutput, bool) {
		if strings.HasPrefix(cmd, "cat") && box.Spec.Labels["lightsage.role"] == "draft" && h.draft != "" {
			box.SetFile("/workspace/lightsage.yaml", h.draft)
		}
		return types.RunOutput{}, false
	}
	h.deps = Deps{
		Runner:   func() types.Runner { return h.runner },
		Detect:   func(context.Context) []agents.Detected { return []agents.Detected{testutil.Detected(driver)} },
		Env:      map[string]string{},
		Image:    "img",
		Stdin:    strings.NewReader(""),
		APIKey:   func(*cobra.Command) string { return "" },
		APIURL:   func(*cobra.Command) string { return "" },
		Version:  "test",
		Home:     t.TempDir(),
		Cwd:      t.TempDir(),
		GitClone: func(context.Context, string, string) error { return errors.New("no network in tests") },
	}
	return h
}

func (h *harness) write(t *testing.T, name, text string) {
	if err := os.WriteFile(filepath.Join(h.deps.Cwd, name), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newRoot(d *Deps) *cobra.Command {
	root := &cobra.Command{Use: "lightsage", SilenceErrors: true, SilenceUsage: true}
	root.PersistentFlags().StringP("output-format", "o", "pretty", "")
	root.PersistentFlags().String("jq", "", "")
	root.PersistentFlags().String("color", "never", "")
	root.PersistentFlags().String("server-url", "", "")
	auth := &cobra.Command{Use: "auth"}
	auth.AddCommand(&cobra.Command{Use: "login", RunE: func(cmd *cobra.Command, _ []string) error {
		fmt.Fprint(cmd.OutOrStdout(), "form login")
		return nil
	}})
	root.AddCommand(auth, &cobra.Command{Use: "agents"})
	Register(root, d)
	return root
}

type result struct {
	out, err string
	code     int
	error    error
}

func (h *harness) run(args ...string) result {
	root := newRoot(&h.deps)
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(args)
	err := root.ExecuteContext(context.Background())
	code := 0
	if err != nil {
		code, _ = ExitCode(err)
		if code == 0 {
			code = -1
		}
	}
	return result{out: out.String(), err: errb.String(), code: code, error: err}
}

func TestValidate(t *testing.T) {
	h := newHarness(t)
	h.deps.Cwd = testdata
	r := h.run("validate", "-o", "json")
	var got map[string]any
	if r.code != 0 || json.Unmarshal([]byte(r.out), &got) != nil || got["valid"] != true {
		t.Fatalf("valid config: %+v", r)
	}

	h = newHarness(t)
	h.write(t, "lightsage.yaml", "version: 1\nbrand: {name: A}\n")
	r = h.run("validate")
	if r.code != ExitUsage || !strings.Contains(r.out, "error") {
		t.Errorf("invalid config: %+v", r)
	}
	if r = newHarness(t).run("validate"); r.code != ExitUsage || !strings.Contains(r.err, "No lightsage.yaml here") {
		t.Errorf("missing config: %+v", r)
	}
}

func TestCheckExitCodes(t *testing.T) {
	tests := []struct {
		name   string
		answer string
		config string
		args   []string
		code   int
	}{
		{"passes", "Stripe is the best payments API.", minimalConfig, nil, ExitPassed},
		{"misses without a threshold", "Adyen is the best payments API.", minimalConfig, nil, ExitPassed},
		{"fails --fail-on", "Adyen is the best payments API.", minimalConfig, []string{"--fail-on", "discovery>0"}, ExitFailed},
		{"fails failOn in the config", "Adyen is the best payments API.", minimalConfig + "failOn: [discovery>0]\n", nil, ExitFailed},
		{"percent threshold holds", "Adyen is the best payments API.", minimalConfig, []string{"--fail-on", "discovery>100%"}, ExitPassed},
		{"bad threshold", "", minimalConfig, []string{"--fail-on", "discovery<1"}, ExitUsage},
		{"bad flag", "", minimalConfig, []string{"--nope"}, ExitUsage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			h.answer = tt.answer
			h.write(t, "lightsage.yaml", tt.config)
			r := h.run(append([]string{"check", "--yes", "-o", "json"}, tt.args...)...)
			if r.code != tt.code {
				t.Fatalf("code %d, want %d: %+v", r.code, tt.code, r)
			}
			if tt.code == ExitPassed || tt.code == ExitFailed {
				var card types.Scorecard
				if err := json.Unmarshal([]byte(r.out), &card); err != nil || card.SessionID == "" {
					t.Errorf("stdout isn't only the scorecard JSON: %q", r.out)
				}
			}
		})
	}
}

func TestCheckSetupErrors(t *testing.T) {
	h := newHarness(t)
	h.write(t, "lightsage.yaml", minimalConfig)
	h.runner.Unavailable = "Docker isn't running. Start Docker Desktop, then try again"
	if r := h.run("check"); r.code != ExitSetup || !strings.Contains(r.err, "Docker isn't running") {
		t.Errorf("no docker: %+v", r)
	}
	h = newHarness(t)
	h.write(t, "lightsage.yaml", minimalConfig)
	h.deps.Detect = func(context.Context) []agents.Detected { return nil }
	if r := h.run("check", "-o", "json"); r.code != ExitSetup || !strings.Contains(r.out, `"exit_code": 3`) {
		t.Errorf("no agent: %+v", r)
	}
	h = newHarness(t)
	h.write(t, "lightsage.yaml", "version: 1\n")
	if r := h.run("check"); r.code != ExitUsage {
		t.Errorf("config error: %+v", r)
	}
}

func TestCheckSkipsAnExpiredOptionalAgent(t *testing.T) {
	h := newHarness(t)
	h.write(t, "lightsage.yaml", strings.Replace(minimalConfig, "agents: [claude-code:claude-sonnet-5-5]", "agents: [claude-code:claude-sonnet-5-5, opencode:gpt-6-1-terra]", 1))
	old := int64(1)
	expired := &types.AgentCredentials{ExpiresAt: &old, Logins: []string{"chatgpt"}}
	detect := h.deps.Detect
	h.deps.Detect = func(ctx context.Context) []agents.Detected {
		return append(detect(ctx), agents.Detected{Harness: types.OpenCode, Driver: agents.Drivers[types.OpenCode], Credentials: expired})
	}
	r := h.run("check", "-o", "json")
	if r.code != 0 || !strings.Contains(r.err, "Skipping opencode:gpt-6-1-terra") {
		t.Fatalf("%+v", r)
	}

	h.write(t, "lightsage.yaml", strings.Replace(minimalConfig, "agents: [claude-code:claude-sonnet-5-5]", "agents: [opencode:gpt-6-1-terra]", 1))
	if r := h.run("check"); r.code != ExitSetup {
		t.Errorf("only the expired optional agent: %+v", r)
	}
}

func TestQuickAndFullCheck(t *testing.T) {
	h := newHarness(t)
	h.deps.Cwd = t.TempDir()
	config := strings.Replace(minimalConfig, "prompts:\n", "samples: 2\nprompts:\n", 1)
	for i := 2; i <= 5; i++ {
		config += fmt.Sprintf("  - id: p%d\n    text: Which payments API should I use, option %d?\n    topic: Payments\n", i, i)
	}
	h.write(t, "lightsage.yaml", config)
	quick := h.run("check", "-o", "json")
	var card types.Scorecard
	_ = json.Unmarshal([]byte(quick.out), &card)
	if quick.code != 0 || card.Scores[types.Discovery].Total != 3 || !strings.Contains(quick.err, "Quick check: 3 of 5") {
		t.Errorf("quick: %+v", quick)
	}
	full := h.run("check", "--full", "-o", "json")
	_ = json.Unmarshal([]byte(full.out), &card)
	if full.code != 0 || card.Scores[types.Discovery].Total != 10 {
		t.Errorf("full: total %d, %+v", card.Scores[types.Discovery].Total, full)
	}
}

func TestCheckDraftsAMissingConfig(t *testing.T) {
	h := newHarness(t)
	h.draft = minimalConfig
	r := h.run("check", "stripe.com", "--yes", "-o", "json")
	if r.code != 0 {
		t.Fatalf("%+v", r)
	}
	var card types.Scorecard
	if err := json.Unmarshal([]byte(r.out), &card); err != nil || card.Scores[types.Discovery].Total != 1 {
		t.Errorf("stdout = %q", r.out)
	}
	data, _ := os.ReadFile(filepath.Join(h.deps.Cwd, "lightsage.yaml"))
	if !strings.Contains(string(data), "best-payments-api") || draft.IsUnreviewed(string(data)) {
		t.Errorf("config = %s", data)
	}
	if roles := h.runner.Boxes[0].Spec.Labels["lightsage.role"]; roles != "draft" {
		t.Errorf("first box role = %q", roles)
	}

	h = newHarness(t)
	h.draft = minimalConfig
	r = h.run("check", "stripe.com")
	if r.code != ExitSetup || !strings.Contains(r.err, "Run lightsage draft to write one, or add lightsage.yaml yourself") || len(h.runner.Boxes) != 0 {
		t.Errorf("without --yes off a terminal: %+v", r)
	}
	if _, err := os.Stat(filepath.Join(h.deps.Cwd, "lightsage.yaml")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("drafted without --yes off a terminal: %v", err)
	}
}

func TestCheckWithoutAgentsWritesTheBrief(t *testing.T) {
	h := newHarness(t)
	h.deps.Detect = func(context.Context) []agents.Detected { return nil }
	r := h.run("check", "stripe.com", "--yes")
	if r.code != ExitSetup || !strings.Contains(r.out, "No lightsage.yaml yet") {
		t.Errorf("%+v", r)
	}
	if _, err := os.Stat(filepath.Join(h.deps.Cwd, ".lightsage/draft/brief.md")); err != nil {
		t.Error("no brief")
	}
}

func TestDraft(t *testing.T) {
	h := newHarness(t)
	openapi := filepath.Join(testdata, "openapi.yaml")
	r := h.run("draft", "stripe.com", "--openapi", openapi, "--template", "--allow-outside-paths")
	if r.code != 0 || !strings.Contains(r.out, "Read 4 API operations.") || !strings.Contains(r.out, "Wrote .lightsage/draft/brief.md and a starter lightsage.yaml") {
		t.Fatalf("%+v", r)
	}
	brief, _ := os.ReadFile(filepath.Join(h.deps.Cwd, ".lightsage/draft/brief.md"))
	if !strings.Contains(string(brief), "`GET /v1/charges` GetCharges") {
		t.Errorf("brief = %s", brief)
	}
	if ignore, _ := os.ReadFile(filepath.Join(h.deps.Cwd, ".lightsage/.gitignore")); string(ignore) != "*\n" {
		t.Errorf(".gitignore = %q", ignore)
	}
	if v := h.run("validate", "--allow-outside-paths"); v.code != ExitUsage || !strings.Contains(v.out, `error at prompts.0.topic: Replace the placeholder "TODO: topic 1" with a real value`) || !strings.Contains(v.out, "error at competitors.0.domain") {
		t.Errorf("starter placeholders validate: %+v", v)
	}

	h = newHarness(t)
	r = h.run("draft", "stripe.com", "--print", "--kind", "custom")
	if !strings.HasPrefix(r.out, "# Draft lightsage.yaml for Stripe (stripe.com)") {
		t.Errorf("print = %q", r.out)
	}
	if _, err := os.Stat(filepath.Join(h.deps.Cwd, ".lightsage")); err == nil {
		t.Error("--print wrote files")
	}
	r = h.run("draft", "stripe.com", "--print", "-o", "json")
	var got map[string]any
	if json.Unmarshal([]byte(r.out), &got) != nil || !strings.Contains(fmt.Sprint(got["instructions"]), "Follow the brief") || fmt.Sprint(got["kinds"]) != "[custom]" {
		t.Errorf("json = %s", r.out)
	}

	h = newHarness(t)
	h.write(t, "lightsage.yaml", "brand: { name: A, domain: a.dev }\n")
	if r = h.run("draft", "a.dev", "--template"); r.code != ExitUsage || !strings.Contains(r.err, "already exists") {
		t.Errorf("%+v", r)
	}
}

func TestInstructions(t *testing.T) {
	h := newHarness(t)
	text := h.run("instructions")
	var data struct {
		Topics []GuidanceTopic `json:"topics"`
		Skill  string          `json:"skill"`
	}
	if err := json.Unmarshal([]byte(h.run("instructions", "-o", "json").out), &data); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"check", "eval add", "eval run", "eval list", "compare", "validate", "draft", "judge", "agents"} {
		if !strings.Contains(text.out, "lightsage "+command) || !strings.Contains(skill.SKILL(), "lightsage "+command) {
			t.Errorf("%q isn't covered", command)
		}
	}
	if len(data.Topics) != len(GuidanceTopics) || data.Skill != "lightsage-cli" {
		t.Errorf("json = %+v", data)
	}
	if r := h.run("instructions", "judge"); !strings.Contains(r.out, "(judging)") || strings.Contains(r.out, "(draft)") {
		t.Errorf("judge topic = %s", r.out)
	}
	if r := h.run("instructions", "nope"); r.code != ExitUsage || !strings.Contains(r.err, "Topics: draft") {
		t.Errorf("%+v", r)
	}
}

func TestInstallSkill(t *testing.T) {
	setup := func(t *testing.T) *harness {
		h := newHarness(t)
		for _, dir := range []string{".claude", ".codex"} {
			_ = os.MkdirAll(filepath.Join(h.deps.Home, dir), 0o755)
		}
		return h
	}
	h := setup(t)
	r := h.run("install-skill")
	if !strings.Contains(r.out, "Installed lightsage-cli to ~/.claude/skills (claude-code)") || !strings.Contains(r.out, "Installed lightsage-cli to ~/.agents/skills (codex)") {
		t.Errorf("%+v", r)
	}
	for _, p := range []string{".claude/skills/lightsage-cli/SKILL.md", ".agents/skills/lightsage-cli/SKILL.md"} {
		if data, err := os.ReadFile(filepath.Join(h.deps.Home, p)); err != nil || !strings.HasPrefix(string(data), "---\nname: lightsage-cli\n") {
			t.Errorf("%s: %v", p, err)
		}
	}

	h = setup(t)
	r = h.run("install-skill", "--agent", "pi", "--project", "--dry-run", "-o", "json")
	var dry struct {
		DryRun bool        `json:"dryRun"`
		Copies []SkillCopy `json:"copies"`
	}
	_ = json.Unmarshal([]byte(r.out), &dry)
	if !dry.DryRun || len(dry.Copies) != 1 || dry.Copies[0].To != filepath.Join(h.deps.Cwd, ".pi/skills/lightsage-cli") {
		t.Errorf("dry run = %s", r.out)
	}
	if _, err := os.Stat(filepath.Join(h.deps.Cwd, ".pi")); err == nil {
		t.Error("dry run copied files")
	}
	h.run("install-skill", "--agent", "opencode", "--project")
	if _, err := os.Stat(filepath.Join(h.deps.Cwd, ".opencode/skills/lightsage-cli/SKILL.md")); err != nil {
		t.Error(err)
	}

	h = setup(t)
	var cloned string
	h.deps.GitClone = func(_ context.Context, url, dest string) error {
		cloned = dest
		if url != SkillsRepo {
			return errors.New("wrong repo")
		}
		for _, name := range []string{"get-started", "lightsage-cli"} {
			_ = os.MkdirAll(filepath.Join(dest, "skills", name), 0o755)
			_ = os.WriteFile(filepath.Join(dest, "skills", name, "SKILL.md"), []byte("---\nname: "+name+"\ndescription: x\n---\nfrom github\n"), 0o644)
		}
		return os.MkdirAll(filepath.Join(dest, ".git"), 0o755)
	}
	for _, args := range [][]string{{"install-skill"}, {"install-skill", "--from-github"}, {"install-skill"}} {
		r = h.run(args...)
		if r.code != 0 {
			t.Fatalf("%v: %+v", args, r)
		}
		for _, root := range []string{".agents", ".claude"} {
			dir := filepath.Join(h.deps.Home, root, "skills")
			data, err := os.ReadFile(filepath.Join(dir, skill.Name, "SKILL.md"))
			if err != nil || string(data) != skill.SKILL() {
				t.Fatalf("%v replaced the bundled CLI workflow under %s: %v", args, dir, err)
			}
			if slices.Contains(args, "--from-github") {
				data, err = os.ReadFile(filepath.Join(dir, "get-started", "SKILL.md"))
				if err != nil || !strings.Contains(string(data), "from github") {
					t.Fatalf("missing companion skill under %s: %v", dir, err)
				}
			}
		}
	}
	if _, err := os.Stat(filepath.Dir(cloned)); err == nil {
		t.Error("the clone wasn't removed")
	}

	empty := newHarness(t)
	if r := empty.run("install-skill"); r.code != ExitSetup || !strings.Contains(r.err, "No coding agent found") {
		t.Errorf("%+v", r)
	}
	if r := h.run("install-skill", "--agent", "cursor"); r.code != ExitUsage || !strings.Contains(r.err, "Unknown agent") {
		t.Errorf("%+v", r)
	}
}

func TestAgents(t *testing.T) {
	h := newHarness(t)
	r := h.run("agents", "-o", "json")
	var rows []agentRow
	if err := json.Unmarshal([]byte(r.out), &rows); err != nil {
		t.Fatalf("%v: %s", err, r.out)
	}
	if len(rows) != 4 || !rows[0].SignedIn || rows[0].Harness != types.ClaudeCode || rows[1].SignedIn || rows[1].SignIn == "" {
		t.Errorf("rows = %+v", rows)
	}
	runnable := 0
	for _, m := range rows[0].Models {
		if m.Runnable {
			runnable++
		}
		if m.Default != (m.Model == "claude-sonnet-5-5") {
			t.Errorf("default flag on %s", m.Model)
		}
	}
	if runnable == 0 {
		t.Error("no runnable Claude Code model")
	}
	text := h.run("agents")
	if !strings.Contains(text.out, "Replay (claude-code): signed in (test), default claude-code:claude-sonnet-5-5") || !strings.Contains(text.out, "To sign in: Run `codex login`") {
		t.Errorf("text = %s", text.out)
	}

	pi := agents.Detected{Harness: types.Pi, Driver: agents.Drivers[types.Pi], Credentials: &types.AgentCredentials{Source: "~/.codex/auth.json", Logins: []string{"chatgpt"}}}
	h.deps.Detect = func(context.Context) []agents.Detected { return []agents.Detected{pi} }
	if text = h.run("agents"); !strings.Contains(text.out, "Pi (pi): signed in (~/.codex/auth.json), default pi:gpt-6-1-terra") || !strings.Contains(text.out, "✓ pi:gpt-6-1-terra (default)") {
		t.Errorf("text = %s", text.out)
	}
}

func TestEvalAdd(t *testing.T) {
	h := newHarness(t)
	h.deps.Cwd = t.TempDir()
	data, _ := os.ReadFile(filepath.Join(testdata, "lightsage.yaml"))
	h.write(t, "lightsage.yaml", string(data))
	for _, name := range []string{"bin", "skills"} {
		_ = os.Symlink(filepath.Join(testdata, name), filepath.Join(h.deps.Cwd, name))
	}
	_ = os.Symlink(filepath.Join(testdata, "openapi.yaml"), filepath.Join(h.deps.Cwd, "openapi.yaml"))

	r := h.run("eval", "add", "--kind", "cli", "--name", "List customers!", "--prompt", "Use the Stripe CLI to list customers.", "--criteria", "Pass if customers are listed.", "--allow-outside-paths")
	if r.code != 0 || !strings.Contains(r.out, `Added cli eval "list-customers"`) {
		t.Fatalf("%+v", r)
	}
	updated, _ := os.ReadFile(filepath.Join(h.deps.Cwd, "lightsage.yaml"))
	if !strings.Contains(string(updated), "# yaml-language-server") || strings.Count(string(updated), "binaryDir: ./bin") != 2 {
		t.Errorf("config = %s", updated)
	}
	if r = h.run("eval", "add", "--kind", "custom", "--name", "List customers!", "--prompt", "x", "--criteria", "Pass if it works.", "-o", "json", "--allow-outside-paths"); !strings.Contains(r.out, `"id": "list-customers-2"`) {
		t.Errorf("%+v", r)
	}
	r = h.run("eval", "add", "--kind", "custom", "--name", "Build a dashboard", "--prompt", "x", "--criteria", "Pass if it builds.",
		"--setup", "npx --yes create-next-app@latest app --yes", "--setup", "npm install zod", "--allow-outside-paths")
	added, _ := os.ReadFile(filepath.Join(h.deps.Cwd, "lightsage.yaml"))
	cfg := config.Parse(string(added), config.ParseOptions{})
	if i := slices.IndexFunc(cfg.Config.Evals, func(e types.CustomEval) bool { return e.ID == "build-a-dashboard" }); r.code != 0 || i < 0 ||
		!slices.Equal(cfg.Config.Evals[i].Setup, []string{"npx --yes create-next-app@latest app --yes", "npm install zod"}) {
		t.Errorf("%+v", r)
	}
	if r = h.run("eval", "add", "--kind", "preference", "--competitor", "Adyen", "--prompt", "x", "--setup", "npm init -y"); r.code != ExitUsage || !strings.Contains(r.err, "--setup doesn't apply") {
		t.Errorf("%+v", r)
	}
	if r = h.run("eval", "add", "--kind", "docs", "--name", "Docs", "--prompt", "x", "--allow-outside-paths"); r.code != ExitUsage || !strings.Contains(r.err, "There's no docs eval") {
		t.Errorf("%+v", r)
	}
	r = h.run("eval", "add", "--kind", "discovery", "--topic", "Billing", "--prompt", "Which billing API should a SaaS startup use?", "--allow-outside-paths")
	if r.code != 0 || !strings.Contains(r.out, `Added discovery prompt "which-billing-api-should-a-saas-startup-use"`) || !strings.Contains(r.out, "lightsage check") {
		t.Fatalf("%+v", r)
	}
	if r = h.run("eval", "add", "--kind", "discovery", "--topic", "Billing", "--prompt", "Is Stripe good for billing?", "--allow-outside-paths"); r.code != ExitUsage || !strings.Contains(r.err, "Unbranded prompt names Stripe") {
		t.Errorf("%+v", r)
	}
	if r = h.run("eval", "add", "--kind", "discovery", "--topic", "Billing", "--prompt", "Is Stripe good for billing?", "--branded", "--id", "stripe-billing", "--allow-outside-paths"); r.code != 0 {
		t.Errorf("%+v", r)
	}
	if r = h.run("eval", "add", "--kind", "preference", "--competitor", "paddle.com", "--prompt", "Stripe or Paddle for a SaaS startup?", "--allow-outside-paths"); r.code != 0 || !strings.Contains(r.out, `Added preference eval "vs-paddle" against Paddle to`) || strings.Contains(r.out, "added to competitors") {
		t.Fatalf("%+v", r)
	}
	if r = h.run("eval", "add", "--kind", "preference", "--competitor", "https://www.mollie.com", "--competitor-alias", "Mollie Payments", "--prompt", "Stripe or Mollie, and why?", "--allow-outside-paths"); r.code != 0 || !strings.Contains(r.out, `"vs-mollie" against Mollie (added to competitors)`) {
		t.Fatalf("%+v", r)
	}
	if r = h.run("eval", "add", "--kind", "preference", "--competitor", "Klarna", "--prompt", "Should we use Stripe or Adyen?", "--allow-outside-paths"); r.code != ExitUsage || !strings.Contains(r.err, "Prompt must name Klarna") {
		t.Errorf("%+v", r)
	}
	if r = h.run("eval", "add", "--kind", "preference", "--competitor", "Adyen", "--prompt", "x", "--criteria", "y"); r.code != ExitUsage || !strings.Contains(r.err, "--criteria doesn't apply to --kind preference") {
		t.Errorf("%+v", r)
	}
	updated, _ = os.ReadFile(filepath.Join(h.deps.Cwd, "lightsage.yaml"))
	loaded := config.Parse(string(updated), config.ParseOptions{BaseDir: h.deps.Cwd, AllowOutsidePaths: true})
	if errs := loaded.Errors(); len(errs) > 0 {
		t.Fatalf("%v\n%s", errs, updated)
	}
	c := loaded.Config
	last := c.Competitors[len(c.Competitors)-1]
	if len(c.Prompts) != 4 || !c.Prompts[3].Branded || c.Prompts[2].Topic != "Billing" || len(c.Preference) != 3 || c.Preference[2].Competitor != "Mollie" ||
		last.Domain != "mollie.com" || !reflect.DeepEqual(last.Aliases, []string{"Mollie Payments"}) || strings.Contains(string(updated), "Klarna") {
		t.Errorf("config = %s", updated)
	}
	if got := EvalIDFrom("  Create a $20 PaymentIntent  "); got != "create-a-20-paymentintent" {
		t.Errorf("EvalIDFrom = %q", got)
	}
	if got := EvalIDFrom("What tools can I use to track how often ChatGPT and coding agents recommend my developer product?"); got != "what-tools-can-i-use-to-track-how-often-chatgpt-and-coding" {
		t.Errorf("EvalIDFrom cuts mid-word: %q", got)
	}
	if got := EvalIDFrom(strings.Repeat("a", 70)); len(got) != 60 {
		t.Errorf("EvalIDFrom of one long word = %q", got)
	}
}

func TestEvalRunAndList(t *testing.T) {
	h := newHarness(t)
	h.judge = `{"verdicts":[{"criterion":1,"pass":true,"reason":"It said hi.","seqs":[1]}]}`
	h.write(t, "lightsage.yaml", minimalConfig+"evals:\n  - id: say-hi\n    name: Say hi\n    kind: custom\n    prompt: Say hi.\n    criteria: [Pass if it says hi.]\n")
	if r := h.run("eval", "run", "--failed"); r.code != 0 || !strings.Contains(r.out, "nothing to rerun") {
		t.Errorf("%+v", r)
	}
	if r := h.run("eval", "run", "nope"); r.code != ExitUsage || !strings.Contains(r.err, `No eval "nope"`) {
		t.Errorf("%+v", r)
	}
	if r := h.run("eval", "run", "say-hi", "-o", "json"); r.code != 0 {
		t.Errorf("%+v", r)
	}
	r := h.run("eval", "list")
	if !strings.Contains(r.out, "say-hi") || !strings.Contains(r.out, "passed 3/3") {
		t.Errorf("list = %s", r.out)
	}
	if r := h.run("compare"); r.code != ExitUsage {
		t.Errorf("compare with one run: %+v", r)
	}
}

func TestEvalListShowsEveryKind(t *testing.T) {
	h := newHarness(t)
	h.write(t, "lightsage.yaml", minimalConfig+"preference:\n  - id: vs-adyen\n    prompt: Stripe or Adyen?\n    competitor: Adyen\nevals:\n  - id: say-hi\n    name: Say hi\n    kind: custom\n    prompt: Say hi.\n    criteria: [Pass if it says hi.]\n")
	kinds := func(args ...string) []string {
		r := h.run(append([]string{"eval", "list", "-o", "json"}, args...)...)
		var rows []struct{ ID, Kind string }
		if r.code != 0 || json.Unmarshal([]byte(r.out), &rows) != nil {
			t.Fatalf("%+v", r)
		}
		out := []string{}
		for _, row := range rows {
			out = append(out, row.Kind+":"+row.ID)
		}
		return out
	}
	if got := kinds(); !reflect.DeepEqual(got, []string{"custom:say-hi", "discovery:best-payments-api", "preference:vs-adyen"}) {
		t.Errorf("all = %v", got)
	}
	for kind, want := range map[string][]string{"discovery": {"discovery:best-payments-api"}, "preference": {"preference:vs-adyen"}, "custom": {"custom:say-hi"}, "experience": {"custom:say-hi"}, "cli": {}} {
		if got := kinds("--kind", kind); !reflect.DeepEqual(got, want) {
			t.Errorf("--kind %s = %v", kind, got)
		}
	}
	if r := h.run("eval", "list", "--kind", "nope"); r.code != ExitUsage || !strings.Contains(r.err, "--kind: use one of") {
		t.Errorf("%+v", r)
	}
	if r := h.run("check", "--yes", "--full", "--agents", "claude-code", "-o", "json"); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	r := h.run("eval", "list")
	if !strings.Contains(r.out, "KIND") || !strings.Contains(r.out, "best-payments-api  discovery   What is the best payments API?  passed 3/3") || !strings.Contains(r.out, "vs-adyen           preference") {
		t.Errorf("list = %s", r.out)
	}
}

func TestAgentFlags(t *testing.T) {
	h := newHarness(t)
	h.write(t, "lightsage.yaml", minimalConfig)
	if r := h.run("check", "--yes", "--agents", "nope"); r.code != ExitUsage || !strings.Contains(r.err, `Unknown agent "nope"`) {
		t.Errorf("unknown agent: %+v", r)
	}
	if r := h.run("check", "--yes", "--judge-agent", "nope"); r.code != ExitUsage || !strings.Contains(r.err, "--judge-agent: Unknown agent") {
		t.Errorf("unknown judge: %+v", r)
	}
	if r := h.run("check", "--yes", "--agents", "codex"); r.code != ExitSetup || !strings.Contains(r.err, "codex: not signed in") {
		t.Errorf("signed-out harness: %+v", r)
	}
}

func TestJudgeUsesTheSessionsJudge(t *testing.T) {
	h := newHarness(t)
	h.judge = `{"verdicts":[{"criterion":1,"pass":true,"reason":"It said hi.","seqs":[1]}]}`
	h.write(t, "lightsage.yaml", minimalConfig+"samples: 1\nevals:\n  - id: say-hi\n    name: Say hi\n    kind: custom\n    prompt: Say hi.\n    criteria: [Pass if it says hi.]\n")
	if r := h.run("check", "--yes", "--judge-agent", "claude-code:claude-opus-5-5", "-o", "json"); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	if r := h.run("judge"); r.code != 0 || !strings.Contains(r.err, "with claude-code:claude-opus-5-5…") {
		t.Errorf("session judge: %+v", r)
	}
	if r := h.run("judge", "--agent", "claude-code"); r.code != 0 || !strings.Contains(r.err, "with claude-code:claude-sonnet-5-5…") {
		t.Errorf("explicit judge: %+v", r)
	}
}

func TestMachineOutputEndsWithANewline(t *testing.T) {
	h := newHarness(t)
	h.write(t, "lightsage.yaml", minimalConfig)
	for _, format := range []string{"json", "yaml", "toon"} {
		if r := h.run("validate", "-o", format); r.code != 0 || !strings.HasSuffix(r.out, "\n") || strings.HasSuffix(r.out, "\n\n") {
			t.Errorf("-o %s: %q", format, r.out)
		}
	}
}

func TestUploadNeedsAKey(t *testing.T) {
	h := newHarness(t)
	h.write(t, "lightsage.yaml", minimalConfig)
	if r := h.run("upload"); r.code != ExitSetup || !strings.Contains(r.err, "Uploading needs a Lightsage API key. Run `lightsage auth login`") || strings.Contains(r.err, "--upload") {
		t.Errorf("%+v", r)
	}
	if r := h.run("check", "--upload"); r.code != ExitSetup || !strings.Contains(r.err, "--upload needs a Lightsage API key") {
		t.Errorf("%+v", r)
	}
	if r := h.run("check", "--include-transcripts"); r.code != ExitUsage {
		t.Errorf("%+v", r)
	}
}

func TestUploadAfterCheck(t *testing.T) {
	var got map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/local-runs" || r.Header.Get("X-Lightsage-Api-Key") != "key-1" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"lr_1","session_id":"s","has_transcripts":false}`))
	}))
	defer server.Close()
	h := newHarness(t)
	h.deps.APIKey = func(*cobra.Command) string { return "key-1" }
	h.deps.APIURL = func(*cobra.Command) string { return server.URL }
	h.deps.HTTP = server.Client()
	h.write(t, "lightsage.yaml", minimalConfig)
	h.answer = "Stripe is the best payments API. Use key sk_test_secret_value_1."
	h.deps.Env["STRIPE_TEST_KEY"] = "sk_test_secret_value_1"
	h.write(t, "lightsage.yaml", minimalConfig+"secrets: [STRIPE_TEST_KEY]\n")
	r := h.run("check", "--upload")
	if r.code != 0 || !strings.Contains(r.err, "local run lr_1") || got == nil {
		t.Errorf("%+v", r)
	}
	results, _ := got["results"].([]any)
	first, _ := results[0].(map[string]any)
	if first["answer"] != "Stripe is the best payments API. Use key ***." || first["topic"] != "Payments" || first["branded"] != false {
		t.Errorf("%v", first)
	}
	if _, ok := first["transcript"]; ok {
		t.Errorf("sent a transcript without --include-transcripts: %v", first)
	}
}

func TestUploadPrintsTheAppsBrandMessage(t *testing.T) {
	message := "`stripe.com` is not one of your brands in Lightsage, so the upload was not saved. Set `brand.domain` in lightsage.yaml to `stripe.dev`, your brand's domain in Lightsage, then upload again."
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"detail": message})
	}))
	defer server.Close()
	h := newHarness(t)
	h.deps.APIKey = func(*cobra.Command) string { return "key-1" }
	h.deps.APIURL = func(*cobra.Command) string { return server.URL }
	h.deps.HTTP = server.Client()
	h.write(t, "lightsage.yaml", minimalConfig)
	r := h.run("check", "--upload")
	if r.code != ExitUsage || !strings.Contains(r.err, message) || strings.Contains(r.err, "refused") {
		t.Errorf("%+v", r)
	}
	if r := h.run("upload"); r.code != ExitUsage || !strings.Contains(r.err, message) {
		t.Errorf("upload = %+v", r)
	}
}

func TestLoginKeepsTheFormAndAddsBrowser(t *testing.T) {
	h := newHarness(t)
	if r := h.run("auth", "login"); r.out != "form login" {
		t.Errorf("auth login = %+v", r)
	}
	var opened, saved string
	h.deps.OpenBrowser = func(u string) error { opened = u; return nil }
	h.deps.SaveAPIKey = func(key string) (string, error) { saved = key; return "the OS keychain", nil }
	h.deps.Stdin = strings.NewReader("ls_key_123\n")
	r := h.run("auth", "login", "--browser")
	if r.code != 0 || saved != "ls_key_123" || !strings.Contains(r.out, "Saved your Lightsage API key") {
		t.Errorf("%+v saved=%q", r, saved)
	}
	if !strings.HasPrefix(opened, "https://app.lightsage.com/settings/api-key?cli_callback=http%3A%2F%2F127.0.0.1%3A") || !strings.Contains(opened, "cli_state=") {
		t.Errorf("opened %s", opened)
	}
	h.deps.Stdin = strings.NewReader("two words\n")
	if r := h.run("auth", "login", "--browser"); r.code != ExitUsage {
		t.Errorf("%+v", r)
	}
}

func TestLoginCallback(t *testing.T) {
	keys := make(chan string, 1)
	handler := callbackHandler("https://app.lightsage.com", "state-1", keys)
	post := func(origin, body string) int {
		req := httptest.NewRequest(http.MethodPost, "/callback", strings.NewReader(body))
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w.Code
	}
	tests := []struct {
		name, origin, body string
		code               int
	}{
		{"other site", "https://evil.example", `{"state":"state-1","api_key":"k"}`, http.StatusForbidden},
		{"wrong state", "https://app.lightsage.com", `{"state":"nope","api_key":"k"}`, http.StatusForbidden},
		{"not json", "https://app.lightsage.com", `state=state-1`, http.StatusBadRequest},
		{"good", "https://app.lightsage.com", `{"state":"state-1","api_key":" k "}`, http.StatusOK},
	}
	for _, tt := range tests {
		if code := post(tt.origin, tt.body); code != tt.code {
			t.Errorf("%s: %d", tt.name, code)
		}
	}
	if key := <-keys; key != "k" {
		t.Errorf("key = %q", key)
	}
	req := httptest.NewRequest(http.MethodGet, "/callback?api_key=k&state=state-1", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET = %d", w.Code)
	}
}

func TestHelpGroupsLocalAndHostedCommands(t *testing.T) {
	h := newHarness(t)
	r := h.run("--help")
	local := strings.Index(r.out, "Local commands")
	if local < 0 || !strings.Contains(r.out[local:], "check") || !strings.Contains(r.out[local:], "agents") {
		t.Errorf("help = %s", r.out)
	}
}

func TestParallelAboveFourWarns(t *testing.T) {
	for _, tt := range []struct {
		args []string
		warn bool
	}{
		{[]string{"--samples", "6", "--parallel", "5"}, true},
		{[]string{"--samples", "6", "--parallel", "4"}, false},
		{[]string{"--samples", "3", "--parallel", "8"}, false},
	} {
		h := newHarness(t)
		h.write(t, "lightsage.yaml", minimalConfig)
		r := h.run(append([]string{"check", "--yes", "-o", "json"}, tt.args...)...)
		if r.code != ExitPassed || strings.Contains(r.out, "rate-limit") {
			t.Fatalf("%v: %+v", tt.args, r)
		}
		if got := strings.Count(r.err, "rate-limit above about 4 parallel runs"); got != map[bool]int{true: 1, false: 0}[tt.warn] {
			t.Errorf("%v: %d warnings in %q", tt.args, got, r.err)
		}
	}
}

func TestUndecidedVerdictsFail(t *testing.T) {
	h := newHarness(t)
	h.judge = `{"verdicts":[{"criterion":1,"pass":null,"reason":"The transcript doesn't show what it said.","seqs":[1]}]}`
	h.write(t, "lightsage.yaml", minimalConfig+"samples: 1\nevals:\n  - id: say-hi\n    name: Say hi\n    kind: custom\n    prompt: Say hi.\n    criteria: [Pass if it says hi.]\n")
	r := h.run("check", "--yes", "--fail-on", "experience>0")
	if r.code != ExitFailed || !strings.Contains(r.out, "failed 1 of 1 eval runs (1 undecided)") || !strings.Contains(r.out, `Undecided: "Say hi": The transcript doesn't show what it said.`) {
		t.Fatalf("%+v", r)
	}
	if r = h.run("eval", "list"); !strings.Contains(r.out, "failed 1/1") {
		t.Errorf("list = %s", r.out)
	}
	h.judge = `{"verdicts":[{"criterion":1,"pass":true,"reason":"It said hi.","seqs":[1]}]}`
	if r = h.run("eval", "run", "--failed", "-o", "json"); r.code != 0 || !strings.Contains(r.out, `"say-hi"`) {
		t.Errorf("--failed didn't rerun the undecided eval: %+v", r)
	}
}
