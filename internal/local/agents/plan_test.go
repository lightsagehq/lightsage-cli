package agents

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

// What `codex debug models` printed in Codex 0.177.4 for a free ChatGPT plan, cut to the fields read.
const freePlanCatalog = `{"models":[
{"slug":"gpt-reserve","visibility":"hide","priority":1},
{"slug":"gpt-6-luna","visibility":"list","priority":2},
{"slug":"gpt-5.6-terra","visibility":"hide","priority":3},
{"slug":"gpt-5.6-luna","visibility":"list","priority":4},
{"slug":"codex-auto-review","visibility":"hide","priority":5}]}`

func bundledCatalog() string {
	models := []map[string]any{}
	for i, s := range []string{"gpt-6.3-astra", "gpt-6.2-sol", "gpt-6.2-astra", "gpt-6-astra", "gpt-6.1-sol", "gpt-6.1-terra", "gpt-6-sol", "gpt-6-luna", "gpt-5.6-sol", "gpt-5.6-terra", "gpt-5.6-luna", "gpt-5.5", "codex-auto-review"} {
		models = append(models, map[string]any{"slug": s, "visibility": "list", "priority": i})
	}
	data, _ := json.Marshal(map[string]any{"models": models})
	return string(data)
}

func TestModelID(t *testing.T) {
	for native, want := range map[string]string{"gpt-6.1-terra": "gpt-6-1-terra", "gpt-6-luna": "gpt-6-luna", "gpt-5.5": "gpt-5-5", "gpt-6.3-astra": "gpt-6-3-astra"} {
		if got := ModelID(native); got != want || NativeModel(got) != native {
			t.Errorf("%s: %s", native, got)
		}
	}
}

func TestPlanModels(t *testing.T) {
	got := PlanModels(freePlanCatalog, bundledCatalog())
	if want := []string{"gpt-6-luna", "gpt-5-6-luna", "gpt-5-6-terra"}; !slices.Equal(got, want) {
		t.Fatalf("listed models by priority, then hidden ones Lightsage knows: %v", got)
	}
	newRelease := strings.Replace(freePlanCatalog, `"gpt-6-luna"`, `"gpt-7.0-nova"`, 1)
	if got := PlanModels(newRelease, bundledCatalog()); got[0] != "gpt-7-0-nova" {
		t.Fatalf("a listed model this CLI doesn't know is offered: %v", got)
	}
	if got := PlanModels(bundledCatalog(), bundledCatalog()); got != nil {
		t.Fatal("the bundled list means Codex couldn't ask OpenAI", got)
	}
	if PlanModels("WARNING: no catalog", bundledCatalog()) != nil || PlanModels(`{"models":[]}`, "") != nil {
		t.Fatal("no list")
	}
}

func idToken(plan string) string {
	claims, _ := json.Marshal(map[string]any{"https://api.openai.com/auth": map[string]string{"chatgpt_plan_type": plan}})
	return "h." + base64.RawURLEncoding.EncodeToString(claims) + ".s"
}

func TestChatGPTAccountChangesWithThePlan(t *testing.T) {
	auth := func(plan string) string {
		data, _ := json.Marshal(map[string]any{"tokens": map[string]any{"id_token": idToken(plan), "access_token": "a", "refresh_token": "r", "account_id": "acct-fake"}})
		return string(data)
	}
	free, plus := ChatGPTAccount(auth("free")), ChatGPTAccount(auth("plus"))
	if free == "" || free == plus || free != ChatGPTAccount(auth("free")) || strings.Contains(free, "acct") {
		t.Fatal(free, plus)
	}
	if ChatGPTAccount(`{"OPENAI_API_KEY":"sk-fake"}`) != "" {
		t.Fatal("an API key has no plan")
	}
}

func TestChatGPTLoginsNameTheirAccount(t *testing.T) {
	home := newHome(t)
	writeHome(t, home, ".codex/auth.json", codexChatGPT(1_900_000_000))
	account := ChatGPTAccount(codexChatGPT(1_900_000_000))
	for _, d := range []*Driver{codexDriver, openCodeDriver, piDriver} {
		if creds, _ := d.FindCredentials(ctx, host(home, nil, "")); creds.ChatGPTAccount != account {
			t.Errorf("%s: %q", d.Harness, creds.ChatGPTAccount)
		}
	}
	keyed, _ := openCodeDriver.FindCredentials(ctx, host(home, map[string]string{"OPENAI_API_KEY": "fake"}, ""))
	if keyed.ChatGPTAccount != "" {
		t.Fatal("OpenCode on its own key doesn't use the ChatGPT plan")
	}
}

