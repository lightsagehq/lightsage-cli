package run

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lightsagehq/lightsage-cli/internal/local/agents"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

const (
	planCacheTTL      = 24 * time.Hour
	planFailureTTL    = time.Hour
	planLookupTimeout = 90
	fetchedMark       = "@@lightsage-fetched"
	bundledMark       = "@@lightsage-bundled"
)

// planCommand prints the models OpenAI offers this login, then the list bundled with Codex, which Codex
// also prints when it can't reach OpenAI.
var planCommand = strings.Join([]string{
	"mkdir -p " + agents.CodexHomeInBox,
	"cd /tmp",
	"echo " + fetchedMark,
	"codex debug models",
	"echo",
	"echo " + bundledMark,
	"codex debug models --bundled || true",
}, " && ")

// PlanCache keeps each ChatGPT account's models for a day, so only the first run of the day asks Codex.
type PlanCache struct {
	Path string
	Now  func() time.Time
}

type planEntry struct {
	Models []string  `json:"models"`
	At     time.Time `json:"at"`
}

func DefaultPlanCache() PlanCache {
	dir, err := os.UserCacheDir()
	if err != nil {
		return PlanCache{}
	}
	return PlanCache{Path: filepath.Join(dir, "lightsage", "plan-models.json")}
}

func (c PlanCache) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c PlanCache) entries() map[string]planEntry {
	out := map[string]planEntry{}
	if c.Path == "" {
		return out
	}
	if data, err := os.ReadFile(c.Path); err == nil {
		_ = json.Unmarshal(data, &out)
	}
	return out
}

// get returns an account's models and whether the cache answers for it. A lookup that found nothing is
// kept for an hour, so a machine that can't reach OpenAI doesn't start a box on every command.
func (c PlanCache) get(account string) ([]string, bool) {
	e, ok := c.entries()[account]
	if !ok {
		return nil, false
	}
	if len(e.Models) == 0 {
		return nil, c.now().Sub(e.At) <= planFailureTTL
	}
	return e.Models, c.now().Sub(e.At) <= planCacheTTL
}

func (c PlanCache) put(account string, models []string) {
	if c.Path == "" {
		return
	}
	all := c.entries()
	all[account] = planEntry{Models: models, At: c.now()}
	data, err := json.Marshal(all)
	if err != nil || os.MkdirAll(filepath.Dir(c.Path), 0o700) != nil {
		return
	}
	_ = os.WriteFile(c.Path, data, 0o600)
}

// AddPlanModels sets PlanModels on every detected login that runs OpenAI models on a ChatGPT login, from
// the cache or by asking Codex in a box: with Codex's own login, else with the agent's own ChatGPT login.
// Without Docker, the runtime image or an answer from Codex it changes nothing, and the fixed model list
// applies.
func AddPlanModels(ctx context.Context, runner types.Runner, image string, detected []agents.Detected, cache PlanCache) {
	accounts := []string{}
	lookup := map[string]*types.AgentCredentials{}
	for _, d := range detected {
		c := d.Credentials
		if c == nil || c.ChatGPTAccount == "" {
			continue
		}
		account := c.ChatGPTAccount
		if _, seen := lookup[account]; !seen {
			accounts = append(accounts, account)
			lookup[account] = nil
		}
		switch {
		case d.Harness == types.Codex:
			lookup[account] = c
		case c.PlanAuth != "" && lookup[account] == nil:
			lookup[account] = &types.AgentCredentials{Env: map[string]string{}, ExpiresAt: agents.CodexExpiry(c.PlanAuth),
				Files: []types.BoxFile{{Path: agents.CodexHomeInBox + "/auth.json", Data: []byte(c.PlanAuth), Secret: true}}}
		}
	}
	codex, _ := agents.Get(string(types.Codex))
	for _, account := range accounts {
		models, ok := cache.get(account)
		if !ok {
			creds := lookup[account]
			if creds == nil || codex == nil {
				continue
			}
			var ran bool
			if models, ran = askCodex(ctx, runner, image, codex, creds); ran {
				cache.put(account, models)
			}
		}
		if len(models) == 0 {
			continue
		}
		for _, d := range detected {
			if d.Credentials != nil && d.Credentials.ChatGPTAccount == account {
				d.Credentials.PlanModels = models
			}
		}
	}
}

type lineAdapter struct{}

func (lineAdapter) ID() string { return "lines" }

func (lineAdapter) NewParser() types.Parser { return &lineParser{} }

type lineParser struct{}

func (*lineParser) Push(line string) []types.Event {
	return []types.Event{{Type: "text", Text: line}}
}

func (*lineParser) End() []types.Event { return nil }

// askCodex returns the plan's models, and whether Codex ran and answered, even with nothing usable: only
// then is the answer worth keeping.
func askCodex(ctx context.Context, runner types.Runner, image string, codex *agents.Driver, creds *types.AgentCredentials) ([]string, bool) {
	if runner == nil || runner.Available(ctx) != nil {
		return nil, false
	}
	if checker, ok := runner.(interface {
		HasImage(ctx context.Context, image string) (bool, error)
	}); ok {
		if has, err := checker.HasImage(ctx, image); err != nil || !has {
			return nil, false
		}
	}
	driver := *codex
	driver.Invocation = func(types.InvocationInput) types.Invocation { return types.Invocation{Command: planCommand} }
	driver.Adapter = func([]string) types.Adapter { return lineAdapter{} }
	tracker := NewBoxTracker(runner)
	defer tracker.CloseAll()
	out, err := RunAgentInBox(ctx, AgentRunInput{
		Tracker: tracker, Image: image, Driver: &driver, Credentials: creds,
		Timeout: planLookupTimeout, Labels: map[string]string{"lightsage.role": "plan-models"},
	})
	if err != nil {
		return nil, false
	}
	if out.Error != "" {
		return nil, true
	}
	lines := []string{}
	for _, e := range out.Events {
		lines = append(lines, e.Text)
	}
	return planFromOutput(strings.Join(lines, "\n")), true
}

func planFromOutput(text string) []string {
	_, rest, ok := strings.Cut(text, fetchedMark)
	if !ok {
		return nil
	}
	fetched, bundled, _ := strings.Cut(rest, bundledMark)
	return agents.PlanModels(jsonPart(fetched), jsonPart(bundled))
}

// jsonPart drops Codex's warning lines around the catalog.
func jsonPart(text string) string {
	start, end := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if start < 0 || end < start {
		return ""
	}
	return text[start : end+1]
}
