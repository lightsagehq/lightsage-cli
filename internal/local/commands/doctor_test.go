package commands

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/lightsagehq/lightsage-cli/internal/local/adapters"
	"github.com/lightsagehq/lightsage-cli/internal/local/agents"
	"github.com/lightsagehq/lightsage-cli/internal/local/runner/docker"
	"github.com/lightsagehq/lightsage-cli/internal/local/testutil"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

func doctorJSON(t *testing.T, r result) doctorReport {
	t.Helper()
	var rep doctorReport
	if err := json.Unmarshal([]byte(r.out), &rep); err != nil {
		t.Fatalf("%v: %s", err, r.out)
	}
	return rep
}

func check(rep doctorReport, name string, agent types.Harness) doctorCheck {
	for _, c := range rep.Checks {
		if c.Name == name && c.Agent == agent {
			return c
		}
	}
	return doctorCheck{}
}

func TestDoctorReady(t *testing.T) {
	h := newHarness(t)
	r := h.run("doctor", "-o", "json")
	rep := doctorJSON(t, r)
	if r.code != 0 || !rep.OK {
		t.Fatalf("%+v", r)
	}
	for _, want := range []struct {
		name, status string
		agent        types.Harness
	}{{"docker", statusOK, ""}, {"image", statusOK, ""}, {"agent", statusOK, types.ClaudeCode}, {"agent", statusSkipped, types.Codex}} {
		if c := check(rep, want.name, want.agent); c.Status != want.status {
			t.Errorf("%s %s = %+v", want.name, want.agent, c)
		}
	}
	if len(h.runner.Created()) != 0 {
		t.Error("doctor started a container without --test-run")
	}
	if text := h.run("doctor"); !strings.Contains(text.out, "Ready to run: lightsage check") || !strings.Contains(text.out, "✓ docker") {
		t.Errorf("text = %s", text.out)
	}
}

func TestDoctorDockerAndImage(t *testing.T) {
	h := newHarness(t)
	h.runner.UnavailableErr = docker.New(docker.Options{Env: []string{"PATH="}, Exists: func(string) bool { return false }}).Available(context.Background())
	r := h.run("doctor", "-o", "json")
	if c := check(doctorJSON(t, r), "docker", ""); r.code != ExitSetup || !strings.Contains(c.Fix, "Install Docker Desktop") || strings.HasPrefix(c.Fix, "Start") {
		t.Errorf("not installed: %+v", c)
	}

	h = newHarness(t)
	h.runner.UnavailableErr = notRunning()
	r = h.run("doctor", "-o", "json")
	rep := doctorJSON(t, r)
	if r.code != ExitSetup || rep.OK || check(rep, "docker", "").Status != statusMissing || check(rep, "image", "").Status != statusSkipped {
		t.Errorf("no docker: %+v", r)
	}
	if !strings.Contains(check(rep, "docker", "").Fix, "colima start") {
		t.Errorf("fix = %+v", check(rep, "docker", ""))
	}

	h = newHarness(t)
	h.runner.MissingImage = true
	r = h.run("doctor", "-o", "json")
	rep = doctorJSON(t, r)
	if r.code != ExitSetup || check(rep, "image", "").Fix != "docker pull img" {
		t.Errorf("no image: %+v", r)
	}
}

