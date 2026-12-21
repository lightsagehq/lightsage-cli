package run

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lightsagehq/lightsage-cli/internal/local/agents"
	"github.com/lightsagehq/lightsage-cli/internal/local/testutil"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

const (
	claude types.AgentID = "claude-code:claude-sonnet-5-5"
	codex  types.AgentID = "codex:gpt-6-1-terra"
)

var testdata, _ = filepath.Abs("../testdata")

func TestExpandRuns(t *testing.T) {
	cfg := testutil.Config()
	runs := ExpandRuns(cfg, ExpandOptions{Agents: []types.AgentID{claude, codex}, Samples: 2})
	if len(runs) != (1+1+4)*2*2 {
		t.Fatalf("got %d runs", len(runs))
	}
	first := []string{}
	for _, r := range runs[:4] {
		first = append(first, r.ID)
	}
	want := []string{
		"discovery.best-payments-api.claude-code_claude-sonnet-5-5.0",
		"discovery.best-payments-api.claude-code_claude-sonnet-5-5.1",
		"discovery.best-payments-api.codex_gpt-6-1-terra.0",
		"discovery.best-payments-api.codex_gpt-6-1-terra.1",
	}
	if !reflect.DeepEqual(first, want) {
		t.Errorf("first runs = %v", first)
	}
	if r := runs[4]; r.Kind != types.Preference || r.ItemID != "stripe-vs-adyen" || r.Prompt != "Stripe or Adyen?" {
		t.Errorf("runs[4] = %+v", r)
	}
	if r := runs[len(runs)-1]; r.ItemID != "payments-skill" || r.EvalKind != types.KindSkill || r.Agent != codex || r.Sample != 1 {
		t.Errorf("last = %+v", r)
	}
	seen := map[string]bool{}
	for _, r := range runs {
		seen[r.ID] = true
	}
	if len(seen) != len(runs) {
		t.Error("run ids aren't unique")
	}
}

