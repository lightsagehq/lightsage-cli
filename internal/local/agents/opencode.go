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
	OpenCodeConfigPath = docker.BoxHome + "/.config/opencode/opencode.json"
	OpenCodeAuthPath   = docker.BoxHome + "/.local/share/opencode/auth.json"
	OpenCodeMCPPath    = LightsageBoxDir + "/opencode-mcp.json"
	sharedSkillsDir    = docker.BoxWorkdir + "/.agents/skills"
)

// OpenCodeKeyEnvs are the provider API key env vars OpenCode reads.
var OpenCodeKeyEnvs = []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "OPENROUTER_API_KEY", "GEMINI_API_KEY", "GOOGLE_GENERATIVE_AI_API_KEY", "GROQ_API_KEY", "XAI_API_KEY", "DEEPSEEK_API_KEY", "MISTRAL_API_KEY"}

func OpenCodeModel(model string) string {
	if strings.Contains(model, "/") {
		return model
	}
	if v := ModelVendor(model); v != "other" {
		return v + "/" + NativeModel(model)
	}
	return model
}

func OpenCodeConfig(webSearch, noTools bool) string {
	if noTools {
		return mustJSON(map[string]any{"$schema": "https://opencode.ai/config.json", "permission": map[string]string{"*": "deny"}, "websearch": false})
	}
	permission := map[string]string{"*": "allow", "execute": "deny", "question": "deny"}
	var search any = false
	if webSearch {
		search = map[string]string{"provider": "exa"}
	} else {
		permission["websearch"] = "deny"
		permission["webfetch"] = "deny"
	}
	return mustJSON(map[string]any{"$schema": "https://opencode.ai/config.json", "permission": permission, "skills": []string{sharedSkillsDir}, "websearch": search})
}

func OpenCodeMCPJSON(servers []types.MCPServer) string {
	mcp := map[string]any{}
	for _, s := range servers {
		if s.Transport == "stdio" {
			mcp[s.Name] = map[string]any{"type": "local", "command": append([]string{s.Command}, s.Args...), "environment": nonNilMap(s.Env), "enabled": true}
		} else {
			mcp[s.Name] = map[string]any{"type": "remote", "url": s.URL, "headers": nonNilMap(s.Headers), "enabled": true}
		}
	}
	return mustJSON(map[string]any{"mcp": mcp})
}

// authFileCredentials reads an OpenCode or Pi auth.json plus provider keys from the environment. A Claude
// subscription login in the file is left out. Without its own OpenAI login, the agent borrows the ChatGPT
// login from Codex's auth file for OpenAI models, under chatgptProvider.
func authFileCredentials(host types.HostEnv, authFile, boxPath string, keyEnvs []string, chatgptProvider string, ownOpenAI []string) *types.AgentCredentials {
	usable := map[string]any{}
	for k, v := range parseObject(readHostFile(authFile)) {
		if !isSubscription(k, v) {
			usable[k] = v
		}
	}
	env := map[string]string{}
	for _, name := range keyEnvs {
		if v := envValue(host, name); v != "" {
			env[name] = v
		}
	}
	sources := []string{}
	own := &types.AgentCredentials{Env: env, Logins: providerLogins(usable, env)}
	if len(usable) > 0 {
		sources = append(sources, DisplayPath(host, authFile))
		boxAuth := mustJSON(usable)
		own.Files = []types.BoxFile{{Path: boxPath, Data: []byte(boxAuth), Secret: true}}
		if HasOAuthEntries(boxAuth) {
			own.ExpiresAt = OAuthEntriesExpiry(boxAuth)
			own.Login = &types.RefreshableLogin{
				HostPath: authFile, BoxPath: boxPath, ToBox: withoutSubscription, FromBox: withBoxEntries,
				Expiry: func(text string) *int64 { return OAuthEntriesExpiry(withoutSubscription(text)) },
			}
		}
	}
	for _, name := range keyEnvs {
		if _, ok := env[name]; ok {
			sources = append(sources, name)
		}
	}
	own.Source = strings.Join(sources, ", ")

	hasOpenAI := env["OPENAI_API_KEY"] != ""
	for _, p := range ownOpenAI {
		if _, ok := usable[p]; ok {
			hasOpenAI = true
		}
		if entry, _ := usable[p].(map[string]any); own.PlanAuth == "" {
			own.ChatGPTAccount, own.PlanAuth = PlanLookup(entry)
		}
	}
	var chat *types.AgentCredentials
	if !hasOpenAI {
		codexFile := CodexAuthFile(host)
		if codexAuth := readHostFile(codexFile); ChatGPTEntry(codexAuth) != nil {
			static := map[string]any{}
			for k, v := range usable {
				if m, _ := v.(map[string]any); m["type"] != "oauth" {
					static[k] = v
				}
			}
			login := chatgptLogin(codexFile, boxPath, chatgptProvider, static)
			chat = &types.AgentCredentials{
				Source:         strings.Join(append(sources, DisplayPath(host, codexFile)+" (ChatGPT)"), ", "),
				Env:            env,
				Files:          []types.BoxFile{{Path: boxPath, Data: []byte(login.ToBox(codexAuth)), Secret: true}},
				ExpiresAt:      CodexExpiry(codexAuth),
				Login:          login,
				Logins:         append(append([]string{}, own.Logins...), "chatgpt"),
				ChatGPTAccount: ChatGPTAccount(codexAuth),
			}
			chat.ForModel = func(model string) *types.AgentCredentials {
				if ModelVendor(model) == "openai" || strings.HasPrefix(model, chatgptProvider+"/") {
					return chat
				}
				return own
			}
		}
	}
	switch {
	case chat != nil:
		return chat
	case len(usable) == 0 && len(env) == 0:
		return nil
	}
	return own
}

