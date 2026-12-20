package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

var example = filepath.Join("..", "testdata", "lightsage.yaml")

func exampleText(t *testing.T) string {
	data, err := os.ReadFile(example)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

const base = `
brand: { name: Stripe, domain: stripe.com, aliases: [Stripe.js] }
competitors: [Adyen, Square]
`

func errorsOf(yaml string) []types.ConfigIssue {
	return Parse(base+yaml, ParseOptions{}).Errors()
}

func paths(issues []types.ConfigIssue) []string {
	out := []string{}
	for _, i := range issues {
		out = append(out, i.Path)
	}
	return out
}

func TestLoadExample(t *testing.T) {
	l, err := Load(example, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Issues) != 0 {
		t.Fatal(l.Issues)
	}
	c := l.Config
	if c.Competitors[0].Name != "Adyen" || len(c.Competitors[0].Aliases) != 0 || c.Prompts[0].Branded {
		t.Fatal(c.Competitors[0], c.Prompts[0])
	}
	if c.Evals[2].Kind != types.KindMCP || c.Evals[2].MCP.Name != "stripe" || !slices.Equal(c.Evals[2].MCP.Env, []string{"STRIPE_TEST_KEY"}) {
		t.Fatal(c.Evals[2])
	}
	if c.Samples != 3 || c.Parallel != 2 {
		t.Fatal(c.Samples, c.Parallel)
	}
}

func TestOutsidePaths(t *testing.T) {
	outside := strings.Replace(exampleText(t), "./bin", "../../", 1)
	l := Parse(outside, ParseOptions{BaseDir: filepath.Dir(example)})
	found := false
	for _, i := range l.Issues {
		if i.Path == "evals.0.cli.binaryDir" && strings.Contains(i.Message, "../../ is outside the config's folder") {
			found = true
		}
	}
	if !found {
		t.Fatal(l.Issues)
	}
	if issues := Parse(outside, ParseOptions{BaseDir: filepath.Dir(example), AllowOutsidePaths: true}).Issues; len(issues) != 0 {
		t.Fatal(issues)
	}
}

func TestOutsideViaSymlink(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Skip(err)
	}
	if IsInsideDir(dir, "link") || !IsInsideDir(dir, "missing/file") {
		t.Fatal("symlink escape")
	}
	if _, err := ResolvePath(dir, "link", false); err == nil {
		t.Fatal("expected outside error")
	}
}

func TestMissingLocalPath(t *testing.T) {
	l := Parse(strings.Replace(exampleText(t), "./bin", "./missing", 1), ParseOptions{BaseDir: filepath.Dir(example)})
	if !slices.ContainsFunc(l.Issues, func(i types.ConfigIssue) bool {
		return i.Path == "evals.0.cli.binaryDir" && i.Message == "./missing doesn't exist"
	}) {
		t.Fatal(l.Issues)
	}
}

func TestSchema(t *testing.T) {
	l := Parse("brand: [unclosed", ParseOptions{})
	if l.Config != nil || l.Issues[0].Severity != "error" {
		t.Fatal(l)
	}
	issues := Parse(base+"agnets: []\nagents: [claude:sonnet]\n", ParseOptions{}).Issues
	got := paths(issues)
	if !slices.Contains(got, "") || !slices.Contains(got, "agents.0") {
		t.Fatal(issues)
	}
	if Parse(base+"evals: [{id: a, name: A, prompt: p, kind: grpc, criteria: [x]}]", ParseOptions{}).Config != nil {
		t.Fatal("unknown kind accepted")
	}
}

func TestUnbrandedPrompts(t *testing.T) {
	yaml := `prompts:
  - { id: a, text: "Is Stripe good?", topic: t }
  - { id: b, text: "How do I load stripe.js?", topic: t }
  - { id: c, text: Compare payment APIs listed on stripe.com, topic: t }
  - { id: d, text: "Is Stripe good?", topic: t, branded: true }
  - { id: e, text: Best payments API with stripes of colour, topic: t }
`
	if got := paths(errorsOf(yaml)); !slices.Equal(got, []string{"prompts.0.text", "prompts.1.text", "prompts.2.text"}) {
		t.Fatal(got)
	}
}