func TestThePlanDecidesWhichOpenAIModelsRun(t *testing.T) {
	plan := []string{"gpt-6-luna", "gpt-5-6-luna", "gpt-5-6-terra"}
	free := func(l ...string) *types.AgentCredentials {
		return &types.AgentCredentials{Logins: l, ChatGPTAccount: "acct", PlanModels: plan}
	}
	cases := []struct {
		driver *Driver
		creds  *types.AgentCredentials
		want   string
	}{
		{codexDriver, free("chatgpt"), "gpt-6-luna"},
		{openCodeDriver, free("chatgpt"), "gpt-6-luna"},
		{piDriver, free("chatgpt"), "gpt-6-luna"},
		{piDriver, free("anthropic-key", "chatgpt"), "claude-sonnet-5-5"},
		{codexDriver, &types.AgentCredentials{Logins: []string{"chatgpt"}, PlanModels: []string{"gpt-6-1-terra", "gpt-6-luna"}}, "gpt-6-1-terra"},
	}
	for _, c := range cases {
		if got := c.driver.DefaultFor(c.creds); got != c.want {
			t.Errorf("%s with %v: %s, want %s", c.driver.Harness, c.creds.Logins, got, c.want)
		}
	}
	err := codexDriver.Supports("gpt-6-1-terra", free("chatgpt"))
	if err == nil || err.Error() != "gpt-6-1-terra isn't on the ChatGPT plan of this login; it can run gpt-6-luna, gpt-5-6-luna, gpt-5-6-terra" {
		t.Fatal(err)
	}
	if err := piDriver.Supports("gpt-6-1-terra", free("chatgpt")); err == nil {
		t.Fatal("Pi on the same login has the same plan")
	}
	if err := piDriver.Supports("claude-sonnet-5-5", free("anthropic-key", "chatgpt")); err != nil {
		t.Fatal("the plan only covers OpenAI models", err)
	}
	if err := openCodeDriver.Supports("openai/gpt-6.1-terra", free("chatgpt")); err != nil {
		t.Fatal("a provider/model the user names is theirs to pick", err)
	}
	if err := codexDriver.Supports("gpt-6-1-terra", &types.AgentCredentials{Logins: []string{"chatgpt"}}); err != nil {
		t.Fatal("an unknown plan keeps the fixed list", err)
	}
}

func accessToken(account, plan string, exp int64) string {
	claims, _ := json.Marshal(map[string]any{"exp": exp, "https://api.openai.com/auth": map[string]string{"chatgpt_plan_type": plan, "chatgpt_account_id": account}})
	return "h." + base64.RawURLEncoding.EncodeToString(claims) + ".s"
}

func TestAnAgentsOwnChatGPTLoginCanBeAskedAboutItsPlan(t *testing.T) {
	entry := map[string]any{"type": "oauth", "access": accessToken("acct-fake", "free", 1_900_000_000), "refresh": "keep-me", "accountId": "acct-fake"}
	account, auth := PlanLookup(entry)
	codex, _ := json.Marshal(map[string]any{"tokens": map[string]any{"id_token": idToken("free"), "account_id": "acct-fake"}})
	if account == "" || account != ChatGPTAccount(string(codex)) {
		t.Fatal("the same account and plan should share one name, so Codex's lookup and the agent's share a cache entry", account)
	}
	tokens, _ := parseObject(auth)["tokens"].(map[string]any)
	if tokens["access_token"] != entry["access"] || tokens["refresh_token"] != "" || strings.Contains(auth, "keep-me") {
		t.Fatal("the lookup gets the access token only, so it can't rotate the agent's refresh token", auth)
	}
	if a, _ := PlanLookup(map[string]any{"type": "api", "key": "sk-fake"}); a != "" {
		t.Fatal("an API key has no plan")
	}

	home := newHome(t)
	writeHome(t, home, ".local/share/opencode/auth.json", `{"openai":`+string(must(json.Marshal(entry)))+`}`)
	writeHome(t, home, ".pi/agent/auth.json", `{"openai-codex":`+string(must(json.Marshal(entry)))+`}`)
	for _, d := range []*Driver{openCodeDriver, piDriver} {
		creds, _ := d.FindCredentials(ctx, host(home, nil, ""))
		got, _ := parseObject(creds.PlanAuth)["tokens"].(map[string]any)
		if creds.ChatGPTAccount != account || got["access_token"] != entry["access"] || got["refresh_token"] != "" {
			t.Errorf("%s: %q %q", d.Harness, creds.ChatGPTAccount, creds.PlanAuth)
		}
	}
}

func must(b []byte, _ error) []byte { return b }