func TestDoctorRunsClaudeCodeOnASubscription(t *testing.T) {
	h := newHarness(t)
	sub := &types.AgentCredentials{Source: "macOS Keychain (Claude Code-credentials)", Env: map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": "t"}, Logins: []string{"claude-subscription"}}
	h.deps.Detect = func(context.Context) []agents.Detected {
		return []agents.Detected{{Harness: types.ClaudeCode, Driver: agents.Drivers[types.ClaudeCode], Credentials: sub}}
	}
	r := h.run("doctor", "--agents", "claude-code", "-o", "json")
	if c := check(doctorJSON(t, r), "agent", types.ClaudeCode); r.code != 0 || c.Status != statusOK {
		t.Errorf("%+v", r)
	}
}

func TestDoctorOpenCodeAndPiAreOptional(t *testing.T) {
	h := newHarness(t)
	r := h.run("doctor", "--agents", "claude-code,opencode,pi", "-o", "json")
	rep := doctorJSON(t, r)
	if r.code != 0 || !rep.OK {
		t.Fatalf("optional agents blocked doctor: %+v", r)
	}
	for _, a := range []types.Harness{types.OpenCode, types.Pi} {
		if c := check(rep, "agent", a); c.Status != statusMissing || !c.Optional || c.Fix == "" {
			t.Errorf("%s = %+v", a, c)
		}
	}
	if c := check(rep, "agent", types.ClaudeCode); c.Optional {
		t.Errorf("claude-code = %+v", c)
	}
	text := h.run("doctor", "--agents", "claude-code,opencode")
	if !strings.Contains(text.out, "- opencode") || !strings.Contains(text.out, "(optional)") || !strings.Contains(text.out, "To use it: ") || !strings.Contains(text.out, "Ready to run") {
		t.Errorf("text = %s", text.out)
	}

	// Alone, an optional agent that can't run still leaves nothing to run.
	if r := h.run("doctor", "--agents", "opencode", "-o", "json"); r.code != ExitSetup {
		t.Errorf("opencode alone: %+v", r)
	}

	old := int64(1)
	expired := &types.AgentCredentials{ExpiresAt: &old, Logins: []string{"chatgpt"}}
	key := &types.AgentCredentials{Logins: []string{"anthropic-key"}}
	h.deps.Detect = func(context.Context) []agents.Detected {
		return []agents.Detected{
			{Harness: types.ClaudeCode, Driver: agents.Drivers[types.ClaudeCode], Credentials: key},
			{Harness: types.OpenCode, Driver: agents.Drivers[types.OpenCode], Credentials: expired},
		}
	}
	if r := h.run("doctor"); r.code != 0 {
		t.Errorf("an expired OpenCode login blocked doctor: %s", r.out)
	}
}

func TestDoctorNamedAgentsMustAllBeReady(t *testing.T) {
	h := newHarness(t)
	r := h.run("doctor", "--agents", "claude-code,codex", "-o", "json")
	rep := doctorJSON(t, r)
	c := check(rep, "agent", types.Codex)
	if r.code != ExitSetup || c.Status != statusMissing || !strings.Contains(c.Fix, "codex login") {
		t.Errorf("%+v", r)
	}
	if r := h.run("doctor", "--agents", "cursor"); r.code != ExitUsage {
		t.Errorf("unknown agent: %+v", r)
	}

	expired := int64(1)
	creds := testutil.FakeCredentials()
	creds.ExpiresAt = &expired
	driver := agents.Drivers[types.Codex]
	h.deps.Detect = func(context.Context) []agents.Detected {
		return []agents.Detected{{Harness: types.Codex, Driver: driver, Credentials: creds}}
	}
	rep = doctorJSON(t, h.run("doctor", "--agents", "codex", "-o", "json"))
	if c := check(rep, "agent", types.Codex); c.Status != statusExpired {
		t.Errorf("expired: %+v", c)
	}
}

func TestDoctorTestRun(t *testing.T) {
	answer := `{"type":"item.completed","item":{"id":"1","type":"agent_message","text":"OK"}}` + "\n" + `{"type":"turn.completed"}`
	for _, tt := range []struct {
		name, stream, status, message, fix string
	}{
		{"answers", answer, statusOK, "answered in Docker", ""},
		{"answers after a retry", `{"type":"error","message":"Reconnecting... 1/5"}` + "\n" + answer, statusOK, "answered in Docker", ""},
		{"answers something else", strings.Replace(answer, `"OK"`, `"Invalid token"`, 1), statusFailed, "instead of OK", ""},
		{"out of quota", `{"type":"turn.failed","error":{"message":"You've hit your usage limit."}}`, statusFailed, "hit your usage limit", "no quota left"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			driver := testutil.ReplayDriver(func(string) string { return tt.stream + "\n" })
			driver.Harness, driver.Adapter = types.Codex, func([]string) types.Adapter { return adapters.Codex }
			h.deps.Detect = func(context.Context) []agents.Detected { return []agents.Detected{testutil.Detected(driver)} }
			r := h.run("doctor", "--test-run", "-o", "json")
			c := check(doctorJSON(t, r), "test_run", types.Codex)
			if (r.code == 0) != (tt.status == statusOK) || c.Status != tt.status || !strings.Contains(c.Message, tt.message) || !strings.Contains(c.Fix, tt.fix) {
				t.Errorf("code %d, %+v", r.code, c)
			}
		})
	}

	h := newHarness(t)
	h.runner.MissingImage = true
	r := h.run("doctor", "--test-run", "-o", "json")
	if c := check(doctorJSON(t, r), "test_run", types.ClaudeCode); c.Status != statusSkipped || len(h.runner.Created()) != 0 {
		t.Errorf("no image: %+v", c)
	}
}