func TestPreferenceEvals(t *testing.T) {
	yaml := `preference:
  - { id: a, prompt: "Stripe or Adyen?", competitor: adyen }
  - { id: b, prompt: "Stripe or Paddle?", competitor: Paddle }
  - { id: c, prompt: "Stripe, Adyen or Square?", competitor: Adyen }
  - { id: d, prompt: "Adyen or Square?", competitor: Square }
`
	got := []string{}
	for _, i := range errorsOf(yaml) {
		got = append(got, i.Path+": "+i.Message)
	}
	want := []string{
		`preference.1.competitor: "Paddle" isn't in competitors`,
		"preference.2.prompt: Prompt must name one competitor, but also names Square",
		"preference.3.prompt: Prompt must name Stripe",
		"preference.3.prompt: Prompt must name one competitor, but also names Adyen",
	}
	if !slices.Equal(got, want) {
		t.Fatal(got)
	}
}

func TestUniqueIDs(t *testing.T) {
	yaml := `prompts: [{ id: same, text: "Best payments API?", topic: t }]
evals: [{ id: same, name: A, prompt: p, kind: custom, criteria: [x] }]
`
	got := errorsOf(yaml)
	if len(got) != 1 || got[0] != (types.ConfigIssue{Severity: "error", Path: "evals.0.id", Message: `Duplicate id "same" (first used at prompts.0)`}) {
		t.Fatal(got)
	}
}

func TestSecretsAreNames(t *testing.T) {
	if got := paths(errorsOf("secrets: [STRIPE_TEST_KEY, sk_test_123]\n")); !slices.Equal(got, []string{"secrets.1"}) {
		t.Fatal(got)
	}
}

func TestKindInputs(t *testing.T) {
	yaml := `secrets: [STRIPE_TEST_KEY]
evals:
  - { id: a, name: A, prompt: p, kind: cli, criteria: [x], cli: { install: brew install stripe, tarball: ./x.tgz } }
  - { id: b, name: B, prompt: p, kind: api, criteria: [x], api: { openapi: ./o.yaml, baseUrl: api.stripe.com, keyEnv: OTHER_KEY } }
  - { id: c, name: C, prompt: p, kind: mcp, criteria: [x], mcp: { name: s, url: "https://mcp.stripe.com" } }
  - { id: d, name: D, prompt: p, kind: sdk, criteria: [x], sdk: { ecosystem: npm } }
  - { id: e, name: E, prompt: p, kind: docs, criteria: [x], docs: {} }
  - { id: f, name: F, prompt: p, kind: custom, rules: [{ type: no_blocking_prompt }] }
  - { id: g, name: G, prompt: p, kind: cli, cli: { install: x } }
  - { id: h, name: H, prompt: p, kind: cli, rules: [{ type: command_ran, pattern: "(" }], cli: { install: x } }
  - { id: i, name: I, prompt: p, kind: mcp, criteria: [x], mcp: { name: s, url: "https://mcp.stripe.com", tokenEnv: STRIPE_TEST_KEY } }
`
	want := []string{"evals.0.cli", "evals.1.api.baseUrl", "evals.1.api.keyEnv", "evals.2.mcp.tokenEnv", "evals.3.sdk", "evals.4.docs", "evals.5.criteria", "evals.6", "evals.7.rules.0.pattern"}
	if got := paths(errorsOf(yaml)); !slices.Equal(got, want) {
		t.Fatal(got)
	}
}

func TestEvalSetup(t *testing.T) {
	l := Parse(base+`evals:
  - { id: a, name: A, prompt: p, kind: custom, criteria: [x], setup: ["npx create-next-app@latest . --yes", "npm install zod"] }
  - { id: b, name: B, prompt: p, kind: sdk, criteria: [x], sdk: { ecosystem: npm, package: stripe }, setup: [npm init -y] }
`, ParseOptions{})
	if errs := l.Errors(); len(errs) != 0 {
		t.Fatal(errs)
	}
	if got := l.Config.Evals[0].Setup; !slices.Equal(got, []string{"npx create-next-app@latest . --yes", "npm install zod"}) {
		t.Fatal(got)
	}
	if got := l.Config.Evals[1].Setup; !slices.Equal(got, []string{"npm init -y"}) {
		t.Fatal(got)
	}
	bad := `evals:
  - { id: a, name: A, prompt: p, kind: custom, criteria: [x], setup: ["  "] }
  - { id: b, name: B, prompt: p, kind: custom, criteria: [x], setup: npm init -y }
`
	if got := paths(errorsOf(bad)); !slices.Equal(got, []string{"evals.0.setup.0", "evals.1.setup"}) {
		t.Fatal(got)
	}
}

