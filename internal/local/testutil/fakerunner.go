package testutil

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/lightsagehq/lightsage-cli/internal/local/adapters"
	"github.com/lightsagehq/lightsage-cli/internal/local/agents"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

const ReplayPath = "/home/node/.lightsage/replay.jsonl"

type PutRecord struct {
	Path   string
	Data   string
	Secret bool
}

// Handler answers a command in a fake box; ok false falls back to the default behaviour.
type Handler func(command string, box *FakeBox) (out types.RunOutput, ok bool)

// FakeBox keeps files in memory and plays back `cat <file>`, and a handler's output, line by line; every
// other command succeeds.
// Closing it removes its files, as removing a container does.
type FakeBox struct {
	id       string
	Spec     types.BoxSpec
	handler  Handler
	mu       sync.Mutex
	Files    map[string]string
	Puts     []PutRecord
	Commands []string
	Closed   int
}

var catPattern = regexp.MustCompile(`^cat (\S+)$`)

func (b *FakeBox) ID() string { return b.id }

func (b *FakeBox) Run(_ context.Context, command string, opts types.RunOptions) (types.RunOutput, error) {
	b.mu.Lock()
	b.Commands = append(b.Commands, command)
	b.mu.Unlock()
	if b.handler != nil {
		if out, ok := b.handler(command, b); ok {
			if opts.OnLine != nil {
				for _, line := range strings.Split(out.Text, "\n") {
					if line != "" {
						opts.OnLine(line, "stdout")
					}
				}
			}
			return out, nil
		}
	}
	if m := catPattern.FindStringSubmatch(command); m != nil {
		text := b.File(m[1])
		for _, line := range strings.Split(text, "\n") {
			if line != "" && opts.OnLine != nil {
				opts.OnLine(line, "stdout")
			}
		}
		return types.RunOutput{Text: text}, nil
	}
	return types.RunOutput{}, nil
}

func (b *FakeBox) File(path string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Files[path]
}

func (b *FakeBox) SetFile(path, data string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.Files[path] = data
}

func (b *FakeBox) Put(_ context.Context, path string, data []byte, secret bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.Files[path] = string(data)
	b.Puts = append(b.Puts, PutRecord{Path: path, Data: string(data), Secret: secret})
	return nil
}

func (b *FakeBox) Get(_ context.Context, path string) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	text, ok := b.Files[path]
	if !ok {
		return nil, fmt.Errorf("%w: %s", types.ErrBoxFileMissing, path)
	}
	return []byte(text), nil
}

func (b *FakeBox) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.Closed++
	b.Files = map[string]string{}
	return nil
}

type FakeRunner struct {
	Unavailable string
	// UnavailableErr, when set, is what Available returns, e.g. one wrapping docker.ErrNotInstalled.
	UnavailableErr error
	MissingImage   bool
	Handler        Handler
	mu             sync.Mutex
	Boxes          []*FakeBox
}

func (r *FakeRunner) Name() string { return "fake" }

func (r *FakeRunner) Available(context.Context) error {
	if r.UnavailableErr != nil {
		return r.UnavailableErr
	}
	if r.Unavailable != "" {
		return errors.New(r.Unavailable)
	}
	return nil
}

func (r *FakeRunner) HasImage(context.Context, string) (bool, error) { return !r.MissingImage, nil }

func (r *FakeRunner) Create(_ context.Context, spec types.BoxSpec) (types.Box, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	box := &FakeBox{id: fmt.Sprintf("fake-%d", len(r.Boxes)+1), Spec: spec, handler: r.Handler, Files: map[string]string{}}
	r.Boxes = append(r.Boxes, box)
	return box, nil
}

func (r *FakeRunner) RemoveOrphans(context.Context) int { return 0 }

func (r *FakeRunner) Created() []*FakeBox {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*FakeBox{}, r.Boxes...)
}

func FakeCredentials() *types.AgentCredentials {
	return &types.AgentCredentials{
		Source: "test",
		Env:    map[string]string{"FAKE_AGENT_TOKEN": "fake-token"},
		Mounts: []types.Mount{},
		Files:  []types.BoxFile{{Path: "/home/node/.fake-agent/auth.json", Data: []byte(`{"token":"fake"}`), Secret: true}},
	}
}

// ReplayDriver is a driver whose agent replays a recorded output stream: it `cat`s a file put into the box.
func ReplayDriver(streamFor func(prompt string) string) *agents.Driver {
	return &agents.Driver{
		Harness:      types.ClaudeCode,
		Label:        "Replay",
		DefaultModel: "claude-sonnet-5-5",
		SkillsDir:    "/home/node/.claude/skills",
		SignIn:       "Run `claude` and sign in",
		Adapter:      func([]string) types.Adapter { return adapters.ClaudeCode },
		FindCredentials: func(context.Context, types.HostEnv) (*types.AgentCredentials, error) {
			return FakeCredentials(), nil
		},
		Invocation: func(in types.InvocationInput) types.Invocation {
			return types.Invocation{Command: "cat " + ReplayPath, Files: []types.BoxFile{{Path: ReplayPath, Data: []byte(streamFor(in.Prompt))}}}
		},
		MCPConfig: func(servers []types.MCPServer, _ string) []types.BoxFile {
			if len(servers) == 0 {
				return nil
			}
			data, _ := json.Marshal(servers)
			return []types.BoxFile{{Path: "/home/node/.lightsage/mcp.json", Data: data, Secret: true}}
		},
	}
}

func Detected(d *agents.Driver) agents.Detected {
	return agents.Detected{Harness: d.Harness, Driver: d, Credentials: FakeCredentials()}
}

// Step is one step of a recorded Claude Code run: a Bash command, another tool call, or text.
type Step struct {
	Bash   string
	Tool   string
	Input  map[string]any
	Output string
	Error  bool
	Text   string
}

// ClaudeStream is a Claude Code `stream-json` output with these steps and final answer.
func ClaudeStream(steps []Step, final string) string {
	lines := []any{map[string]any{"type": "system", "subtype": "init", "cwd": "/workspace", "session_id": "s", "tools": []any{}, "model": "claude-sonnet-5-5"}}
	text := func(t string) map[string]any {
		return map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": t}}}}
	}
	for i, s := range steps {
		if s.Text != "" {
			lines = append(lines, text(s.Text))
			continue
		}
		id := fmt.Sprintf("toolu_%d", i)
		name, input := s.Tool, s.Input
		if s.Bash != "" {
			name, input = "Bash", map[string]any{"command": s.Bash}
		}
		lines = append(lines,
			map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}}}},
			map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": s.Output, "is_error": s.Error}}}},
		)
	}
	lines = append(lines, text(final), map[string]any{"type": "result", "subtype": "success", "is_error": false, "num_turns": len(steps) + 1, "result": final, "usage": map[string]any{"input_tokens": 10, "output_tokens": 5}})
	var b strings.Builder
	for _, l := range lines {
		data, _ := json.Marshal(l)
		b.Write(data)
		b.WriteByte('\n')
	}
	return b.String()
}
