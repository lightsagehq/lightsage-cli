package agents

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

var ctx = context.Background()

func newHome(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

func host(home string, env map[string]string, platform string) types.HostEnv {
	if env == nil {
		env = map[string]string{}
	}
	if platform == "" {
		platform = "linux"
	}
	return types.HostEnv{Home: home, Platform: platform, Env: env}
}

func writeHome(t *testing.T, home, file, data string) {
	t.Helper()
	full := filepath.Join(home, file)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

var noKeychain = NewClaudeCode(func(context.Context, string) string { return "" })

var servers = []types.MCPServer{
	{Name: "stripe", Transport: "stdio", Command: "npx", Args: []string{"-y", "@stripe/mcp"}, Env: map[string]string{"STRIPE_SECRET_KEY": "sk_test_x"}},
	{Name: "docs", Transport: "http", URL: "https://mcp.example.com/mcp", Headers: map[string]string{"Authorization": "Bearer tok"}},
}

func decode(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestRegistry(t *testing.T) {
	if d, _ := Get("codex:gpt-6-1-terra"); d != Drivers[types.Codex] {
		t.Fatal("codex")
	}
	if d, _ := Get("pi"); d != Drivers[types.Pi] {
		t.Fatal("pi")
	}
	if _, err := Get("cursor:auto"); err == nil || !strings.Contains(err.Error(), "Unknown agent") {
		t.Fatal(err)
	}
	for in, want := range map[string]string{"gpt-6-1-terra": "gpt-6.1-terra", "gpt-5-4-mini": "gpt-5.4-mini", "gpt-5-5": "gpt-5.5", "gpt-6-astra": "gpt-6-astra", "claude-sonnet-5-5": "claude-sonnet-5-5"} {
		if got := NativeModel(in); got != want {
			t.Fatalf("%s → %s", in, got)
		}
	}
}

func TestParseID(t *testing.T) {
	if _, ok := ParseID("claude:sonnet"); ok {
		t.Fatal("bad harness")
	}
	if ref, ok := ParseID("opencode:openrouter/anthropic/claude-sonnet-4.5"); !ok || ref.Model != "openrouter/anthropic/claude-sonnet-4.5" {
		t.Fatal(ref)
	}
	if _, ok := ParseID("codex:openai/gpt-5"); ok {
		t.Fatal("codex takes no provider")
	}
}

func TestDetect(t *testing.T) {
	home := newHome(t)
	writeHome(t, home, ".codex/auth.json", `{"tokens":{"access_token":"fake"}}`)
	drivers := map[types.Harness]*Driver{}
	for k, v := range Drivers {
		drivers[k] = v
	}
	drivers[types.ClaudeCode] = noKeychain
	found := Detect(ctx, host(home, map[string]string{"ANTHROPIC_API_KEY": "fake-key"}, ""), drivers)
	got := []types.Harness{}
	for _, f := range found {
		got = append(got, f.Harness)
	}
	if !slices.Equal(got, Harnesses) {
		t.Fatal(got)
	}
	_ = os.RemoveAll(filepath.Join(home, ".codex"))
	if len(Detect(ctx, host(home, nil, ""), drivers)) != 0 {
		t.Fatal("expected none")
	}
}

func TestClaudeCodeCredentials(t *testing.T) {
	home := newHome(t)
	both, _ := noKeychain.FindCredentials(ctx, host(home, map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": "oat", "ANTHROPIC_API_KEY": "key"}, ""))
	if both.Source != "CLAUDE_CODE_OAUTH_TOKEN" || both.Env["CLAUDE_CODE_OAUTH_TOKEN"] != "oat" {
		t.Fatal(both)
	}
	key, _ := noKeychain.FindCredentials(ctx, host(home, map[string]string{"ANTHROPIC_API_KEY": "key"}, ""))
	if key.Source != "ANTHROPIC_API_KEY" || key.Env["ANTHROPIC_API_KEY"] != "key" {
		t.Fatal(key)
	}
	writeHome(t, home, ".claude/.credentials.json", `{"claudeAiOauth":{"accessToken":"fake-at","refreshToken":"fake-rt","expiresAt":1700000000000}}`)
	creds, _ := noKeychain.FindCredentials(ctx, host(home, nil, ""))
	if creds.Source != "~/.claude/.credentials.json" || !reflect.DeepEqual(creds.Env, map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": "fake-at"}) || len(creds.Files) != 0 || *creds.ExpiresAt != 1700000000000 {
		t.Fatal(creds)
	}
}

func TestClaudeCodeKeychain(t *testing.T) {
	home := newHome(t)
	calls := []string{}
	driver := NewClaudeCode(func(_ context.Context, service string) string {
		calls = append(calls, service)
		return `{"claudeAiOauth":{"accessToken":"fake-at","refreshToken":"fake-rt"}}`
	})
	if c, _ := driver.FindCredentials(ctx, host(home, nil, "linux")); c != nil || len(calls) != 0 {
		t.Fatal("keychain read off macOS")
	}
	creds, _ := driver.FindCredentials(ctx, host(home, nil, "darwin"))
	if !slices.Equal(calls, []string{"Claude Code-credentials"}) || !reflect.DeepEqual(creds.Env, map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": "fake-at"}) || creds.Source != "macOS Keychain (Claude Code-credentials)" {
		t.Fatal(creds)
	}
	if c, _ := driver.FindCredentials(ctx, host(home, map[string]string{"LIGHTSAGE_NO_KEYCHAIN": "1"}, "darwin")); c != nil {
		t.Fatal("LIGHTSAGE_NO_KEYCHAIN ignored")
	}
}

func TestClaudeCodeInvocation(t *testing.T) {
	d := Drivers[types.ClaudeCode]
	inv := d.Invocation(types.InvocationInput{Prompt: "Hi", Model: "claude-sonnet-5-5", Workdir: "/workspace", WebSearch: true})
	if !strings.Contains(inv.Command, "claude -p --output-format stream-json --verbose --model 'claude-sonnet-5-5' --permission-mode bypassPermissions") ||
		!strings.Contains(inv.Command, "--mcp-config /home/node/.lightsage/claude-mcp.json") || strings.Contains(inv.Command, "disallowedTools") {
		t.Fatal(inv.Command)
	}
	if len(inv.Files) != 1 || inv.Files[0].Path != "/home/node/.lightsage/prompt.md" || string(inv.Files[0].Data) != "Hi" {
		t.Fatal(inv.Files)
	}
	off := d.Invocation(types.InvocationInput{Prompt: "Hi", Model: "claude-sonnet-5-5", Workdir: "/workspace"})
	if !strings.Contains(off.Command, "--disallowedTools WebSearch WebFetch") {
		t.Fatal(off.Command)
	}
}

func TestClaudeCodeMCP(t *testing.T) {
	d := Drivers[types.ClaudeCode]
	files := d.MCPConfig(servers, "/workspace")
	if len(files) != 1 || !files[0].Secret {
		t.Fatal(files)
	}
	want := map[string]any{"mcpServers": map[string]any{
		"stripe": map[string]any{"type": "stdio", "command": "npx", "args": []any{"-y", "@stripe/mcp"}, "env": map[string]any{"STRIPE_SECRET_KEY": "sk_test_x"}},
		"docs":   map[string]any{"type": "http", "url": "https://mcp.example.com/mcp", "headers": map[string]any{"Authorization": "Bearer tok"}},
	}}
	if got := decode(t, files[0].Data); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	if len(d.MCPConfig(nil, "/workspace")) != 0 || d.SkillsDir != "/home/node/.claude/skills" {
		t.Fatal("empty mcp / skills dir")
	}
}

func TestCodexDriver(t *testing.T) {
	home := newHome(t)
	writeHome(t, home, ".codex/auth.json", `{"tokens":{"access_token":"fake"}}`)
	creds, _ := codexDriver.FindCredentials(ctx, host(home, nil, ""))
	if creds.Source != "~/.codex/auth.json" || len(creds.Env) != 0 || creds.Files[0].Path != "/home/node/.codex/auth.json" || !creds.Files[0].Secret {
		t.Fatal(creds)
	}
	key, _ := codexDriver.FindCredentials(ctx, host(newHome(t), map[string]string{"OPENAI_API_KEY": "fake"}, ""))
	if key.Source != "OPENAI_API_KEY" || key.Env["OPENAI_API_KEY"] != "fake" || key.Env["CODEX_API_KEY"] != "fake" {
		t.Fatal(key)
	}
	inv := codexDriver.Invocation(types.InvocationInput{Prompt: "Hi", Model: "gpt-6-1-terra", Workdir: "/workspace", WebSearch: true})
	if !strings.Contains(inv.Command, "codex exec --json --ephemeral --skip-git-repo-check --dangerously-bypass-approvals-and-sandbox") || !strings.Contains(inv.Command, "--model 'gpt-6.1-terra'") {
		t.Fatal(inv.Command)
	}
	config := string(inv.Files[1].Data)
	if !strings.Contains(config, `web_search = "live"`) || !strings.Contains(config, `model = "gpt-6.1-terra"`) {
		t.Fatal(config)
	}
	off := codexDriver.Invocation(types.InvocationInput{Model: "gpt-5-5", Workdir: "/w"})
	if !strings.Contains(string(off.Files[1].Data), `web_search = "disabled"`) {
		t.Fatal("web search off")
	}
}

func TestCodexMCPToml(t *testing.T) {
	want := strings.Join([]string{"", "[mcp_servers.stripe]", `command = "npx"`, `args = ["-y", "@stripe/mcp"]`, "[mcp_servers.stripe.env]", `STRIPE_SECRET_KEY = "sk_test_x"`, "", "[mcp_servers.docs]", `url = "https://mcp.example.com/mcp"`, "[mcp_servers.docs.http_headers]", `Authorization = "Bearer tok"`, ""}, "\n")
	if got := CodexMCPToml(servers); got != want {
		t.Fatalf("%q", got)
	}
	if codexDriver.SkillsDir != "/workspace/.agents/skills" {
		t.Fatal(codexDriver.SkillsDir)
	}
}

func TestOpenCodeDriver(t *testing.T) {
	home := newHome(t)
	writeHome(t, home, ".local/share/opencode/auth.json", `{"anthropic":{"type":"oauth"},"xai":{"type":"api","key":"k"}}`)
	creds, _ := openCodeDriver.FindCredentials(ctx, host(home, map[string]string{"OPENAI_API_KEY": "fake"}, ""))
	if creds.Source != "~/.local/share/opencode/auth.json, OPENAI_API_KEY" || creds.Env["OPENAI_API_KEY"] != "fake" || creds.Files[0].Path != "/home/node/.local/share/opencode/auth.json" || !creds.Files[0].Secret {
		t.Fatal(creds)
	}
	if box := decode(t, creds.Files[0].Data); box["anthropic"] != nil || box["xai"] == nil {
		t.Fatal(box)
	}
	writeHome(t, home, ".local/share/opencode/auth.json", "{}")
	if c, _ := openCodeDriver.FindCredentials(ctx, host(home, nil, "")); c != nil {
		t.Fatal("empty auth")
	}
	inv := openCodeDriver.Invocation(types.InvocationInput{Prompt: "Hi", Model: "gpt-6-1-terra", Workdir: "/workspace", WebSearch: true})
	for _, want := range []string{"model='openai/gpt-6.1-terra'", `opencode run --format json --auto --model "$model" < /home/node/.lightsage/prompt.md`, "export OPENCODE_ENABLE_EXA=1", "export OPENCODE_CONFIG=/home/node/.lightsage/opencode-mcp.json"} {
		if !strings.Contains(inv.Command, want) {
			t.Fatalf("missing %q in %s", want, inv.Command)
		}
	}
	if strings.Contains(inv.Command, "$(cat") {
		t.Fatal("prompt on the command line")
	}
	config := decode(t, inv.Files[1].Data)
	if !reflect.DeepEqual(config["permission"], map[string]any{"*": "allow", "execute": "deny", "question": "deny"}) || !reflect.DeepEqual(config["skills"], []any{"/workspace/.agents/skills"}) {
		t.Fatal(config)
	}
	claude := openCodeDriver.Invocation(types.InvocationInput{Model: "claude-opus-5", Workdir: "/w"})
	if !strings.Contains(claude.Command, "model='anthropic/claude-opus-5'") || !strings.Contains(claude.Command, "model='openrouter/anthropic/claude-opus-5'") {
		t.Fatal(claude.Command)
	}
	mcp := decode(t, openCodeDriver.MCPConfig(servers, "/workspace")[0].Data)["mcp"]
	want := map[string]any{
		"stripe": map[string]any{"type": "local", "command": []any{"npx", "-y", "@stripe/mcp"}, "environment": map[string]any{"STRIPE_SECRET_KEY": "sk_test_x"}, "enabled": true},
		"docs":   map[string]any{"type": "remote", "url": "https://mcp.example.com/mcp", "headers": map[string]any{"Authorization": "Bearer tok"}, "enabled": true},
	}
	if !reflect.DeepEqual(mcp, want) {
		t.Fatal(mcp)
	}
}

func TestPiDriver(t *testing.T) {
	home := newHome(t)
	writeHome(t, home, ".pi/agent/auth.json", `{"openai-codex":{"type":"oauth"}}`)
	creds, _ := piDriver.FindCredentials(ctx, host(home, nil, ""))
	if creds.Source != "~/.pi/agent/auth.json" || creds.Files[0].Path != "/home/node/.pi/agent/auth.json" || !creds.Files[0].Secret {
		t.Fatal(creds)
	}
	gpt := piDriver.Invocation(types.InvocationInput{Prompt: "Hi", Model: "gpt-6-1-terra", Workdir: "/workspace", WebSearch: true})
	if !strings.Contains(gpt.Command, "provider=openai-codex") || !strings.Contains(gpt.Command, `pi --mode json --no-session --model "$provider"/'gpt-6.1-terra' --approve < /home/node/.lightsage/prompt.md`) || strings.Contains(gpt.Command, "$(cat") {
		t.Fatal(gpt.Command)
	}
	claude := piDriver.Invocation(types.InvocationInput{Prompt: "Hi", Model: "claude-sonnet-5-5", Workdir: "/workspace"})
	if !strings.Contains(claude.Command, "provider=anthropic") || !strings.Contains(claude.Command, "--exclude-tools web_search,fetch_content,get_search_content") {
		t.Fatal(claude.Command)
	}
	files := piDriver.MCPConfig(servers, "/workspace")
	if files[0].Path != "/home/node/.pi/agent/mcp.json" {
		t.Fatal(files[0].Path)
	}
	docs := decode(t, files[0].Data)["mcpServers"].(map[string]any)["docs"]
	if !reflect.DeepEqual(docs, map[string]any{"url": "https://mcp.example.com/mcp", "headers": map[string]any{"Authorization": "Bearer tok"}, "exposure": "direct"}) {
		t.Fatal(docs)
	}
}

func TestSkillFiles(t *testing.T) {
	files, err := SkillFiles(piDriver, filepath.Join("..", "testdata", "skills", "stripe-payments"), "")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(files, func(f types.BoxFile) bool { return f.Path == "/home/node/.pi/agent/skills/stripe-payments/SKILL.md" }) {
		t.Fatal(files)
	}
}

func TestJudgeMode(t *testing.T) {
	judge := types.InvocationInput{Prompt: "Judge this", Model: "claude-sonnet-5-5", Workdir: "/workspace", WebSearch: true, NoTools: true}
	c := Drivers[types.ClaudeCode].Invocation(judge).Command
	if !strings.Contains(c, `--tools "" --strict-mcp-config --permission-mode dontAsk < /home/node/.lightsage/prompt.md`) || strings.Contains(c, "bypassPermissions") || strings.Contains(c, "--mcp-config") {
		t.Fatal(c)
	}
	judge.Model = "gpt-6-1-terra"
	inv := codexDriver.Invocation(judge)
	if !strings.Contains(inv.Command, "--sandbox read-only") || !strings.Contains(inv.Command, "--disable shell_tool --disable unified_exec") || strings.Contains(inv.Command, "dangerously") || strings.Contains(inv.Command, "codex-mcp.toml") {
		t.Fatal(inv.Command)
	}
	config := string(inv.Files[1].Data)
	if !strings.Contains(config, `web_search = "disabled"`) || !strings.Contains(config, `sandbox_mode = "read-only"`) {
		t.Fatal(config)
	}
	oc := openCodeDriver.Invocation(judge)
	if !strings.Contains(oc.Command, "opencode run --format json --pure") || strings.Contains(oc.Command, "--auto") || strings.Contains(oc.Command, "OPENCODE_CONFIG") || !strings.Contains(oc.Command, "OPENCODE_ENABLE_EXA=0") {
		t.Fatal(oc.Command)
	}
	ocConfig := decode(t, oc.Files[1].Data)
	if !reflect.DeepEqual(ocConfig["permission"], map[string]any{"*": "deny"}) || ocConfig["websearch"] != false {
		t.Fatal(ocConfig)
	}
	judge.Model = "claude-sonnet-5-5"
	if !strings.Contains(piDriver.Invocation(judge).Command, "--no-tools --no-extensions --no-mcp --no-skills --no-context-files") {
		t.Fatal("pi judge")
	}
}

func jwt(exp int64) string {
	payload, _ := json.Marshal(map[string]int64{"exp": exp})
	return "h." + base64.RawURLEncoding.EncodeToString(payload) + ".s"
}

func TestCodexExpiry(t *testing.T) {
	home := newHome(t)
	exp := int64(1_800_000_000)
	auth, _ := json.Marshal(map[string]any{"tokens": map[string]any{"access_token": jwt(exp)}, "last_refresh": "2030-01-01T00:00:00Z"})
	writeHome(t, home, ".codex/auth.json", string(auth))
	creds, _ := codexDriver.FindCredentials(ctx, host(home, nil, ""))
	eight := time.Date(2030, 1, 9, 0, 0, 0, 0, time.UTC).UnixMilli()
	want := min(exp*1000, eight)
	if creds.ExpiresAt == nil || *creds.ExpiresAt != want {
		t.Fatal(creds.ExpiresAt)
	}
	if creds.Login == nil || creds.Login.HostPath != filepath.Join(home, ".codex/auth.json") || creds.Login.BoxPath != "/home/node/.codex/auth.json" {
		t.Fatal(creds.Login)
	}
	writeHome(t, home, ".codex/auth.json", `{"OPENAI_API_KEY":"sk-fake"}`)
	keyOnly, _ := codexDriver.FindCredentials(ctx, host(home, nil, ""))
	if keyOnly.Login != nil || keyOnly.ExpiresAt != nil {
		t.Fatal(keyOnly)
	}
}

func TestOAuthExpiry(t *testing.T) {
	home := newHome(t)
	auth := `{"anthropic":{"type":"oauth","access":"a","refresh":"r","expires":2000},"openai":{"type":"oauth","expires":1000},"xai":{"type":"api","key":"k"}}`
	writeHome(t, home, ".local/share/opencode/auth.json", auth)
	writeHome(t, home, ".pi/agent/auth.json", auth)
	for _, d := range []*Driver{openCodeDriver, piDriver} {
		creds, _ := d.FindCredentials(ctx, host(home, nil, ""))
		if *creds.ExpiresAt != 1000 || *creds.Login.Expiry(auth) != 1000 {
			t.Fatal(d.Label)
		}
	}
	writeHome(t, home, ".pi/agent/auth.json", `{"anthropic":{"type":"api","key":"k"}}`)
	if c, _ := piDriver.FindCredentials(ctx, host(home, nil, "")); c.Login != nil {
		t.Fatal("api key login is not refreshable")
	}
	writeHome(t, home, ".local/share/opencode/auth.json", `{"openai":{"type":"oauth"}}`)
	c, _ := openCodeDriver.FindCredentials(ctx, host(home, nil, ""))
	if c.Login == nil || c.ExpiresAt != nil {
		t.Fatal(c)
	}
	writeHome(t, home, ".local/share/opencode/auth.json", `{"anthropic":{"type":"oauth","expires":1}}`)
	if c, _ := openCodeDriver.FindCredentials(ctx, host(home, nil, "")); c != nil {
		t.Fatal("a Claude subscription alone is no login for OpenCode")
	}
}

func TestLoginRules(t *testing.T) {
	home := newHome(t)
	writeHome(t, home, ".local/share/opencode/auth.json", `{"anthropic":{"type":"oauth"},"openai":{"type":"oauth"}}`)
	sub, _ := openCodeDriver.FindCredentials(ctx, host(home, nil, ""))
	if err := openCodeDriver.Supports("claude-sonnet-5-5", sub); err == nil || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY or OPENROUTER_API_KEY") {
		t.Fatal(err)
	}
	if err := openCodeDriver.Supports("gpt-6-1-terra", sub); err != nil {
		t.Fatal(err)
	}
	keyed, _ := piDriver.FindCredentials(ctx, host(newHome(t), map[string]string{"OPENROUTER_API_KEY": "or-key"}, ""))
	if err := piDriver.Supports("claude-sonnet-5-5", keyed); err != nil {
		t.Fatal(err)
	}
	if err := piDriver.Supports("gpt-6-1-terra", &types.AgentCredentials{Logins: []string{"anthropic-key"}}); err == nil {
		t.Fatal("gpt without ChatGPT login")
	}
	if err := Drivers[types.ClaudeCode].Supports("gpt-6-1-terra", nil); err == nil {
		t.Fatal("claude code runs only Claude")
	}
	if err := codexDriver.Supports("claude-sonnet-5-5", nil); err == nil {
		t.Fatal("codex runs only OpenAI")
	}
}

func codexChatGPT(exp int64) string {
	auth, _ := json.Marshal(map[string]any{
		"OPENAI_API_KEY": nil,
		"tokens":         map[string]any{"id_token": "id-fake", "access_token": jwt(exp), "refresh_token": "rt-fake", "account_id": "acct-fake"},
		"last_refresh":   "2030-01-01T00:00:00Z",
	})
	return string(auth)
}

func TestChatGPTLoginFromCodex(t *testing.T) {
	exp := int64(1_900_000_000)
	for _, tt := range []struct {
		d        *Driver
		provider string
	}{{openCodeDriver, "openai"}, {piDriver, "openai-codex"}} {
		t.Run(tt.d.Label, func(t *testing.T) {
			home := newHome(t)
			writeHome(t, home, ".codex/auth.json", codexChatGPT(exp))
			creds, _ := tt.d.FindCredentials(ctx, host(home, map[string]string{"ANTHROPIC_API_KEY": "fake"}, ""))
			if creds.Source != "ANTHROPIC_API_KEY, ~/.codex/auth.json (ChatGPT)" || !slices.Equal(creds.Logins, []string{"anthropic-key", "chatgpt"}) {
				t.Fatal(creds.Source, creds.Logins)
			}
			if err := tt.d.Supports("gpt-6-1-terra", creds); err != nil {
				t.Fatal(err)
			}
			gpt := types.CredentialsFor(creds, "gpt-6-1-terra")
			if gpt.Login == nil || gpt.Login.HostPath != filepath.Join(home, ".codex/auth.json") || gpt.Login.BoxPath != gpt.Files[0].Path || *gpt.ExpiresAt != min(exp*1000, time.Date(2030, 1, 9, 0, 0, 0, 0, time.UTC).UnixMilli()) {
				t.Fatal(gpt)
			}
			want := map[string]any{tt.provider: map[string]any{"type": "oauth", "access": jwt(exp), "refresh": "rt-fake", "expires": float64(exp * 1000), "accountId": "acct-fake"}}
			if box := decode(t, gpt.Files[0].Data); !reflect.DeepEqual(box, want) {
				t.Fatal(box)
			}
			claude := types.CredentialsFor(creds, "claude-sonnet-5-5")
			if claude.Login != nil || len(claude.Files) != 0 || claude.Env["ANTHROPIC_API_KEY"] != "fake" || slices.Contains(claude.Logins, "chatgpt") {
				t.Fatal(claude)
			}

			refreshed := mustJSON(map[string]any{tt.provider: map[string]any{"type": "oauth", "access": "at-new", "refresh": "rt-new", "expires": 1, "accountId": "acct-fake"}})
			back := parseObject(gpt.Login.FromBox(refreshed, codexChatGPT(exp)))
			tokens := back["tokens"].(map[string]any)
			if tokens["access_token"] != "at-new" || tokens["refresh_token"] != "rt-new" || tokens["id_token"] != "id-fake" || tokens["account_id"] != "acct-fake" || back["last_refresh"] == "2030-01-01T00:00:00Z" {
				t.Fatal(back)
			}
			if _, ok := back["OPENAI_API_KEY"]; !ok {
				t.Fatal("dropped OPENAI_API_KEY")
			}
			if same := gpt.Login.FromBox(string(gpt.Files[0].Data), codexChatGPT(exp)); same != codexChatGPT(exp) {
				t.Fatal("rewrote an unchanged login")
			}
		})
	}
}

func TestChatGPTLoginFromCodexOnlyWithoutOwnOpenAILogin(t *testing.T) {
	home := newHome(t)
	writeHome(t, home, ".codex/auth.json", codexChatGPT(1_900_000_000))
	keyed, _ := openCodeDriver.FindCredentials(ctx, host(home, map[string]string{"OPENAI_API_KEY": "fake"}, ""))
	if keyed.Source != "OPENAI_API_KEY" || keyed.Login != nil {
		t.Fatal(keyed)
	}
	writeHome(t, home, ".pi/agent/auth.json", `{"openai-codex":{"type":"oauth","access":"a","refresh":"r","expires":1}}`)
	own, _ := piDriver.FindCredentials(ctx, host(home, nil, ""))
	if own.Source != "~/.pi/agent/auth.json" || own.Login.HostPath != filepath.Join(home, ".pi/agent/auth.json") {
		t.Fatal(own)
	}
	moved := newHome(t)
	writeHome(t, moved, "elsewhere/auth.json", codexChatGPT(1_900_000_000))
	c, _ := openCodeDriver.FindCredentials(ctx, host(moved, map[string]string{"CODEX_HOME": filepath.Join(moved, "elsewhere")}, ""))
	if c.Source != "~/elsewhere/auth.json (ChatGPT)" {
		t.Fatal(c.Source)
	}
	writeHome(t, moved, "elsewhere/auth.json", `{"OPENAI_API_KEY":"sk-fake"}`)
	if c, _ := openCodeDriver.FindCredentials(ctx, host(moved, map[string]string{"CODEX_HOME": filepath.Join(moved, "elsewhere")}, "")); c != nil {
		t.Fatal("a Codex API key is not a ChatGPT login")
	}
}

func TestOwnLoginKeepsTheClaudeSubscriptionOnTheHost(t *testing.T) {
	home := newHome(t)
	writeHome(t, home, ".local/share/opencode/auth.json", `{"anthropic":{"type":"oauth","access":"sub","refresh":"sub-r","expires":5},"openai":{"type":"oauth","access":"a","refresh":"r","expires":9000}}`)
	creds, _ := openCodeDriver.FindCredentials(ctx, host(home, nil, ""))
	host := readHostFile(filepath.Join(home, ".local/share/opencode/auth.json"))
	if *creds.Login.Expiry(host) != 9000 {
		t.Fatal("the subscription's expiry counted")
	}
	if box := parseObject(creds.Login.ToBox(host)); box["anthropic"] != nil || box["openai"] == nil {
		t.Fatal(box)
	}
	back := parseObject(creds.Login.FromBox(`{"openai":{"type":"oauth","access":"a2","refresh":"r2","expires":10000}}`, host))
	if back["anthropic"].(map[string]any)["access"] != "sub" || back["openai"].(map[string]any)["access"] != "a2" {
		t.Fatal(back)
	}
}

func TestDefaultModelFollowsTheLogin(t *testing.T) {
	logins := func(l ...string) *types.AgentCredentials { return &types.AgentCredentials{Logins: l} }
	cases := []struct {
		driver *Driver
		creds  *types.AgentCredentials
		want   string
	}{
		{piDriver, logins("chatgpt"), "gpt-6-1-terra"},
		{piDriver, logins("openai-key"), "gpt-6-1-terra"},
		{piDriver, logins("anthropic-key"), "claude-sonnet-5-5"},
		{piDriver, logins("chatgpt", "openrouter-key"), "claude-sonnet-5-5"},
		{piDriver, nil, "claude-sonnet-5-5"},
		{openCodeDriver, logins("chatgpt"), "gpt-6-1-terra"},
		{openCodeDriver, logins("anthropic-key"), "claude-sonnet-5-5"},
		{openCodeDriver, logins("xai-key"), "gpt-6-1-terra"},
		{codexDriver, logins("chatgpt"), "gpt-6-1-terra"},
	}
	for _, c := range cases {
		if got := c.driver.DefaultFor(c.creds); got != c.want {
			t.Errorf("%s with %v: %s, want %s", c.driver.Harness, c.creds, got, c.want)
		}
	}
}
