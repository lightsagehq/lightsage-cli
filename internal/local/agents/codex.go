package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/lightsagehq/lightsage-cli/internal/local/adapters"
	"github.com/lightsagehq/lightsage-cli/internal/local/runner/docker"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

const (
	CodexHomeInBox      = docker.BoxHome + "/.codex"
	CodexBaseConfigPath = LightsageBoxDir + "/codex-config.toml"
	CodexMCPPath        = LightsageBoxDir + "/codex-mcp.toml"
)

func toml(v string) string {
	data, _ := json.Marshal(v)
	return string(data)
}

func tomlArray(values []string) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = toml(v)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

var bareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func tomlKey(k string) string {
	if bareKey.MatchString(k) {
		return k
	}
	return toml(k)
}

func tomlTable(header string, values map[string]string) []string {
	if len(values) == 0 {
		return nil
	}
	lines := []string{"[" + header + "]"}
	for _, k := range sortedEnvKeys(values) {
		lines = append(lines, tomlKey(k)+" = "+toml(values[k]))
	}
	return lines
}

func CodexMCPToml(servers []types.MCPServer) string {
	lines := []string{}
	for _, s := range servers {
		table := "mcp_servers." + tomlKey(s.Name)
		lines = append(lines, "", "["+table+"]")
		if s.Transport == "stdio" {
			lines = append(lines, "command = "+toml(s.Command), "args = "+tomlArray(s.Args))
			lines = append(lines, tomlTable(table+".env", s.Env)...)
		} else {
			lines = append(lines, "url = "+toml(s.URL))
			lines = append(lines, tomlTable(table+".http_headers", s.Headers)...)
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

// CodexToolFeatures are the Codex features that give the model a tool; the judge runs with all of them off.
var CodexToolFeatures = []string{"shell_tool", "unified_exec", "apps", "plugins", "browser_use", "browser_use_external", "in_app_browser", "computer_use", "image_generation", "multi_agent", "view_image", "tool_suggest"}

func CodexBaseConfig(model string, webSearch bool, workdir string, noTools bool) string {
	search, sandbox := "disabled", "danger-full-access"
	if webSearch {
		search = "live"
	}
	if noTools {
		sandbox = "read-only"
	}
	return strings.Join([]string{
		"model = " + toml(NativeModel(model)),
		"web_search = " + toml(search),
		`approval_policy = "never"`,
		"sandbox_mode = " + toml(sandbox),
		"",
		"[projects." + toml(workdir) + "]",
		`trust_level = "trusted"`,
		"",
	}, "\n")
}

func openAILogins(text string) []string {
	if CodexHasTokens(text) {
		return []string{"chatgpt"}
	}
	return []string{"openai-key"}
}

var codexDriver = &Driver{
	Harness:      types.Codex,
	Label:        "Codex",
	DefaultModel: DefaultModel[types.Codex],
	SkillsDir:    docker.BoxWorkdir + "/.agents/skills",
	Adapter:      func([]string) types.Adapter { return adapters.Codex },
	SignIn:       "Run `codex login` and sign in with ChatGPT",
	FindCredentials: func(_ context.Context, host types.HostEnv) (*types.AgentCredentials, error) {
		authFile := CodexAuthFile(host)
		if auth := readHostFile(authFile); strings.TrimSpace(auth) != "" {
			boxPath := CodexHomeInBox + "/auth.json"
			creds := &types.AgentCredentials{Source: DisplayPath(host, authFile), Env: map[string]string{}, Files: []types.BoxFile{{Path: boxPath, Data: []byte(auth), Secret: true}}, Logins: openAILogins(auth)}
			if CodexHasTokens(auth) {
				creds.ChatGPTAccount = ChatGPTAccount(auth)
				creds.ExpiresAt = CodexExpiry(auth)
				creds.Login = &types.RefreshableLogin{HostPath: authFile, BoxPath: boxPath, Expiry: CodexExpiry}
			}
			return creds, nil
		}
		source := "CODEX_API_KEY"
		key := envValue(host, "CODEX_API_KEY")
		if key == "" {
			source, key = "OPENAI_API_KEY", envValue(host, "OPENAI_API_KEY")
		}
		if key == "" {
			return nil, nil
		}
		return &types.AgentCredentials{Source: source, Env: map[string]string{"OPENAI_API_KEY": key, "CODEX_API_KEY": key}, Logins: []string{"openai-key"}}, nil
	},
	Invocation: func(in types.InvocationInput) types.Invocation {
		mode := []string{"--dangerously-bypass-approvals-and-sandbox"}
		config := fmt.Sprintf("(umask 077; cat %s $( [ -f %s ] && echo %s ) > %s/config.toml)", CodexBaseConfigPath, CodexMCPPath, CodexMCPPath, CodexHomeInBox)
		if in.NoTools {
			mode = []string{"--sandbox read-only --ignore-rules"}
			for _, f := range CodexToolFeatures {
				mode = append(mode, "--disable "+f)
			}
			config = fmt.Sprintf("(umask 077; cat %s > %s/config.toml)", CodexBaseConfigPath, CodexHomeInBox)
		}
		run := append([]string{"codex exec --json --ephemeral --skip-git-repo-check"}, mode...)
		run = append(run, "--cd "+ShellQuote(in.Workdir), "--model "+ShellQuote(NativeModel(in.Model)), "< "+PromptPath)
		cmd := strings.Join([]string{"mkdir -p " + CodexHomeInBox, config, "cd " + ShellQuote(in.Workdir), strings.Join(run, " ")}, "\n")
		return types.Invocation{Command: cmd, Files: []types.BoxFile{
			{Path: PromptPath, Data: []byte(in.Prompt)},
			{Path: CodexBaseConfigPath, Data: []byte(CodexBaseConfig(in.Model, in.WebSearch && !in.NoTools, in.Workdir, in.NoTools))},
		}}
	},
	MCPConfig: func(servers []types.MCPServer, _ string) []types.BoxFile {
		if len(servers) == 0 {
			return nil
		}
		return []types.BoxFile{{Path: CodexMCPPath, Data: []byte(CodexMCPToml(servers)), Secret: true}}
	},
	Supports: func(model string, creds *types.AgentCredentials) error {
		if ModelVendor(model) != "openai" {
			return fmt.Errorf("Codex runs OpenAI models only, not %s", model)
		}
		return planAllows(model, creds)
	},
}
