package run

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/lightsagehq/lightsage-cli/internal/local/agents"
	"github.com/lightsagehq/lightsage-cli/internal/local/ids"
	"github.com/lightsagehq/lightsage-cli/internal/local/redact"
	"github.com/lightsagehq/lightsage-cli/internal/local/runner/docker"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

var ErrInterrupted = errors.New("Interrupted")

// BoxTracker keeps every open box, so all of them can be removed on Ctrl-C. Once closed, it starts no new ones.
type BoxTracker struct {
	// Warn prints a warning for the user; it defaults to stderr.
	Warn    func(text string)
	runner  types.Runner
	mu      sync.Mutex
	open    map[types.Box]func(types.Box)
	closed  bool
	closing sync.WaitGroup
	warned  map[string]bool
}

func NewBoxTracker(r types.Runner) *BoxTracker {
	return &BoxTracker{runner: r, open: map[types.Box]func(types.Box){}, warned: map[string]bool{}}
}

func (t *BoxTracker) warn(text string) {
	t.mu.Lock()
	seen := t.warned[text]
	t.warned[text] = true
	t.mu.Unlock()
	if seen {
		return
	}
	if t.Warn != nil {
		t.Warn(text)
		return
	}
	fmt.Fprintln(os.Stderr, text)
}

func (t *BoxTracker) Interrupted() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.closed
}

func (t *BoxTracker) Create(ctx context.Context, spec types.BoxSpec) (types.Box, error) {
	return t.CreateWithHook(ctx, spec, nil)
}

// CreateWithHook starts a box; CloseAll calls beforeClose on it before removing it.
func (t *BoxTracker) CreateWithHook(ctx context.Context, spec types.BoxSpec, beforeClose func(types.Box)) (types.Box, error) {
	if t.Interrupted() {
		return nil, ErrInterrupted
	}
	box, err := t.runner.Create(ctx, spec)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		_ = box.Close()
		return nil, ErrInterrupted
	}
	t.open[box] = beforeClose
	return box, nil
}

func (t *BoxTracker) Release(box types.Box) error {
	t.mu.Lock()
	delete(t.open, box)
	t.mu.Unlock()
	return box.Close()
}

// CloseAll removes every open box and waits for it, including removals an earlier call started.
func (t *BoxTracker) CloseAll() {
	t.mu.Lock()
	t.closed = true
	boxes := t.open
	t.open = map[types.Box]func(types.Box){}
	t.closing.Add(len(boxes))
	t.mu.Unlock()
	for b, beforeClose := range boxes {
		go func() {
			defer t.closing.Done()
			if beforeClose != nil {
				beforeClose(b)
			}
			_ = b.Close()
		}()
	}
	t.closing.Wait()
}

type AgentRunInput struct {
	Tracker     *BoxTracker
	Image       string
	Driver      *agents.Driver
	Credentials *types.AgentCredentials
	Model       string
	Prompt      string
	WebSearch   bool
	// NoTools is for judge runs: the agent gets no tools.
	NoTools bool
	// Secrets are more values to keep out of everything the run returns.
	Secrets []string
	// Timeout is the seconds the agent may run.
	Timeout float64
	Setup   *RunSetup
	// Diff saves `git diff` of the workspace against its state before the agent ran.
	Diff bool
	// Collect lists box files to read back after the run; missing ones come back nil.
	Collect  []string
	Labels   map[string]string
	OnEvents func(events []types.Event)
	Now      func() int64
}

type AgentRunOutput struct {
	Events    []types.Event
	ExitCode  *int
	TimedOut  bool
	StartedAt string
	EndedAt   string
	// Diff is nil when no diff was taken.
	Diff *string
	// SetupDiff is the workspace the agent started from, as a patch from an empty folder; nil when it was empty
	// or no diff was taken. Applying it and then Diff to an empty folder gives the workspace at the end.
	SetupDiff *string
	// Files lists the workspace's files at the end of the run; nil when they weren't listed.
	Files []string
	// Error is set when setup failed, or the agent exited non-zero.
	Error     string
	Collected map[string]*string
}

const (
	SetupTimeout   = 600
	GitTimeout     = 120
	lifetimeMargin = 600
	baseTag        = "lightsage-base"
)

// Git stages a nested clone as a gitlink. Stage from a temporary work tree
// without repository metadata so both patches contain the actual files.
const stageWorkspace = `(
    nested=$(find . \( -path ./.git -o -name node_modules -o -name .venv -o -name __pycache__ \) -prune -o -name .git -print -quit) || exit 1
    if [ -z "$nested" ]; then
        exec git add -A
    fi
    tree=$(mktemp -d) || exit 1
    trap 'rm -rf "$tree"' EXIT
    bash -o pipefail -c 'tar --exclude=.git --exclude=node_modules --exclude=.venv --exclude=__pycache__ -cf - . | tar -xf - -C "$1"' _ "$tree" &&
        git --git-dir=.git --work-tree="$tree" add -A
)`

