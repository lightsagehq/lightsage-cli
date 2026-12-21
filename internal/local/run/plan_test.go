package run

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lightsagehq/lightsage-cli/internal/local/agents"
	"github.com/lightsagehq/lightsage-cli/internal/local/testutil"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

const freePlan = `{"models":[{"slug":"gpt-reserve","visibility":"hide","priority":1},{"slug":"gpt-6-luna","visibility":"list","priority":2},{"slug":"gpt-5.6-luna","visibility":"list","priority":4}]}`

const bundled = `{"models":[{"slug":"gpt-6.1-terra","visibility":"list","priority":1},{"slug":"gpt-6-luna","visibility":"list","priority":2}]}`

func planOutput(fetched string) string {
	return strings.Join([]string{fetchedMark, "WARNING: proceeding, even though we could not create PATH aliases", fetched, "", bundledMark, bundled}, "\n")
}

func chatGPTLogins() []agents.Detected {
	creds := func(h types.Harness, logins ...string) *types.AgentCredentials {
		return &types.AgentCredentials{Source: "~/.codex/auth.json", Logins: logins, ChatGPTAccount: "acct-1",
			Files: []types.BoxFile{{Path: agents.CodexHomeInBox + "/auth.json", Data: []byte(`{"tokens":{}}`), Secret: true}}}
	}
	return []agents.Detected{
		{Harness: types.ClaudeCode, Driver: agents.Drivers[types.ClaudeCode], Credentials: &types.AgentCredentials{Logins: []string{"claude-subscription"}}},
		{Harness: types.Codex, Driver: agents.Drivers[types.Codex], Credentials: creds(types.Codex, "chatgpt")},
		{Harness: types.Pi, Driver: agents.Drivers[types.Pi], Credentials: creds(types.Pi, "chatgpt")},
	}
}

func codexAnswers(fetched string) *testutil.FakeRunner {
	return &testutil.FakeRunner{Handler: func(cmd string, _ *testutil.FakeBox) (types.RunOutput, bool) {
		if cmd == planCommand {
			return types.RunOutput{Text: planOutput(fetched)}, true
		}
		return types.RunOutput{}, false
	}}
}

func TestAddPlanModelsAsksCodexOnceADay(t *testing.T) {
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	cache := PlanCache{Path: filepath.Join(t.TempDir(), "lightsage", "plan-models.json"), Now: func() time.Time { return now }}
	r := codexAnswers(freePlan)
	found := chatGPTLogins()
	AddPlanModels(context.Background(), r, "image", found, cache)
	want := []string{"gpt-6-luna", "gpt-5-6-luna"}
	if !slices.Equal(found[1].Credentials.PlanModels, want) || !slices.Equal(found[2].Credentials.PlanModels, want) || found[0].Credentials.PlanModels != nil {
		t.Fatal(found[1].Credentials.PlanModels, found[2].Credentials.PlanModels, found[0].Credentials.PlanModels)
	}
	box := r.Boxes[0]
	if box.Spec.Labels["lightsage.role"] != "plan-models" || box.Puts[0].Path != agents.CodexHomeInBox+"/auth.json" || box.Closed != 1 {
		t.Fatal(box.Spec.Labels, box.Puts, box.Closed)
	}
	if info, err := os.Stat(cache.Path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal(info, err)
	}

	again := chatGPTLogins()
	AddPlanModels(context.Background(), nil, "image", again, cache)
	if !slices.Equal(again[1].Credentials.PlanModels, want) {
		t.Fatal("the cached list wasn't used")
	}
	now = now.Add(25 * time.Hour)
	later := chatGPTLogins()
	AddPlanModels(context.Background(), codexAnswers(strings.Replace(freePlan, "gpt-6-luna", "gpt-6.1-terra", 1)), "image", later, cache)
	if later[1].Credentials.PlanModels[0] != "gpt-6-1-terra" {
		t.Fatal("a day-old list was used", later[1].Credentials.PlanModels)
	}
	var saved map[string]planEntry
	data, _ := os.ReadFile(cache.Path)
	if json.Unmarshal(data, &saved) != nil || len(saved) != 1 || saved["acct-1"].Models[0] != "gpt-6-1-terra" {
		t.Fatal(string(data))
	}
}

