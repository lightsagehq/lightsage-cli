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
	"github.com/lightsagehq/lightsage-cli/internal/local/checks"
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

var baseline = strings.Join([]string{
	"git init -q",
	`printf 'node_modules/\n.venv/\n__pycache__/\n' >> .git/info/exclude`,
	"git add -A",
	"git -c user.name=lightsage -c user.email=lightsage@localhost commit -q --allow-empty --no-verify -m baseline",
	"git tag " + baseTag,
}, " && ")

const (
	diffMaxBytes = 4 << 20
	diffIndex    = ".git/lightsage-index"
	diffFile     = ".git/lightsage.diff"
	addLog       = ".git/lightsage-add.log"
	addProblems  = "^(error|fatal)|Permission denied"
	unreadNote   = "[Lightsage could not read some files, so this diff may leave them out:]"
)

var diffCommand = workspaceDiffCommand(diffMaxBytes)

const filesCommand = "GIT_INDEX_FILE=" + diffIndex + " git ls-files -z 2>/dev/null"

func diffCutNote(maxBytes int) string {
	return fmt.Sprintf("[Lightsage cut this diff at %d bytes]", maxBytes)
}

// workspaceDiffCommand prints the workspace's diff against the baseline. It stages in a copy of the agent's
// index, or the baseline's when that's unreadable, so a lock the agent left can't change the diff. It fails
// when it can't vouch for the diff: no baseline, a fatal git add, or unreadable files and nothing else.
func workspaceDiffCommand(maxBytes int) string {
	return strings.Join([]string{
		"export GIT_INDEX_FILE=" + diffIndex,
		"{ cp .git/index $GIT_INDEX_FILE && git ls-files >/dev/null; } 2>/dev/null || git read-tree " + baseTag + " 2>/dev/null || exit 1",
		"git add -A --ignore-errors >/dev/null 2>" + addLog,
		"added=$?",
		"git diff --cached --no-color --binary " + baseTag + " >" + diffFile + " 2>/dev/null || exit 1",
		`[ "$added" -le 1 ] || exit 1`,
		`[ -s ` + diffFile + ` ] || { [ "$added" -eq 0 ] && ! grep -qE '` + addProblems + `' ` + addLog + `; } || exit 1`,
		fmt.Sprintf("head -c %d %s", maxBytes, diffFile),
		fmt.Sprintf(`if [ "$(wc -c <%s)" -gt %d ]; then printf '\n%%s\n%%s\n' '%s' '%s'; git diff --cached --name-only --diff-filter=d %s 2>/dev/null; fi`, diffFile, maxBytes, diffCutNote(maxBytes), checks.CutDiffFiles, baseTag),
		fmt.Sprintf(`if grep -qE '%[1]s' %[2]s; then printf '\n%%s\n' '%[3]s'; grep -E '%[1]s' %[2]s | head -n 5; fi`, addProblems, addLog, unreadNote),
	}, "\n")
}

func splitFiles(list string) []string {
	files := []string{}
	for _, f := range strings.Split(list, "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files
}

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
		steps = len(setup.Steps)
	}
	return math.Ceil(timeout + float64(steps*SetupTimeout+3*GitTimeout+lifetimeMargin))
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
	for _, step := range setup.Steps {
		res, err := box.Run(ctx, step.Command, types.RunOptions{Cwd: docker.BoxWorkdir, Timeout: SetupTimeout})
		if in.Tracker.Interrupted() {
			return out, ErrInterrupted
		}
		if err != nil {
			return out, errors.New(clean(err.Error()))
		}
		if res.ExitCode != 0 || res.TimedOut {
			why := fmt.Sprintf(" (exit %d)", res.ExitCode)
			if res.TimedOut {
				why = " (timed out)"
			}
			out.ExitCode = types.IntPtr(res.ExitCode)
			out.Error = fmt.Sprintf("%s failed%s: %s", step.Label, why, tail(res.Text, 5))
			return finish(out), nil
		}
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
			if list, err := box.Run(ctx, filesCommand, types.RunOptions{Cwd: docker.BoxWorkdir, Timeout: GitTimeout}); err == nil && list.ExitCode == 0 {
				out.Files = splitFiles(list.Text)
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