var baseline = strings.Join([]string{
	"git init -q",
	`printf 'node_modules/\n.venv/\n__pycache__/\n' >> .git/info/exclude`,
	stageWorkspace,
	"git -c user.name=lightsage -c user.email=lightsage@localhost commit -q --allow-empty --no-verify -m baseline",
	"git tag " + baseTag,
}, " && ")

var diffCommand = stageWorkspace + " && git diff --cached --no-color --binary " + baseTag

// setupDiffCommand is the baseline against an empty tree: what setup steps and input files put in the workspace.
var setupDiffCommand = `git diff --no-color --binary "$(git hash-object -t tree /dev/null)" ` + baseTag

func tail(text string, n int) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// RunSecrets lists every secret value a run's box gets: credential env and login files, setup env, and extra.
func RunSecrets(c *types.AgentCredentials, setup *RunSetup, extra []string) []string {
	out := []string{}
	for _, v := range c.Env {
		out = append(out, v)
	}
	if setup != nil {
		for _, v := range setup.Env {
			out = append(out, v)
		}
	}
	for _, f := range c.Files {
		if f.Secret {
			out = append(out, redact.JSONSecrets(string(f.Data))...)
		}
	}
	return append(out, extra...)
}

// BoxLifetime is the seconds a box may live: every step's timeout plus a margin, so it removes itself
// if this process dies.
func BoxLifetime(timeout float64, setup *RunSetup) float64 {
	steps := 0
	if setup != nil {
		steps = len(setup.First) + len(setup.Steps)
	}
	return math.Ceil(timeout + float64(steps*SetupTimeout+4*GitTimeout+lifetimeMargin))
}