// doctor has to agree with what `lightsage check` would do with the same logins and lightsage.yaml.
func TestDoctorAgreesWithCheck(t *testing.T) {
	old := int64(1)
	expired := &types.AgentCredentials{ExpiresAt: &old, Logins: []string{"chatgpt"}}
	key := &types.AgentCredentials{Logins: []string{"anthropic-key"}}
	piBoth := &types.AgentCredentials{ExpiresAt: &old, Logins: []string{"anthropic-key", "chatgpt"}, ForModel: func(string) *types.AgentCredentials { return key }}
	for _, tt := range []struct {
		name, config string
		args         []string
		creds        map[types.Harness]*types.AgentCredentials
		code         int
	}{
		{"another login expired", "", nil, map[types.Harness]*types.AgentCredentials{types.ClaudeCode: key, types.Codex: expired}, ExitSetup},
		{"expired login not in lightsage.yaml", minimalConfig, nil, map[types.Harness]*types.AgentCredentials{types.ClaudeCode: key, types.Codex: expired}, 0},
		{"lightsage.yaml's agent isn't signed in", minimalConfig, nil, map[types.Harness]*types.AgentCredentials{types.OpenCode: key}, ExitSetup},
		{"expired login the model doesn't use", "", []string{"--agents", "pi"}, map[types.Harness]*types.AgentCredentials{types.Pi: piBoth}, 0},
		{"model the agent can't run", "", []string{"--agents", "claude-code:gpt-6-1-terra"}, map[types.Harness]*types.AgentCredentials{types.ClaudeCode: key}, ExitSetup},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			if tt.config != "" {
				h.write(t, "lightsage.yaml", tt.config)
			}
			h.deps.Detect = func(context.Context) []agents.Detected {
				out := []agents.Detected{}
				for harness, creds := range tt.creds {
					out = append(out, agents.Detected{Harness: harness, Driver: agents.Drivers[harness], Credentials: creds})
				}
				return out
			}
			if r := h.run(append([]string{"doctor"}, tt.args...)...); r.code != tt.code {
				t.Errorf("code = %d\n%s%s", r.code, r.out, r.err)
			}
		})
	}
}

// notRunning is what the Docker runner returns when the daemon doesn't answer.
func notRunning() error {
	r := docker.New(docker.Options{Docker: "docker", Exec: func(context.Context, string, []string, []string, docker.ExecOptions) (docker.ExecResult, error) {
		return docker.ExecResult{Code: 1}, nil
	}})
	return r.Available(context.Background())
}

func TestAFreeChatGPTPlanRunsCodexsDefaultForThePlan(t *testing.T) {
	h := newHarness(t)
	free := func() *types.AgentCredentials {
		return &types.AgentCredentials{Source: "~/.codex/auth.json", Logins: []string{"chatgpt"}, ChatGPTAccount: "acct", PlanModels: []string{"gpt-6-luna", "gpt-5-6-luna", "gpt-7-0-nova"}}
	}
	h.deps.Detect = func(context.Context) []agents.Detected {
		return []agents.Detected{
			{Harness: types.Codex, Driver: agents.Drivers[types.Codex], Credentials: free()},
			{Harness: types.Pi, Driver: agents.Drivers[types.Pi], Credentials: free()},
		}
	}
	rep := doctorJSON(t, h.run("doctor", "--agents", "codex,pi", "-o", "json"))
	if c := check(rep, "agent", types.Codex); c.Status != statusOK || !strings.HasSuffix(c.Message, "default for your ChatGPT plan codex:gpt-6-luna") {
		t.Errorf("%+v", c)
	}
	if c := check(rep, "agent", types.Pi); c.Status != statusOK || !strings.HasSuffix(c.Message, "pi:gpt-6-luna") {
		t.Errorf("%+v", c)
	}
	named := doctorJSON(t, h.run("doctor", "--agents", "codex:gpt-6-1-terra", "-o", "json"))
	if c := check(named, "agent", types.Codex); c.Status != statusFailed || !strings.Contains(c.Message, "isn't on the ChatGPT plan") || !strings.Contains(c.Fix, "lightsage agents") {
		t.Errorf("%+v", c)
	}

	text := h.run("agents").out
	for _, want := range []string{"default codex:gpt-6-luna", "✓ codex:gpt-6-luna (default)", "✓ codex:gpt-7-0-nova", "  codex:gpt-6-1-terra: gpt-6-1-terra isn't on the ChatGPT plan"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in %s", want, text)
		}
	}
}
