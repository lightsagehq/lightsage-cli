package agents

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/lightsagehq/lightsage-cli/internal/local/adapters"
	"github.com/lightsagehq/lightsage-cli/internal/local/runner/docker"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

const (
	PiAgentDir = docker.BoxHome + "/.pi/agent"
	PiAuthPath = PiAgentDir + "/auth.json"
	PiMCPPath  = PiAgentDir + "/mcp.json"
)

var PiKeyEnvs = []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "OPENROUTER_API_KEY", "GEMINI_API_KEY"}

var piWebTools = []string{"web_search", "fetch_content", "get_search_content"}

func PiMCPJSON(servers []types.MCPServer) string {
	mcp := map[string]any{}
	for _, s := range servers {
		if s.Transport == "stdio" {
			mcp[s.Name] = map[string]any{"command": s.Command, "args": nonNil(s.Args), "env": nonNilMap(s.Env), "exposure": "direct"}
		} else {
			mcp[s.Name] = map[string]any{"url": s.URL, "headers": nonNilMap(s.Headers), "exposure": "direct"}
		}
	}
	return mustJSON(map[string]any{"mcpServers": mcp})
}

// PiProviderScript is shell that picks Pi's provider for the model from what the user signed in with.
func PiProviderScript(model string) string {
	if strings.Contains(model, "/") {
		provider, _, _ := strings.Cut(model, "/")
		return "provider=" + ShellQuote(provider)
	}
	switch ModelVendor(model) {
	case "anthropic":
		return "provider=anthropic\n" + claudeKeyFallback("provider=openrouter/anthropic")
	case "openai":
		return strings.Join([]string{
			"provider=openai-codex",
			fmt.Sprintf(`if [ -n "${OPENAI_API_KEY:-}" ] || { [ -f %s ] && jq -e 'has("openai")' %s >/dev/null 2>&1; }; then provider=openai; fi`, PiAuthPath, PiAuthPath),
		}, "\n")
	}
	return "provider=" + ShellQuote(model)
}

var piDriver = &Driver{
	Harness:        types.Pi,
	Label:          "Pi",
	DefaultModel:   DefaultModel[types.Pi],
	FallbackModels: []string{"gpt-6-1-terra"},
	SkillsDir:      PiAgentDir + "/skills",
	Adapter:        func([]string) types.Adapter { return adapters.Pi },
	SignIn:         "Run `codex login`, or `pi` and /login, with ChatGPT, or set OPENAI_API_KEY (Claude models need ANTHROPIC_API_KEY or OPENROUTER_API_KEY)",
	FindCredentials: func(_ context.Context, host types.HostEnv) (*types.AgentCredentials, error) {
		dir := envValue(host, "PI_CODING_AGENT_DIR")
		if dir == "" {
			dir = filepath.Join(host.Home, ".pi", "agent")
		}
		return authFileCredentials(host, filepath.Join(dir, "auth.json"), PiAuthPath, PiKeyEnvs, "openai-codex", []string{"openai", "openai-codex"}), nil
	},
	Invocation: func(in types.InvocationInput) types.Invocation {
		id := NativeModel(in.Model)
		if i := strings.Index(in.Model, "/"); i >= 0 {
			id = in.Model[i+1:]
		}
		parts := []string{"pi --mode json --no-session", `--model "$provider"/` + ShellQuote(id)}
		if in.NoTools {
			parts = append(parts, "--no-tools --no-extensions --no-mcp --no-skills --no-context-files")
		} else {
			// Without it Pi ignores the skills in the workspace: nobody is there to trust the folder.
			parts = append(parts, "--approve")
			if !in.WebSearch {
				parts = append(parts, "--exclude-tools "+strings.Join(piWebTools, ","))
			}
		}
		parts = append(parts, "< "+PromptPath)
		cmd := strings.Join([]string{"cd " + ShellQuote(in.Workdir), PiProviderScript(in.Model), strings.Join(parts, " ")}, "\n")
		return types.Invocation{Command: cmd, Files: []types.BoxFile{{Path: PromptPath, Data: []byte(in.Prompt)}}}
	},
	MCPConfig: func(servers []types.MCPServer, _ string) []types.BoxFile {
		if len(servers) == 0 {
			return nil
		}
		return []types.BoxFile{{Path: PiMCPPath, Data: []byte(PiMCPJSON(servers)), Secret: true}}
	},
	Supports: thirdPartySupports("Pi"),
}