func TestExpandFilters(t *testing.T) {
	cfg := testutil.Config()
	itemIDs := func(runs []types.Run, sample bool) []string {
		out := []string{}
		for _, r := range runs {
			if sample {
				out = append(out, r.ItemID+"."+strconv.Itoa(r.Sample))
			} else {
				out = append(out, r.ItemID)
			}
		}
		return out
	}
	tests := []struct {
		name   string
		opts   ExpandOptions
		sample bool
		want   []string
	}{
		{"experience", ExpandOptions{Agents: []types.AgentID{claude}, Samples: 1, Kinds: []types.RunKind{types.Experience}}, false, []string{"create-payment-intent", "list-charges-api", "refund-a-payment", "payments-skill"}},
		{"mcp", ExpandOptions{Agents: []types.AgentID{claude}, Samples: 3, Kinds: []types.RunKind{types.Experience}, EvalKinds: []types.EvalKind{types.KindMCP}}, true, []string{"refund-a-payment.0", "refund-a-payment.1", "refund-a-payment.2"}},
		{"ids", ExpandOptions{Agents: []types.AgentID{claude}, Samples: 1, Kinds: []types.RunKind{types.Experience}, IDs: []string{"payments-skill", "best-payments-api"}}, false, []string{"payments-skill"}},
		{"docs", ExpandOptions{Agents: []types.AgentID{claude}, Samples: 1, EvalKinds: []types.EvalKind{types.KindDocs}}, false, []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := itemIDs(ExpandRuns(cfg, tt.opts), tt.sample); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
	if got := UnknownIDs(cfg, []string{"payments-skill", "nope"}); !reflect.DeepEqual(got, []string{"nope"}) {
		t.Errorf("UnknownIDs = %v", got)
	}
}

func TestPoolLimitAndOrder(t *testing.T) {
	var mu = make(chan struct{}, 1)
	running, peak := 0, 0
	out, err := Pool(context.Background(), []int{30, 5, 20, 1, 10}, 2, func(ms, i int) (int, error) {
		mu <- struct{}{}
		running++
		peak = max(peak, running)
		<-mu
		time.Sleep(time.Duration(ms) * time.Millisecond)
		mu <- struct{}{}
		running--
		<-mu
		return i, nil
	})
	if err != nil || !reflect.DeepEqual(out, []int{0, 1, 2, 3, 4}) || peak != 2 {
		t.Errorf("out=%v err=%v peak=%d", out, err, peak)
	}
}

func TestPoolStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := []int{}
	out, _ := Pool(ctx, []int{1, 2, 3, 4}, 1, func(n, _ int) (int, error) {
		started = append(started, n)
		if n == 2 {
			cancel()
		}
		return n, nil
	})
	if !reflect.DeepEqual(started, []int{1, 2}) || !reflect.DeepEqual(out, []int{1, 2}) {
		t.Errorf("started=%v out=%v", started, out)
	}
}

func TestPoolReturnsFirstError(t *testing.T) {
	finished := make(chan int, 4)
	secondStarted := make(chan struct{})
	_, err := Pool(context.Background(), []int{1, 2, 3, 4}, 2, func(n, _ int) (int, error) {
		if n == 1 {
			<-secondStarted
			return 0, errors.New("boom")
		}
		if n == 2 {
			close(secondStarted)
		}
		time.Sleep(5 * time.Millisecond)
		finished <- n
		return n, nil
	})
	close(finished)
	got := []int{}
	for n := range finished {
		got = append(got, n)
	}
	if err == nil || err.Error() != "boom" || !reflect.DeepEqual(got, []int{2}) {
		t.Errorf("err=%v finished=%v", err, got)
	}
}

func TestSelectAgents(t *testing.T) {
	driver := testutil.ReplayDriver(func(string) string { return "" })
	detected := []agents.Detected{testutil.Detected(driver)}

	sel, err := SelectAgents([]string{string(claude), string(codex)}, nil, detected)
	if err != nil || len(sel.Agents) != 1 || sel.Agents[0].ID != claude {
		t.Fatalf("sel=%+v err=%v", sel, err)
	}
	if len(sel.Skipped) != 1 || sel.Skipped[0].ID != string(codex) || !strings.Contains(sel.Skipped[0].Reason, "codex login") {
		t.Errorf("skipped = %+v", sel.Skipped)
	}
	opus, _ := SelectAgents([]string{"claude-code:claude-opus-5-5"}, []types.AgentID{claude}, detected)
	if opus.Agents[0].Model != "claude-opus-5-5" {
		t.Errorf("model = %s", opus.Agents[0].Model)
	}
	all, _ := SelectAgents(nil, nil, detected)
	if len(all.Agents) != 1 || all.Agents[0].ID != claude {
		t.Errorf("default = %+v", all.Agents)
	}
	pi := agents.Detected{Harness: types.Pi, Driver: agents.Drivers[types.Pi], Credentials: &types.AgentCredentials{Logins: []string{"chatgpt"}}}
	if chatgpt, _ := SelectAgents(nil, nil, []agents.Detected{pi}); len(chatgpt.Agents) != 1 || chatgpt.Agents[0].ID != "pi:gpt-6-1-terra" {
		t.Errorf("Pi on a ChatGPT login = %+v", chatgpt.Agents)
	}

	_, err = SelectAgents(nil, []types.AgentID{codex}, nil)
	if err == nil || !strings.Contains(err.Error(), "codex login") {
		t.Errorf("err = %v", err)
	}
	_, err = SelectAgents(nil, nil, nil)
	var selErr *AgentSelectionError
	if !errors.As(err, &selErr) || !strings.Contains(err.Error(), "CLAUDE_CODE_OAUTH_TOKEN") {
		t.Errorf("err = %v", err)
	}
	if _, err := SelectAgents([]string{"nope"}, nil, detected); !errors.As(err, &selErr) || !selErr.Unknown || !strings.Contains(err.Error(), "Unknown agent") {
		t.Errorf("err = %v", err)
	}
	bare, err := SelectAgents([]string{"claude-code", string(claude), "codex"}, nil, detected)
	if err != nil || len(bare.Agents) != 1 || bare.Agents[0].ID != claude || bare.Agents[0].Model != "claude-sonnet-5-5" {
		t.Fatalf("bare = %+v, %v", bare, err)
	}
	if len(bare.Skipped) != 1 || bare.Skipped[0].ID != "codex" || !strings.Contains(bare.Skipped[0].Reason, "codex login") {
		t.Errorf("skipped = %+v", bare.Skipped)
	}
	if piBare, _ := SelectAgents([]string{"pi"}, nil, []agents.Detected{pi}); len(piBare.Agents) != 1 || piBare.Agents[0].ID != "pi:gpt-6-1-terra" {
		t.Errorf("bare pi = %+v", piBare.Agents)
	}
}

func TestSelectAgentsChecksTheLoginCanRunTheModel(t *testing.T) {
	driver := testutil.ReplayDriver(func(string) string { return "" })
	driver.Supports = func(model string, _ *types.AgentCredentials) error {
		if model != "claude-sonnet-5-5" {
			return errors.New("this login can't run " + model)
		}
		return nil
	}
	sel, err := SelectAgents([]string{string(claude), "claude-code:claude-opus-5-5"}, nil, []agents.Detected{testutil.Detected(driver)})
	if err != nil || len(sel.Agents) != 1 || len(sel.Skipped) != 1 || sel.Skipped[0].Reason != "this login can't run claude-opus-5-5" {
		t.Errorf("sel=%+v err=%v", sel, err)
	}
}

func TestPickJudge(t *testing.T) {
	driver := testutil.ReplayDriver(func(string) string { return "" })
	detected := []agents.Detected{testutil.Detected(driver)}
	sel, _ := SelectAgents([]string{string(claude)}, nil, detected)
	if j, _ := PickJudge("", sel.Agents, detected); j.ID != claude {
		t.Errorf("judge = %s", j.ID)
	}
	if j, _ := PickJudge("claude-code:claude-opus-5-5", sel.Agents, detected); j.ID != "claude-code:claude-opus-5-5" {
		t.Errorf("judge = %s", j.ID)
	}
	if _, err := PickJudge(string(codex), sel.Agents, detected); err == nil || !strings.Contains(err.Error(), "not signed in") {
		t.Errorf("err = %v", err)
	}
}

func setupCtx(baseDir string) SetupContext {
	return SetupContext{
		Config: testutil.Config(), BaseDir: baseDir, Driver: testutil.ReplayDriver(func(string) string { return "" }),
		Env: map[string]string{"STRIPE_TEST_KEY": "sk_test_1", "OTHER": "x"},
	}
}

func runFor(itemID string) types.Run {
	return ExpandRuns(testutil.Config(), ExpandOptions{Agents: []types.AgentID{claude}, Samples: 1, IDs: []string{itemID}})[0]
}

func paths(files []types.BoxFile) []string {
	out := []string{}
	for _, f := range files {
		out = append(out, f.Path)
	}
	return out
}

func TestSetup(t *testing.T) {
	c := setupCtx(testdata)
	s, err := Setup(runFor("best-payments-api"), c)
	if err != nil || len(s.Mounts)+len(s.Files)+len(s.Steps)+len(s.Notes) != 0 || !reflect.DeepEqual(s.Env, map[string]string{"STRIPE_TEST_KEY": "sk_test_1"}) {
		t.Errorf("discovery setup = %+v, %v", s, err)
	}

	s, _ = Setup(runFor("create-payment-intent"), c)
	if !reflect.DeepEqual(s.Mounts, []types.Mount{{HostPath: filepath.Join(testdata, "bin"), BoxPath: "/opt/lightsage/inputs/bin", ReadOnly: true}}) {
		t.Errorf("mounts = %+v", s.Mounts)
	}
	if !reflect.DeepEqual(s.Steps, []SetupStep{{"CLI install", "lightsage-install-bin /opt/lightsage/inputs/bin"}}) {
		t.Errorf("steps = %+v", s.Steps)
	}

	s, _ = Setup(runFor("list-charges-api"), c)
	if !reflect.DeepEqual(paths(s.Files), []string{"/workspace/openapi.yaml"}) {
		t.Errorf("files = %v", paths(s.Files))
	}
	want := "List charges.\n\nThe API's OpenAPI spec is in ./openapi.yaml.\nThe API's base URL is https://api.stripe.com/v2.\nA test API key is in the STRIPE_TEST_KEY environment variable."
	if got := PromptWithNotes("List charges.", s.Notes); got != want {
		t.Errorf("prompt = %q", got)
	}

	s, _ = Setup(runFor("refund-a-payment"), c)
	if len(s.Files) != 1 || s.Files[0].Path != "/home/node/.lightsage/mcp.json" || !s.Files[0].Secret || !strings.Contains(string(s.Files[0].Data), `"Command":"npx"`) {
		t.Errorf("mcp files = %+v", s.Files)
	}
	if !reflect.DeepEqual(s.MCPServers, []string{"stripe"}) {
		t.Errorf("mcp servers = %v", s.MCPServers)
	}
	s, _ = Setup(runFor("payments-skill"), c)
	if !reflect.DeepEqual(paths(s.Files), []string{"/home/node/.claude/skills/stripe-payments/SKILL.md"}) {
		t.Errorf("skill files = %v", paths(s.Files))
	}
}

func TestSetupRunsTheEvalsOwnCommandsFirst(t *testing.T) {
	c := setupCtx(testdata)
	i := slices.IndexFunc(c.Config.Evals, func(e types.CustomEval) bool { return e.ID == "create-payment-intent" })
	c.Config.Evals[i].Setup = []string{"npx create-next-app@latest . --yes", "npm install zod"}
	s, err := Setup(runFor("create-payment-intent"), c)
	first := []SetupStep{{"Setup", "npx create-next-app@latest . --yes"}, {"Setup", "npm install zod"}}
	then := []SetupStep{{"CLI install", "lightsage-install-bin /opt/lightsage/inputs/bin"}}
	if err != nil || !reflect.DeepEqual(s.First, first) || !reflect.DeepEqual(s.Steps, then) {
		t.Errorf("first = %+v, steps = %+v, %v", s.First, s.Steps, err)
	}
}

func TestSetupRefusesOutsidePaths(t *testing.T) {
	dir := t.TempDir()
	if err := os.Symlink(filepath.Join(testdata, "skills"), filepath.Join(dir, "skills")); err != nil {
		t.Fatal(err)
	}
	c := setupCtx(dir)
	if _, err := Setup(runFor("payments-skill"), c); err == nil || !strings.Contains(err.Error(), "outside the config's folder") || !strings.Contains(err.Error(), "--allow-outside-paths") {
		t.Errorf("err = %v", err)
	}
	abs := setupCtx(dir)
	abs.Config.Evals[1].API.OpenAPI = filepath.Join(testdata, "openapi.yaml")
	if _, err := Setup(runFor("list-charges-api"), abs); err == nil || !strings.Contains(err.Error(), "outside the config's folder") {
		t.Errorf("err = %v", err)
	}
	c.AllowOutsidePaths = true
	s, err := Setup(runFor("payments-skill"), c)
	if err != nil || !reflect.DeepEqual(paths(s.Files), []string{"/home/node/.claude/skills/stripe-payments/SKILL.md"}) {
		t.Errorf("allowed = %v, %v", s, err)
	}
}

func echoDriver() *agents.Driver {
	return testutil.ReplayDriver(func(prompt string) string {
		return `{"type":"result","subtype":"success","result":` + strconv.Quote(prompt) + "}\n"
	})
}

func baseInput(r *testutil.FakeRunner) AgentRunInput {
	d := echoDriver()
	return AgentRunInput{Tracker: NewBoxTracker(r), Image: "img", Driver: d, Credentials: testutil.FakeCredentials(), Model: "claude-sonnet-5-5", Prompt: "hi", WebSearch: true, Timeout: 60}
}

func TestRunAgentInBox(t *testing.T) {
	r := &testutil.FakeRunner{Handler: func(cmd string, _ *testutil.FakeBox) (types.RunOutput, bool) {
		if strings.Contains(cmd, "git diff") {
			return types.RunOutput{Text: "diff --git a/x b/x\n"}, true
		}
		return types.RunOutput{}, false
	}}
	in := baseInput(r)
	in.Diff = true
	in.Collect = []string{"/workspace/missing"}
	out, err := RunAgentInBox(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	box := r.Boxes[0]
	if !reflect.DeepEqual(box.Spec.Env, map[string]string{"FAKE_AGENT_TOKEN": "fake-token"}) {
		t.Errorf("env = %v", box.Spec.Env)
	}
	for _, p := range box.Puts {
		if strings.HasSuffix(p.Path, "auth.json") && !p.Secret {
			t.Error("auth.json wasn't put as a secret")
		}
	}
	if !strings.Contains(box.Commands[0], "git init") {
		t.Errorf("first command = %s", box.Commands[0])
	}
	if len(out.Events) != 1 || out.Events[0].Type != "final" || out.Events[0].Text != "hi" {
		t.Errorf("events = %+v", out.Events)
	}
	if out.Diff == nil || *out.Diff != "diff --git a/x b/x\n" {
		t.Errorf("diff = %v", out.Diff)
	}
	if v, ok := out.Collected["/workspace/missing"]; !ok || v != nil {
		t.Errorf("collected = %v", out.Collected)
	}
	if box.Closed != 1 {
		t.Errorf("closed %d times", box.Closed)
	}
}

func TestPatchesIncludeNestedCloneFiles(t *testing.T) {
	workspace, starter, replay := t.TempDir(), t.TempDir(), t.TempDir()
	shell := func(dir, script string, input string) string {
		t.Helper()
		cmd := exec.Command("sh", "-c", script)
		cmd.Dir = dir
		cmd.Stdin = strings.NewReader(input)
		cmd.Env = append(os.Environ(), "STARTER="+starter)
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("%s: %v: %s", script, err, stderr.String())
		}
		return stdout.String()
	}
	shell(starter, `git init -q && echo original > file && echo removed > old && git add file old && git -c user.name=test -c user.email=test@localhost commit -qm starter`, "")
	shell(workspace, `git clone -q "$STARTER" "nested app"`, "")
	shell(workspace, baseline, "")
	setup := shell(workspace, setupDiffCommand, "")
	shell(workspace, `cd "nested app" && test "$(git rev-parse --show-prefix)" = "" && echo edited > file && echo added > new && rm old`, "")
	diff := shell(workspace, diffCommand, "")
	shell(replay, "git apply -", setup)
	if got := shell(replay, `cat "nested app/file"`, ""); got != "original\n" {
		t.Fatalf("setup file = %q", got)
	}
	shell(replay, "git apply -", diff)
	if got := shell(replay, `test ! -e "nested app/old" && cat "nested app/file" "nested app/new"`, ""); got != "edited\nadded\n" {
		t.Fatalf("final files = %q", got)
	}
}

func TestRunAgentInBoxSavesTheSetupWorkspace(t *testing.T) {
	scaffold := "diff --git a/package.json b/package.json\nnew file mode 100644\n"
	putsBeforeSetup := -1
	r := &testutil.FakeRunner{Handler: func(cmd string, b *testutil.FakeBox) (types.RunOutput, bool) {
		switch {
		case cmd == "npx create-next-app@latest . --yes":
			putsBeforeSetup = len(b.Puts)
			return types.RunOutput{}, true
		case cmd == setupDiffCommand:
			return types.RunOutput{Text: scaffold}, true
		case cmd == diffCommand:
			return types.RunOutput{Text: "diff --git a/app/page.tsx b/app/page.tsx\n"}, true
		}
		return types.RunOutput{}, false
	}}
	in := baseInput(r)
	in.Diff = true
	in.Setup = &RunSetup{Env: map[string]string{}, First: []SetupStep{{"Setup", "npx create-next-app@latest . --yes"}},
		Files: []types.BoxFile{{Path: "/workspace/.mcp.json", Data: []byte("{}")}}}
	out, err := RunAgentInBox(context.Background(), in)
	if err != nil || out.SetupDiff == nil || *out.SetupDiff != scaffold || out.Diff == nil || !strings.Contains(*out.Diff, "page.tsx") {
		t.Fatalf("out = %+v, %v", out, err)
	}
	if putsBeforeSetup != 0 || len(r.Boxes[0].Puts) == 0 {
		t.Errorf("the eval's setup ran after %d files were put in; it must find an empty workspace", putsBeforeSetup)
	}
	cmds := r.Boxes[0].Commands
	setupAt, baseAt := slices.Index(cmds, "npx create-next-app@latest . --yes"), slices.IndexFunc(cmds, func(c string) bool { return strings.Contains(c, "git init") })
	if setupAt < 0 || baseAt < setupAt || cmds[baseAt+1] != setupDiffCommand {
		t.Errorf("commands = %q", cmds)
	}

	// An empty workspace leaves no setup patch.
	empty := &testutil.FakeRunner{}
	in = baseInput(empty)
	in.Diff = true
	if out, _ := RunAgentInBox(context.Background(), in); out.SetupDiff != nil {
		t.Errorf("setup diff = %q", *out.SetupDiff)
	}
}

func TestRunAgentInBoxFailedSetup(t *testing.T) {
	r := &testutil.FakeRunner{Handler: func(cmd string, _ *testutil.FakeBox) (types.RunOutput, bool) {
		if cmd == "brew install x" {
			return types.RunOutput{Text: "no brew\n", ExitCode: 127}, true
		}
		return types.RunOutput{}, false
	}}
	in := baseInput(r)
	in.Setup = &RunSetup{Env: map[string]string{}, Steps: []SetupStep{{"CLI install", "brew install x"}}}
	out, err := RunAgentInBox(context.Background(), in)
	if err != nil || out.Error != "CLI install failed (exit 127): no brew" || len(out.Events) != 0 || r.Boxes[0].Closed != 1 {
		t.Errorf("out=%+v err=%v", out, err)
	}
}

func TestRunAgentInBoxTimeoutsAndExits(t *testing.T) {
	agentRun := func(res types.RunOutput) *testutil.FakeRunner {
		return &testutil.FakeRunner{Handler: func(cmd string, _ *testutil.FakeBox) (types.RunOutput, bool) {
			return res, strings.HasPrefix(cmd, "cat")
		}}
	}
	out, _ := RunAgentInBox(context.Background(), baseInput(agentRun(types.RunOutput{ExitCode: 137, TimedOut: true})))
	if !out.TimedOut || out.Error != "Timed out after 60s" {
		t.Errorf("out = %+v", out)
	}
	out, _ = RunAgentInBox(context.Background(), baseInput(agentRun(types.RunOutput{ExitCode: 2})))
	if out.Error != "Replay exited with code 2" {
		t.Errorf("error = %q", out.Error)
	}
}

func TestRunAgentInBoxRedacts(t *testing.T) {
	secret := "sk_test_supersecret"
	r := &testutil.FakeRunner{Handler: func(cmd string, _ *testutil.FakeBox) (types.RunOutput, bool) {
		switch {
		case strings.Contains(cmd, "git diff"):
			return types.RunOutput{Text: "+KEY=" + secret + "\n"}, true
		case cmd == "setup":
			return types.RunOutput{Text: "bad " + secret + "\n", ExitCode: 1}, true
		}
		return types.RunOutput{}, false
	}}
	in := baseInput(r)
	in.Driver = testutil.ReplayDriver(func(string) string {
		return `{"type":"result","subtype":"success","result":"key is ` + secret + ` and fake-token"}` + "\n"
	})
	in.Credentials.Env = map[string]string{"FAKE_AGENT_TOKEN": "fake-agent-token-value"}
	in.Diff = true
	in.Setup = &RunSetup{Env: map[string]string{"STRIPE_TEST_KEY": secret}}
	out, err := RunAgentInBox(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Events) != 1 || out.Events[0].Text != "key is *** and fake-token" {
		t.Errorf("events = %+v", out.Events)
	}
	if out.Diff == nil || *out.Diff != "+KEY=***\n" {
		t.Errorf("diff = %v", out.Diff)
	}
	failing := baseInput(r)
	failing.Setup = &RunSetup{Env: map[string]string{"STRIPE_TEST_KEY": secret}, Steps: []SetupStep{{"Setup", "setup"}}}
	out, _ = RunAgentInBox(context.Background(), failing)
	if out.Error != "Setup failed (exit 1): bad ***" {
		t.Errorf("error = %q", out.Error)
	}
}

func TestBoxLifetime(t *testing.T) {
	r := &testutil.FakeRunner{}
	in := baseInput(r)
	in.Setup = &RunSetup{Steps: []SetupStep{{"a", "a"}}}
	if _, err := RunAgentInBox(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if r.Boxes[0].Spec.Lifetime != BoxLifetime(60, in.Setup) || BoxLifetime(60, in.Setup) <= 660 {
		t.Errorf("lifetime = %v", r.Boxes[0].Spec.Lifetime)
	}
}

func TestStopsBeforeStartingWhenTheLoginExpires(t *testing.T) {
	r := &testutil.FakeRunner{}
	in := baseInput(r)
	soon := time.Now().UnixMilli() + 30_000
	in.Credentials.ExpiresAt = &soon
	_, err := RunAgentInBox(context.Background(), in)
	var expired *LoginExpiredError
	if !errors.As(err, &expired) || len(r.Boxes) != 0 {
		t.Errorf("err=%v boxes=%d", err, len(r.Boxes))
	}
}

func TestRefreshedLoginIsSavedBack(t *testing.T) {
	dir := t.TempDir()
	host := filepath.Join(dir, "auth.json")
	boxPath := "/home/node/.pi/agent/auth.json"
	day := int64(86_400_000)
	now := time.Now().UnixMilli()
	fresh := `{"anthropic":{"type":"oauth","refresh":"rt-host","expires":` + strconv.FormatInt(now+day, 10) + `}}`
	refreshed := `{"anthropic":{"type":"oauth","refresh":"rt-box","expires":` + strconv.FormatInt(now+2*day, 10) + `}}`
	if err := os.WriteFile(host, []byte(fresh), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &testutil.FakeRunner{Handler: func(cmd string, box *testutil.FakeBox) (types.RunOutput, bool) {
		if strings.HasPrefix(cmd, "cat") {
			box.SetFile(boxPath, refreshed)
		}
		return types.RunOutput{}, false
	}}
	in := baseInput(r)
	in.Credentials = &types.AgentCredentials{
		Source: "test", Env: map[string]string{},
		Files: []types.BoxFile{{Path: boxPath, Data: []byte("stale"), Secret: true}},
		Login: &types.RefreshableLogin{HostPath: host, BoxPath: boxPath, Expiry: agents.OAuthEntriesExpiry},
	}
	if _, err := RunAgentInBox(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range r.Boxes[0].Puts {
		if p.Path == boxPath {
			found = p.Data == fresh && p.Secret
		}
	}
	if !found {
		t.Errorf("the box didn't get the host's current login: %+v", r.Boxes[0].Puts)
	}
	if data, _ := os.ReadFile(host); string(data) != refreshed {
		t.Errorf("host login = %s", data)
	}
}

func refreshingLogin(t *testing.T, onRun func(in AgentRunInput, host string)) (string, string, AgentRunInput) {
	dir := t.TempDir()
	host := filepath.Join(dir, "auth.json")
	boxPath := "/home/node/.pi/agent/auth.json"
	day := int64(86_400_000)
	now := time.Now().UnixMilli()
	fresh := `{"anthropic":{"type":"oauth","refresh":"rt-host","expires":` + strconv.FormatInt(now+day, 10) + `}}`
	refreshed := `{"anthropic":{"type":"oauth","refresh":"rt-box","expires":` + strconv.FormatInt(now+2*day, 10) + `}}`
	if err := os.WriteFile(host, []byte(fresh), 0o600); err != nil {
		t.Fatal(err)
	}
	var in AgentRunInput
	r := &testutil.FakeRunner{Handler: func(cmd string, box *testutil.FakeBox) (types.RunOutput, bool) {
		if strings.HasPrefix(cmd, "cat") {
			box.SetFile(boxPath, refreshed)
			onRun(in, host)
		}
		return types.RunOutput{}, false
	}}
	in = baseInput(r)
	in.Credentials = &types.AgentCredentials{
		Source: "test", Env: map[string]string{},
		Files: []types.BoxFile{{Path: boxPath, Data: []byte("stale"), Secret: true}},
		Login: &types.RefreshableLogin{HostPath: host, BoxPath: boxPath, Expiry: agents.OAuthEntriesExpiry},
	}
	return host, refreshed, in
}

func TestCtrlCSavesARefreshedLoginBeforeRemovingTheBox(t *testing.T) {
	host, refreshed, in := refreshingLogin(t, func(in AgentRunInput, _ string) { in.Tracker.CloseAll() })
	if _, err := RunAgentInBox(context.Background(), in); !errors.Is(err, ErrInterrupted) {
		t.Fatalf("err = %v", err)
	}
	if data, _ := os.ReadFile(host); string(data) != refreshed {
		t.Errorf("host login = %s", data)
	}
}

func TestWarnsWhenARefreshedLoginCantBeSaved(t *testing.T) {
	_, _, in := refreshingLogin(t, func(_ AgentRunInput, host string) {
		_ = os.WriteFile(host, []byte(`{"anthropic":{"type":"oauth","refresh":"rt-other"}}`), 0o600)
	})
	warnings := []string{}
	in.Tracker.Warn = func(text string) { warnings = append(warnings, text) }
	if _, err := RunAgentInBox(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "wasn't saved. Sign in to") {
		t.Errorf("warnings = %q", warnings)
	}
}

func TestStartsNoBoxesOnceClosed(t *testing.T) {
	r := &testutil.FakeRunner{}
	in := baseInput(r)
	in.Tracker.CloseAll()
	if _, err := RunAgentInBox(context.Background(), in); !errors.Is(err, ErrInterrupted) || len(r.Boxes) != 0 {
		t.Errorf("err=%v boxes=%d", err, len(r.Boxes))
	}
}

func TestAgentJudge(t *testing.T) {
	seen := []types.InvocationInput{}
	d := testutil.ReplayDriver(func(string) string { return `{"type":"result","subtype":"success","result":"verdict"}` + "\n" })
	inner := d.Invocation
	d.Invocation = func(in types.InvocationInput) types.Invocation {
		seen = append(seen, in)
		return inner(in)
	}
	r := &testutil.FakeRunner{}
	creds := testutil.FakeCredentials()
	j := AgentJudge(NewBoxTracker(r), "img", SelectedAgent{ID: claude, Model: "claude-sonnet-5-5", Driver: d, Credentials: creds}, 0)
	got, err := j.Judge(context.Background(), "Judge this")
	if err != nil || got != "verdict" {
		t.Fatalf("got %q, %v", got, err)
	}
	if !seen[0].NoTools || seen[0].WebSearch {
		t.Errorf("invocation = %+v", seen[0])
	}
	if !reflect.DeepEqual(r.Boxes[0].Spec.Env, creds.Env) || len(r.Boxes[0].Spec.Mounts) != 0 {
		t.Errorf("spec = %+v", r.Boxes[0].Spec)
	}
}

type failingJudge struct{}

func (failingJudge) Judge(context.Context, string) (string, error) {
	return "", errors.New("The judge (codex:gpt-6-1-terra) failed: rate limited")
}

func TestUndecidedRunsAreMisses(t *testing.T) {
	cfg := testutil.Config()
	spread := testutil.Transcript([]types.Event{{Type: "message", Role: "assistant", Text: "Stripe is one option."}, {Type: "message", Role: "assistant", Text: "Adyen is another."}})
	r := EvaluateRun(context.Background(), EvaluateInput{Config: cfg, Run: testutil.Run(types.Discovery, "best-payments-api", "", 0), Transcript: spread, Status: types.StatusCompleted, Judge: failingJudge{}})
	if !r.Miss {
		t.Fatal("an undecided discovery run isn't a miss")
	}
	var messages []string
	for _, f := range r.Findings {
		messages = append(messages, f.RuleID+": "+f.Message)
	}
	want := `undecided: Undecided: does the answer to "What is the best payments API?" mention Stripe?: The judge (codex:gpt-6-1-terra) failed: rate limited`
	if !slices.Contains(messages, want) || slices.ContainsFunc(messages, func(m string) bool { return strings.HasPrefix(m, "brand-not-mentioned") }) {
		t.Fatalf("%q", messages)
	}

	done := testutil.Transcript([]types.Event{{Type: "final", Text: "Created it."}})
	r = EvaluateRun(context.Background(), EvaluateInput{Config: cfg, Run: testutil.Run(types.Experience, "create-payment-intent", "", 0), Transcript: done, Status: types.StatusCompleted, Judge: failingJudge{}})
	if !r.Miss || r.JudgeVerdicts[0].Pass != nil || !slices.ContainsFunc(r.Findings, func(f types.Finding) bool { return f.RuleID == "undecided" }) {
		t.Fatalf("an undecided criterion isn't a reported miss: %+v", r)
	}
}

type recordingJudge struct{ prompts []string }

func (j *recordingJudge) Judge(_ context.Context, prompt string) (string, error) {
	j.prompts = append(j.prompts, prompt)
	return `{"verdicts":[{"criterion":1,"pass":false,"reason":"No file was written.","seqs":[1]}]}`, nil
}

func TestCriteriaJudgeSeesTheWorkspaceChanges(t *testing.T) {
	j := &recordingJudge{}
	empty := ""
	done := testutil.Transcript([]types.Event{{Type: "final", Text: "I couldn't find it, so I didn't write the file."}})
	r := EvaluateRun(context.Background(), EvaluateInput{Config: testutil.Config(), Run: testutil.Run(types.Experience, "create-payment-intent", "", 0), Transcript: done, Status: types.StatusCompleted, Judge: j, Diff: &empty, Files: []string{}})
	if len(j.prompts) != 1 || !strings.Contains(j.prompts[0], "Changes to the workspace: none.") || !strings.Contains(j.prompts[0], "at the end of the run: none.") {
		t.Fatalf("prompts = %q", j.prompts)
	}
	if r.JudgeVerdicts[0].Pass == nil || *r.JudgeVerdicts[0].Pass || r.WorkspaceFiles == nil {
		t.Fatalf("verdicts = %+v", r.JudgeVerdicts)
	}
}

func TestProgressSaysHowManyRunAtOnce(t *testing.T) {
	for _, tc := range []struct {
		total, parallel int
		want            string
	}{
		{1, 5, "Running 1 run on codex:gpt-6-1-terra, 1 at a time\n"},
		{6, 2, "Running 6 runs on codex:gpt-6-1-terra, 2 at a time\n"},
	} {
		var out strings.Builder
		StreamProgress(&out, false).Start(tc.total, []types.AgentID{codex}, tc.parallel)
		if out.String() != tc.want {
			t.Errorf("%q", out.String())
		}
	}
}