// RunAgentInBox does one headless agent run in a fresh box: inputs and credentials in, setup steps,
// the agent with its output streamed into the driver's adapter, the diff, then the box is removed
// whatever happens.
func RunAgentInBox(ctx context.Context, in AgentRunInput) (AgentRunOutput, error) {
	now := in.Now
	if now == nil {
		now = NowMs
	}
	d, creds, setup := in.Driver, in.Credentials, in.Setup
	if setup == nil {
		setup = emptySetup()
	}
	startedAt := ids.ISO(time.Now())
	out := AgentRunOutput{Events: []types.Event{}, StartedAt: startedAt, Collected: map[string]*string{}}

	var login *LoginCheckout
	if creds.Login != nil {
		var err error
		if login, err = CheckoutLogin(creds.Login, d.Harness, d.Label, in.Timeout, now); err != nil {
			return out, err
		}
	} else if err := AssertLoginFresh(d.Harness, d.Label, creds, in.Timeout, now()); err != nil {
		return out, err
	}
	extra := append([]string{}, in.Secrets...)
	if login != nil {
		extra = append(extra, redact.JSONSecrets(login.Data)...)
	}
	secrets := RunSecrets(creds, setup, extra)
	clean := func(s string) string { return redact.String(s, secrets) }
	finish := func(o AgentRunOutput) AgentRunOutput {
		o.EndedAt = ids.ISO(time.Now())
		o.Error = clean(o.Error)
		if o.Diff != nil {
			v := clean(*o.Diff)
			o.Diff = &v
		}
		if o.SetupDiff != nil {
			v := clean(*o.SetupDiff)
			o.SetupDiff = &v
		}
		for i, f := range o.Files {
			o.Files[i] = clean(f)
		}
		return o
	}

	env := map[string]string{}
	for k, v := range setup.Env {
		env[k] = v
	}
	for k, v := range creds.Env {
		env[k] = v
	}
	labels := in.Labels
	if labels == nil {
		labels = map[string]string{}
	}
	var saveLogin func(types.Box)
	if login != nil {
		var once sync.Once
		saveLogin = func(b types.Box) {
			once.Do(func() {
				bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), GitTimeout*time.Second)
				defer cancel()
				var after *string
				if data, err := b.Get(bg, creds.Login.BoxPath); err == nil {
					s := string(data)
					after = &s
				}
				if err := login.Checkin(after); err != nil {
					in.Tracker.warn(err.Error())
				}
			})
		}
	}
	box, err := in.Tracker.CreateWithHook(ctx, types.BoxSpec{
		Image: in.Image, Env: env, Mounts: append(append([]types.Mount{}, creds.Mounts...), setup.Mounts...),
		Workdir: docker.BoxWorkdir, Labels: labels, Lifetime: BoxLifetime(in.Timeout, setup),
	}, saveLogin)
	if err != nil {
		if login != nil {
			_ = login.Checkin(nil)
		}
		return out, err
	}
	defer func() {
		if saveLogin != nil {
			saveLogin(box)
		}
		_ = in.Tracker.Release(box)
	}()

	inv := d.Invocation(types.InvocationInput{Prompt: in.Prompt, Model: in.Model, Workdir: docker.BoxWorkdir, WebSearch: in.WebSearch, NoTools: in.NoTools})
	runSteps := func(steps []SetupStep) (bool, error) {
		for _, step := range steps {
			res, err := box.Run(ctx, step.Command, types.RunOptions{Cwd: docker.BoxWorkdir, Timeout: SetupTimeout})
			if in.Tracker.Interrupted() {
				return false, ErrInterrupted
			}
			if err != nil {
				return false, errors.New(clean(err.Error()))
			}
			if res.ExitCode != 0 || res.TimedOut {
				why := fmt.Sprintf(" (exit %d)", res.ExitCode)
				if res.TimedOut {
					why = " (timed out)"
				}
				out.ExitCode = types.IntPtr(res.ExitCode)
				out.Error = fmt.Sprintf("%s failed%s: %s", step.Label, why, tail(res.Text, 5))
				return false, nil
			}
		}
		return true, nil
	}
	if ok, err := runSteps(setup.First); err != nil {
		return out, err
	} else if !ok {
		return finish(out), nil
	}
	files := []types.BoxFile{}
	for _, f := range creds.Files {
		if login != nil && f.Path == creds.Login.BoxPath {
			f.Data = []byte(login.Data)
		}
		files = append(files, f)
	}
	files = append(append(files, setup.Files...), inv.Files...)
	for _, f := range files {
		if err := box.Put(ctx, f.Path, f.Data, f.Secret); err != nil {
			return out, errors.New(clean(err.Error()))
		}
	}
	if ok, err := runSteps(setup.Steps); err != nil {
		return out, err
	} else if !ok {
		return finish(out), nil
	}
	if in.Diff {
		res, err := box.Run(ctx, baseline, types.RunOptions{Cwd: docker.BoxWorkdir, Timeout: GitTimeout})
		if err != nil {
			return out, errors.New(clean(err.Error()))
		}
		if res.ExitCode != 0 {
			out.ExitCode = types.IntPtr(res.ExitCode)
			out.Error = "Couldn't snapshot the workspace: " + tail(res.Text, 5)
			return finish(out), nil
		}
		if setupOut, err := box.Run(ctx, setupDiffCommand, types.RunOptions{Cwd: docker.BoxWorkdir, Timeout: GitTimeout}); err == nil &&
			setupOut.ExitCode == 0 && strings.TrimSpace(setupOut.Text) != "" {
			out.SetupDiff = &setupOut.Text
		}
	}

	parser := d.Adapter(setup.MCPServers).NewParser()
	var mu sync.Mutex
	stderr := []string{}
	push := func(more []types.Event) {
		if len(more) == 0 {
			return
		}
		safe := redact.Struct(more, secrets)
		out.Events = append(out.Events, safe...)
		if in.OnEvents != nil {
			in.OnEvents(safe)
		}
	}
	res, err := box.Run(ctx, inv.Command, types.RunOptions{Timeout: in.Timeout, OnLine: func(line, stream string) {
		mu.Lock()
		defer mu.Unlock()
		if stream == "stdout" {
			push(parser.Push(line))
		} else if strings.TrimSpace(line) != "" {
			stderr = append(stderr, line)
		}
	}})
	mu.Lock()
	push(parser.End())
	mu.Unlock()
	if in.Tracker.Interrupted() {
		return out, ErrInterrupted
	}
	if err != nil {
		return out, errors.New(clean(err.Error()))
	}

	if in.Diff {
		if diffOut, err := box.Run(ctx, diffCommand, types.RunOptions{Cwd: docker.BoxWorkdir, Timeout: GitTimeout}); err == nil && diffOut.ExitCode == 0 {
			out.Diff = &diffOut.Text
			if list, err := box.Run(ctx, "git ls-files", types.RunOptions{Cwd: docker.BoxWorkdir, Timeout: GitTimeout}); err == nil && list.ExitCode == 0 {
				out.Files = []string{}
				for _, f := range strings.Split(list.Text, "\n") {
					if f = strings.TrimSpace(f); f != "" {
						out.Files = append(out.Files, f)
					}
				}
			}
		}
	}
	for _, file := range in.Collect {
		if data, err := box.Get(ctx, file); err == nil {
			s := clean(string(data))
			out.Collected[file] = &s
		} else {
			out.Collected[file] = nil
		}
	}
	out.ExitCode = types.IntPtr(res.ExitCode)
	out.TimedOut = res.TimedOut
	switch {
	case res.TimedOut:
		out.Error = fmt.Sprintf("Timed out after %ss", trimFloat(in.Timeout))
	case res.ExitCode != 0:
		out.Error = fmt.Sprintf("%s exited with code %d", d.Label, res.ExitCode)
		if len(stderr) > 0 {
			out.Error += ": " + tail(strings.Join(stderr, "\n"), 3)
		}
	}
	return finish(out), nil
}

func trimFloat(v float64) string {
	return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.3f", v), "0"), ".")
}