func TestUnknownModelWarns(t *testing.T) {
	issues := Parse(base+"agents: [codex:gpt-9]\nprompts: [{ id: a, text: x, topic: t }]\n", ParseOptions{}).Issues
	if len(issues) != 1 || issues[0].Severity != "warning" || issues[0].Path != "agents.0" {
		t.Fatal(issues)
	}
}

func TestFailOn(t *testing.T) {
	if got := paths(errorsOf("failOn: [experience>0, discovery>20%, nonsense]\nprompts: [{ id: a, text: x, topic: t }]\n")); !slices.Equal(got, []string{"failOn.2"}) {
		t.Fatal(got)
	}
	th, err := ParseThresholds([]string{"experience>0,discovery>20%"})
	if err != nil {
		t.Fatal(err)
	}
	scores := map[types.RunKind]types.ScoreCount{types.Experience: {Misses: 1, Total: 4}, types.Discovery: {Misses: 2, Total: 10}}
	if got := Failed(th, scores); len(got) != 1 || !strings.HasPrefix(got[0], "experience") {
		t.Fatal(got)
	}
	scores[types.Discovery] = types.ScoreCount{Misses: 3, Total: 10}
	if got := Failed(th, scores); len(got) != 2 {
		t.Fatal(got)
	}
	if got := Failed(th, scores); got[1] != "experience: 1 miss (limit 0)" {
		t.Fatal(got)
	}
	scores[types.Experience] = types.ScoreCount{Misses: 3, Total: 4}
	if got := Failed(th, scores); got[1] != "experience: 3 misses (limit 0)" {
		t.Fatal(got)
	}
}

func TestPublishedSchemaMatchesKeys(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "schema", "lightsage.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	keys := []string{}
	for k := range schema.Properties {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	want := append([]string{}, topKeys...)
	sort.Strings(want)
	if !slices.Equal(keys, want) {
		t.Fatal(keys, want)
	}
}

func TestMatcher(t *testing.T) {
	m := NewMatcher([]string{"Stripe", "Stripe.js"})
	if !m.Test("use stripe.js now") || m.Test("stripes") || m.First("a Stripe b Stripe") != 2 || m.Last("a Stripe b Stripe") != 11 {
		t.Fatal("matcher")
	}
	if DomainStem("https://www.stripe.com/docs") != "stripe" {
		t.Fatal(DomainStem("https://www.stripe.com/docs"))
	}
}

func TestValidateRejectsPlaceholders(t *testing.T) {
	text := `version: 1
brand: {name: Acme, domain: acme.dev}
competitors:
  - {name: Rival, domain: todo-a.example.com}
evals:
  - id: build-a-todo-app
    name: Build a todo app
    kind: cli
    prompt: Build a todo app with the Acme CLI.
    criteria: [Pass if TODO]
    cli: {install: "TODO: command that installs your CLI"}
`
	got := map[string]string{}
	for _, i := range Parse(text, ParseOptions{}).Errors() {
		got[i.Path] = i.Message
	}
	want := map[string]string{
		"competitors.0.domain": `Replace the placeholder "todo-a.example.com" with a real value`,
		"evals.0.criteria.0":   `Replace the placeholder "Pass if TODO" with a real value`,
		"evals.0.cli.install":  `Replace the placeholder "TODO: command that installs your CLI" with a real value`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%#v", got)
	}
}

func TestPageReadURLIsPlainText(t *testing.T) {
	yaml := `evals:
  - id: a
    name: A
    prompt: p
    kind: custom
    criteria: [x]
    rules:
      - { type: page_read, url: docs.example.com/api }
      - { type: page_read, url: "https://example.com/docs?page=2" }
      - { type: page_read, url: "/docs\\.example\\.com|example\\.com/i" }
      - { type: page_read, url: "docs.example.com/*" }
      - { type: page_read, url: "/stripe/i" }
`
	want := []string{"evals.0.rules.2.url", "evals.0.rules.3.url", "evals.0.rules.4.url"}
	if got := paths(errorsOf(yaml)); !slices.Equal(got, want) {
		t.Fatal(got)
	}
}
