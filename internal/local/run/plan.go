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

func (c PlanCache) get(account string) ([]string, bool) {
	e, ok := c.entries()[account]
	if !ok || len(e.Models) == 0 || c.now().Sub(e.At) > planCacheTTL {
		return nil, false
	}
	return e.Models, true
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

// AddPlanModels sets PlanModels on every detected login that runs OpenAI models on Codex's ChatGPT login,
// from the cache or by asking Codex in a box. Without Docker, the runtime image or an answer from Codex
// it changes nothing, and the fixed model list applies.
func AddPlanModels(ctx context.Context, runner types.Runner, image string, detected []agents.Detected, cache PlanCache) {
	var codex *agents.Detected
	for i := range detected {
		if detected[i].Harness == types.Codex && detected[i].Credentials != nil && detected[i].Credentials.ChatGPTAccount != "" {
			codex = &detected[i]
		}
	}
	if codex == nil {
		return
	}
	account := codex.Credentials.ChatGPTAccount
	models, ok := cache.get(account)
	if !ok {
		if models = askCodex(ctx, runner, image, *codex); models == nil {
			return
		}
		cache.put(account, models)
	}
	for _, d := range detected {
		if d.Credentials != nil && d.Credentials.ChatGPTAccount == account {
			d.Credentials.PlanModels = models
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

func askCodex(ctx context.Context, runner types.Runner, image string, codex agents.Detected) []string {
	if runner == nil || runner.Available(ctx) != nil {
		return nil
	}
	if checker, ok := runner.(interface {
		HasImage(ctx context.Context, image string) (bool, error)
	}); ok {
		if has, err := checker.HasImage(ctx, image); err != nil || !has {
			return nil
		}
	}
	driver := *codex.Driver
	driver.Invocation = func(types.InvocationInput) types.Invocation { return types.Invocation{Command: planCommand} }
	driver.Adapter = func([]string) types.Adapter { return lineAdapter{} }
	tracker := NewBoxTracker(runner)
	defer tracker.CloseAll()
	out, err := RunAgentInBox(ctx, AgentRunInput{
		Tracker: tracker, Image: image, Driver: &driver, Credentials: codex.Credentials,
		Timeout: planLookupTimeout, Labels: map[string]string{"lightsage.role": "plan-models"},
	})
	if err != nil || out.Error != "" {
		return nil
	}
	lines := []string{}
	for _, e := range out.Events {
		lines = append(lines, e.Text)
	}
	return planFromOutput(strings.Join(lines, "\n"))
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
