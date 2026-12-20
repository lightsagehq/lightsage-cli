package agents

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

// Driver knows how to find one agent's login, run it headless in a box and read its output.
type Driver struct {
	Harness      types.Harness
	Label        string
	DefaultModel string
	// FallbackModels are tried in order when the login can't run DefaultModel.
	FallbackModels []string
	SkillsDir      string
	Adapter        func(mcpServers []string) types.Adapter
	// FindCredentials returns nil when the user isn't signed in to this agent here.
	FindCredentials func(ctx context.Context, host types.HostEnv) (*types.AgentCredentials, error)
	Invocation      func(in types.InvocationInput) types.Invocation
	MCPConfig       func(servers []types.MCPServer, workdir string) []types.BoxFile
	// Supports says why these credentials can't run model, or nil when they can.
	Supports func(model string, creds *types.AgentCredentials) error
	// SignIn tells the user how to sign in.
	SignIn string
}

// DefaultFor is the default model for this login: DefaultModel when the login can run it, else the
// first fallback it can run, else the model Codex picks for the login's ChatGPT plan, else DefaultModel.
func (d *Driver) DefaultFor(creds *types.AgentCredentials) string {
	if d.Supports == nil || creds == nil {
		return d.DefaultModel
	}
	candidates := append([]string{d.DefaultModel}, d.FallbackModels...)
	if len(creds.PlanModels) > 0 {
		candidates = append(candidates, creds.PlanModels[0])
	}
	for _, m := range candidates {
		if d.Supports(m, creds) == nil {
			return m
		}
	}
	return d.DefaultModel
}

var Drivers = map[types.Harness]*Driver{}

func init() {
	Drivers[types.ClaudeCode] = NewClaudeCode(nil)
	Drivers[types.Codex] = codexDriver
	Drivers[types.OpenCode] = openCodeDriver
	Drivers[types.Pi] = piDriver
}

// Get returns the driver for an agent ID (`codex:gpt-6-1-terra`) or a bare harness (`codex`).
func Get(agent string) (*Driver, error) {
	h := types.Harness(agent)
	if !IsHarness(agent) {
		ref, ok := ParseID(agent)
		if !ok {
			return nil, fmt.Errorf("Unknown agent: %s", agent)
		}
		h = ref.Harness
	}
	return Drivers[h], nil
}

func HostFromProcess() types.HostEnv {
	env := map[string]string{}
	for _, kv := range os.Environ() {
		for i := 0; i < len(kv); i++ {
			if kv[i] == '=' {
				env[kv[:i]] = kv[i+1:]
				break
			}
		}
	}
	home, _ := os.UserHomeDir()
	return types.HostEnv{Home: home, Platform: runtime.GOOS, Env: env}
}

type Detected struct {
	Harness     types.Harness
	Driver      *Driver
	Credentials *types.AgentCredentials
}

// Detect lists the agents the user is signed in to on this machine. It reads only the user's own logins and keys.
func Detect(ctx context.Context, host types.HostEnv, drivers map[types.Harness]*Driver) []Detected {
	if drivers == nil {
		drivers = Drivers
	}
	out := []Detected{}
	for _, h := range Harnesses {
		d := drivers[h]
		if d == nil {
			continue
		}
		creds, err := d.FindCredentials(ctx, host)
		if err == nil && creds != nil {
			out = append(out, Detected{Harness: h, Driver: d, Credentials: creds})
		}
	}
	return out
}

// SkillFiles copies a host Skill folder (the one with SKILL.md) into the agent's skills dir in the box.
func SkillFiles(d *Driver, skillDir, name string) ([]types.BoxFile, error) {
	if name == "" {
		name = filepath.Base(skillDir)
	}
	files := []types.BoxFile{}
	err := filepath.WalkDir(skillDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && (entry.Name() == ".git" || entry.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(skillDir, path)
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files = append(files, types.BoxFile{Path: d.SkillsDir + "/" + name + "/" + filepath.ToSlash(rel), Data: data})
		return nil
	})
	return files, err
}

var ErrLoginMismatch = errors.New("login can't run this model")