// providerLogins names the logins in an OpenCode or Pi auth file and env: chatgpt for an OpenAI
// OAuth login and <provider>-key for API keys.
func providerLogins(entries map[string]any, env map[string]string) []string {
	logins := []string{}
	for _, provider := range sortedKeys(entries) {
		m, ok := entries[provider].(map[string]any)
		if !ok {
			continue
		}
		oauth := m["type"] == "oauth"
		switch {
		case oauth && (provider == "openai" || provider == "openai-codex"):
			logins = append(logins, "chatgpt")
		case !oauth:
			logins = append(logins, provider+"-key")
		}
	}
	for _, name := range sortedEnvKeys(env) {
		switch name {
		case "ANTHROPIC_API_KEY":
			logins = append(logins, "anthropic-key")
		case "OPENAI_API_KEY":
			logins = append(logins, "openai-key")
		case "OPENROUTER_API_KEY":
			logins = append(logins, "openrouter-key")
		}
	}
	return logins
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slicesSort(keys)
	return keys
}

func hasLogin(creds *types.AgentCredentials, names ...string) bool {
	for _, l := range creds.Logins {
		for _, n := range names {
			if l == n {
				return true
			}
		}
	}
	return false
}

// thirdPartySupports applies the login rules for OpenCode and Pi: a Claude subscription works only in
// Claude Code, so Claude models need an Anthropic or OpenRouter API key; OpenAI models need a ChatGPT
// login or an OpenAI key.
func thirdPartySupports(label string) func(model string, creds *types.AgentCredentials) error {
	return func(model string, creds *types.AgentCredentials) error {
		if creds == nil {
			return fmt.Errorf("not signed in to %s", label)
		}
		if strings.HasPrefix(model, "openrouter/") {
			if !hasLogin(creds, "openrouter-key") {
				return fmt.Errorf("%s needs OPENROUTER_API_KEY for %s", label, model)
			}
			return nil
		}
		switch ModelVendor(model) {
		case "anthropic":
			if !hasLogin(creds, "anthropic-key", "openrouter-key") {
				return fmt.Errorf("%s needs ANTHROPIC_API_KEY or OPENROUTER_API_KEY for Claude models; Anthropic allows a Claude subscription only in Claude Code", label)
			}
		case "openai":
			if !hasLogin(creds, "chatgpt", "openai-key", "openrouter-key") {
				return fmt.Errorf("%s needs a ChatGPT login or OPENAI_API_KEY for %s", label, model)
			}
			return planAllows(model, creds)
		}
		return nil
	}
}

var openCodeDriver = &Driver{
	Harness:        types.OpenCode,
	Label:          "OpenCode",
	DefaultModel:   DefaultModel[types.OpenCode],
	FallbackModels: []string{"claude-sonnet-5-5"},
	SkillsDir:      sharedSkillsDir,
	Adapter:        func(servers []string) types.Adapter { return adapters.NewOpenCode(servers) },
	SignIn:         "Run `codex login` or `opencode auth login` and sign in with ChatGPT, or set OPENAI_API_KEY (Claude models need ANTHROPIC_API_KEY or OPENROUTER_API_KEY)",
	FindCredentials: func(_ context.Context, host types.HostEnv) (*types.AgentCredentials, error) {
		dataHome := envValue(host, "XDG_DATA_HOME")
		if dataHome == "" {
			dataHome = filepath.Join(host.Home, ".local", "share")
		}
		return authFileCredentials(host, filepath.Join(dataHome, "opencode", "auth.json"), OpenCodeAuthPath, OpenCodeKeyEnvs, "openai", []string{"openai"}), nil
	},
	Invocation: func(in types.InvocationInput) types.Invocation {
		search := in.WebSearch && !in.NoTools
		lines := []string{"cd " + ShellQuote(in.Workdir)}
		if !in.NoTools {
			lines = append(lines, fmt.Sprintf("if [ -f %s ]; then export OPENCODE_CONFIG=%s; fi", OpenCodeMCPPath, OpenCodeMCPPath))
		}
		exa, mode := "0", "--auto"
		if search {
			exa = "1"
		}
		if in.NoTools {
			mode = "--pure"
		}
		lines = append(lines, "export OPENCODE_ENABLE_EXA="+exa, "model="+ShellQuote(OpenCodeModel(in.Model)))
		if !strings.Contains(in.Model, "/") && ModelVendor(in.Model) == "anthropic" {
			lines = append(lines, claudeKeyFallback("model="+ShellQuote("openrouter/"+OpenRouterClaude(in.Model))))
		}
		lines = append(lines, strings.Join([]string{"opencode run --format json", mode, `--model "$model"`, "< " + PromptPath}, " "))
		return types.Invocation{Command: strings.Join(lines, "\n"), Files: []types.BoxFile{
			{Path: PromptPath, Data: []byte(in.Prompt)},
			{Path: OpenCodeConfigPath, Data: []byte(OpenCodeConfig(search, in.NoTools))},
		}}
	},
	MCPConfig: func(servers []types.MCPServer, _ string) []types.BoxFile {
		if len(servers) == 0 {
			return nil
		}
		return []types.BoxFile{{Path: OpenCodeMCPPath, Data: []byte(OpenCodeMCPJSON(servers)), Secret: true}}
	},
	Supports: thirdPartySupports("OpenCode"),
}