func TestAddPlanModelsKeepsTheFixedListWhenCodexCantSay(t *testing.T) {
	cases := map[string]*testutil.FakeRunner{
		"no Docker":         {Unavailable: "Docker isn't running"},
		"no image":          {MissingImage: true},
		"the bundled list":  codexAnswers(bundled),
		"no list":           codexAnswers("error: not signed in"),
		"codex exits non-0": {Handler: func(string, *testutil.FakeBox) (types.RunOutput, bool) { return types.RunOutput{ExitCode: 1}, true }},
	}
	for name, r := range cases {
		cache := PlanCache{Path: filepath.Join(t.TempDir(), "plan-models.json")}
		found := chatGPTLogins()
		AddPlanModels(context.Background(), r, "image", found, cache)
		if found[1].Credentials.PlanModels != nil {
			t.Errorf("%s: %v", name, found[1].Credentials.PlanModels)
		}
		// Codex ran but couldn't say: kept for an hour. Docker or the image missing: nothing ran, nothing kept.
		_, err := os.Stat(cache.Path)
		if ran := r.Unavailable == "" && !r.MissingImage; ran != (err == nil) {
			t.Errorf("%s: cached = %v", name, err == nil)
		}
	}
	apiKey := []agents.Detected{{Harness: types.Codex, Driver: agents.Drivers[types.Codex], Credentials: &types.AgentCredentials{Logins: []string{"openai-key"}}}}
	r := codexAnswers(freePlan)
	AddPlanModels(context.Background(), r, "image", apiKey, PlanCache{})
	if len(r.Boxes) != 0 || apiKey[0].Credentials.PlanModels != nil {
		t.Fatal("an API key has no ChatGPT plan to ask about")
	}
}

func TestAFailedLookupWaitsAnHour(t *testing.T) {
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	cache := PlanCache{Path: filepath.Join(t.TempDir(), "plan-models.json"), Now: func() time.Time { return now }}
	offline := codexAnswers(bundled)
	AddPlanModels(context.Background(), offline, "image", chatGPTLogins(), cache)
	AddPlanModels(context.Background(), offline, "image", chatGPTLogins(), cache)
	if len(offline.Boxes) != 1 {
		t.Fatalf("asked Codex %d times within the hour", len(offline.Boxes))
	}
	now = now.Add(61 * time.Minute)
	found := chatGPTLogins()
	AddPlanModels(context.Background(), codexAnswers(freePlan), "image", found, cache)
	if found[1].Credentials.PlanModels[0] != "gpt-6-luna" {
		t.Fatal("asked again after an hour", found[1].Credentials.PlanModels)
	}
}

func TestOpenCodesOwnChatGPTLoginIsAskedAbout(t *testing.T) {
	planAuth := `{"tokens":{"access_token":"a","refresh_token":"","account_id":"acct-2"}}`
	found := []agents.Detected{{Harness: types.OpenCode, Driver: agents.Drivers[types.OpenCode],
		Credentials: &types.AgentCredentials{Logins: []string{"chatgpt"}, ChatGPTAccount: "acct-2", PlanAuth: planAuth}}}
	r := codexAnswers(freePlan)
	AddPlanModels(context.Background(), r, "image", found, PlanCache{})
	if !slices.Equal(found[0].Credentials.PlanModels, []string{"gpt-6-luna", "gpt-5-6-luna"}) {
		t.Fatal(found[0].Credentials.PlanModels)
	}
	if puts := r.Boxes[0].Puts; len(puts) != 1 || puts[0].Path != agents.CodexHomeInBox+"/auth.json" || puts[0].Data != planAuth || !puts[0].Secret {
		t.Fatal(puts)
	}
}
