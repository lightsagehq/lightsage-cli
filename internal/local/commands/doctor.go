package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/lightsagehq/lightsage-cli/internal/local/agents"
	"github.com/lightsagehq/lightsage-cli/internal/local/capture"
	"github.com/lightsagehq/lightsage-cli/internal/local/run"
	"github.com/lightsagehq/lightsage-cli/internal/local/runner/docker"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
	"github.com/spf13/cobra"
)

// Anything but ok and skipped fails the check, unless the check is optional.
const (
	statusOK      = "ok"
	statusMissing = "missing"
	statusExpired = "expired"
	statusFailed  = "failed"
	statusSkipped = "skipped"
)

const (
	doctorTestPrompt  = "Reply with the word OK and nothing else."
	doctorTestTimeout = 120
)

type ImageChecker interface {
	HasImage(ctx context.Context, image string) (bool, error)
}

type doctorCheck struct {
	Name    string        `json:"name"`
	Agent   types.Harness `json:"agent,omitempty"`
	Status  string        `json:"status"`
	Message string        `json:"message"`
	Fix     string        `json:"fix,omitempty"`
	// Optional checks (OpenCode and Pi) are reported but never make doctor fail.
	Optional bool `json:"optional,omitempty"`
}

func (c doctorCheck) blocks() bool {
	return !c.Optional && c.Status != statusOK && c.Status != statusSkipped
}

type doctorReport struct {
	OK     bool          `json:"ok"`
	Checks []doctorCheck `json:"checks"`
}

func newDoctorCmd(d *Deps) *cobra.Command {
	c := &cobra.Command{
		Use:   "doctor",
		Short: "Check that Docker, the runtime image and your agent logins are ready to run",
		Long: "Check that this machine can run coding agents: Docker is running, the runtime image is here, and each agent is signed in with a login Lightsage may use.\n\n" +
			"OpenCode and Pi are optional: when they can't run, doctor says why but stays ready.\n" +
			"--test-run also sends each ready agent a one-line prompt, which uses a little of your plan or key.\n\n" +
			"Without --agents, it checks the agents lightsage.yaml lists, or every agent when it lists none.\n\n" +
			"Exit codes: 0 ready, 2 usage or config error, 3 something to set up, 130 interrupted.",
		Args: usageArgs(cobra.NoArgs),
		RunE: runE(d, runDoctor),
	}
	c.Flags().StringSlice("agents", nil, "agents to check, all of which must be ready, e.g. codex or claude-code:claude-sonnet-5-5 (default: those in lightsage.yaml, else every agent)")
	c.Flags().Bool("test-run", false, "send each ready agent a one-line prompt in Docker")
	return c
}

func runDoctor(cmd *cobra.Command, _ []string, d Deps) error {
	requested, _ := cmd.Flags().GetStringSlice("agents")
	testRun, _ := cmd.Flags().GetBool("test-run")
	refs, err := doctorAgents(requested, globalsOf(cmd, d))
	if err != nil {
		return err
	}
	report, err := diagnose(cmd.Context(), d, refs, len(requested) > 0, testRun)
	if errors.Is(err, run.ErrInterrupted) {
		return &Error{Code: ExitInterrupt, rendered: true}
	}
	if err != nil {
		return err
	}
	if err := emit(cmd, report, renderDoctor(report)); err != nil {
		return err
	}
	if !report.OK {
		return &Error{Code: ExitSetup, msg: "Something to set up: see the checks above", rendered: true}
	}
	return nil
}

// A ref without a model means the harness's default.
func doctorAgents(requested []string, g globals) ([]types.AgentRef, error) {
	names := requested
	if len(names) == 0 {
		if _, err := os.Stat(g.configPath()); err == nil {
			loaded, err := loadRunConfig(g)
			if err != nil {
				return nil, err
			}
			for _, a := range loaded.Config.Agents {
				names = append(names, string(a))
			}
		}
	}
	if len(names) == 0 {
		for _, h := range agents.Harnesses {
			names = append(names, string(h))
		}
	}
	refs := []types.AgentRef{}
	for _, name := range names {
		ref, ok := agents.ParseID(name)
		if !ok {
			if !agents.IsHarness(name) {
				return nil, usageError("Unknown agent %q. Use an agent ID like claude-code:claude-sonnet-5-5, or a harness: %s", name, harnessNames())
			}
			ref = types.AgentRef{Harness: types.Harness(name)}
		}
		if !slices.Contains(refs, ref) {
			refs = append(refs, ref)
		}
	}
	return refs, nil
}

func harnessNames() string {
	names := []string{}
	for _, h := range agents.Harnesses {
		names = append(names, string(h))
	}
	return strings.Join(names, ", ")
}

// Without explicit agents it's ready when `lightsage check` would start: one agent ready and no login
// expired. With them, every named agent has to be ready.
func diagnose(ctx context.Context, d Deps, refs []types.AgentRef, explicit, testRun bool) (doctorReport, error) {
	r := doctorReport{Checks: []doctorCheck{}}
	runner := d.Runner()
	dockerOK := true
	if err := runner.Available(ctx); err != nil {
		dockerOK = false
		r.Checks = append(r.Checks, doctorCheck{Name: "docker", Status: statusMissing, Message: err.Error(), Fix: dockerFix(err)})
	} else {
		r.Checks = append(r.Checks, doctorCheck{Name: "docker", Status: statusOK, Message: "Docker is running"})
	}
	image := imageCheck(ctx, runner, d.Image, dockerOK)
	imageOK := image.Status == statusOK
	r.Checks = append(r.Checks, image)

	detected := map[types.Harness]agents.Detected{}
	for _, det := range d.Detect(ctx) {
		detected[det.Harness] = det
	}
	ready := []run.SelectedAgent{}
	agentFailed, expired := false, false
	for _, ref := range refs {
		c, sel := agentCheck(ref, detected, explicit)
		c.Optional = agents.IsOptional(ref.Harness)
		if c.Status == statusOK {
			ready = append(ready, sel)
		} else if c.blocks() {
			agentFailed = true
			expired = expired || c.Status == statusExpired
		}
		r.Checks = append(r.Checks, c)
	}
	if len(ready) == 0 && !agentFailed {
		r.Checks = append(r.Checks, doctorCheck{Name: "agents", Status: statusMissing, Message: "No coding agent is ready to run", Fix: "Sign in to one: " + strings.Join(signInLines(refs), "; ")})
	}

	r.OK = dockerOK && imageOK && len(ready) > 0 && !expired && !(explicit && agentFailed)
	if testRun {
		checks, err := testRuns(ctx, d, runner, ready, imageOK)
		if err != nil {
			return r, err
		}
		for _, c := range checks {
			r.OK = r.OK && !c.blocks()
		}
		r.Checks = append(r.Checks, checks...)
	}
	return r, nil
}

func dockerFix(err error) string {
	switch {
	case errors.Is(err, docker.ErrNotInstalled):
		return "Install Docker Desktop (https://docs.docker.com/get-docker/) or OrbStack, or run `brew install colima docker && colima start`, then run lightsage doctor again"
	case errors.Is(err, docker.ErrNotRunning):
		return "Start Docker Desktop or OrbStack, or run `colima start`"
	default:
		return "Check that `docker info` works in a terminal, then run lightsage doctor again"
	}
}

func imageCheck(ctx context.Context, runner types.Runner, image string, dockerOK bool) doctorCheck {
	c := doctorCheck{Name: "image", Message: image}
	checker, ok := runner.(ImageChecker)
	switch {
	case !dockerOK:
		c.Status, c.Message = statusSkipped, "Needs Docker first"
	case !ok:
		c.Status = statusOK
	default:
		has, err := checker.HasImage(ctx, image)
		switch {
		case err != nil:
			c.Status, c.Message = statusFailed, fmt.Sprintf("Couldn't check for %s: %s", image, err)
		case has:
			c.Status, c.Message = statusOK, image+" is here"
		default:
			c.Status = statusMissing
			c.Message = image + " isn't on this machine yet"
			c.Fix = "docker pull " + image
		}
	}
	return c
}

func agentCheck(ref types.AgentRef, detected map[types.Harness]agents.Detected, explicit bool) (doctorCheck, run.SelectedAgent) {
	h := ref.Harness
	label := string(h)
	if driver := agents.Drivers[h]; driver != nil {
		label = driver.Label
	}
	c := doctorCheck{Name: "agent", Agent: h}
	found, ok := detected[h]
	if !ok {
		c.Status, c.Message, c.Fix = statusMissing, label+" isn't signed in", signInFor(h)
		if !explicit {
			c.Status = statusSkipped
		}
		return c, run.SelectedAgent{}
	}
	creds := found.Credentials
	model, use := ref.Model, "model"
	if model == "" {
		model, use = found.Driver.DefaultFor(creds), "default"
		if plan := creds.PlanModels; len(plan) > 0 && model == plan[0] && !slices.Contains(append([]string{found.Driver.DefaultModel}, found.Driver.FallbackModels...), model) {
			use = "default for your ChatGPT plan"
		}
	}
	if found.Driver.Supports != nil {
		if err := found.Driver.Supports(model, creds); err != nil {
			c.Status, c.Message, c.Fix = statusFailed, err.Error(), signInFor(h)
			if ref.Model != "" {
				c.Fix = "Pick a model this login can run: `lightsage agents` lists them"
			}
			return c, run.SelectedAgent{}
		}
	}
	creds = types.CredentialsFor(creds, model)
	if err := run.AssertLoginFresh(h, found.Driver.Label, creds, run.DefaultTimeout, run.NowMs()); err != nil {
		c.Status, c.Message, c.Fix = statusExpired, err.Error(), signInFor(h)
		return c, run.SelectedAgent{}
	}
	id := agents.ID(h, model)
	c.Status, c.Message = statusOK, fmt.Sprintf("%s is ready (%s), %s %s", found.Driver.Label, creds.Source, use, id)
	return c, run.SelectedAgent{ID: id, Model: model, Driver: found.Driver, Credentials: creds}
}

func signInFor(h types.Harness) string {
	if d := agents.Drivers[h]; d != nil {
		return d.SignIn
	}
	return ""
}

func signInLines(refs []types.AgentRef) []string {
	lines := []string{}
	for _, ref := range refs {
		if line := fmt.Sprintf("%s: %s", ref.Harness, signInFor(ref.Harness)); !slices.Contains(lines, line) {
			lines = append(lines, line)
		}
	}
	return lines
}

// Ctrl-C removes the open container, saving any login the agent refreshed in it.
func testRuns(ctx context.Context, d Deps, runner types.Runner, ready []run.SelectedAgent, imageOK bool) ([]doctorCheck, error) {
	tracker := run.NewBoxTracker(runner)
	if d.HandleSignals {
		defer run.OnInterrupt(tracker.CloseAll, run.InterruptOptions{})()
	}
	defer tracker.CloseAll()
	checks := []doctorCheck{}
	for _, sel := range ready {
		if !imageOK {
			checks = append(checks, doctorCheck{Name: "test_run", Agent: sel.Driver.Harness, Status: statusSkipped, Message: "Needs Docker and the runtime image first"})
			continue
		}
		c := testRunCheck(ctx, tracker, d.Image, sel)
		if tracker.Interrupted() {
			return nil, run.ErrInterrupted
		}
		checks = append(checks, c)
	}
	return checks, nil
}

var okAnswer = regexp.MustCompile(`(?i)\bok\b`)

func testRunCheck(ctx context.Context, tracker *run.BoxTracker, image string, sel run.SelectedAgent) doctorCheck {
	c := doctorCheck{Name: "test_run", Agent: sel.Driver.Harness, Status: statusFailed, Optional: agents.IsOptional(sel.Driver.Harness)}
	out, err := run.RunAgentInBox(ctx, run.AgentRunInput{
		Tracker: tracker, Image: image, Driver: sel.Driver, Credentials: sel.Credentials, Model: sel.Model,
		Prompt: doctorTestPrompt, NoTools: true, Timeout: doctorTestTimeout, Labels: map[string]string{"lightsage.role": "doctor"},
	})
	if err != nil {
		// The agent never ran, so signing in again wouldn't help.
		c.Message = fmt.Sprintf("%s: %s", sel.ID, truncate(err.Error(), 200))
		return c
	}
	answer, _, answered := capture.FinalAnswer(types.Transcript{Meta: types.TranscriptMeta{RunID: "doctor", Agent: sel.ID}, Events: out.Events})
	if out.Error == "" && okAnswer.MatchString(answer) {
		c.Status, c.Message = statusOK, fmt.Sprintf("%s answered in Docker", sel.ID)
		return c
	}
	problem := agentError(out.Events)
	if problem == "" {
		problem = out.Error
	}
	if problem == "" && answered {
		c.Message = fmt.Sprintf("%s answered %q instead of OK", sel.ID, truncate(answer, 80))
		return c
	}
	if problem == "" {
		problem = "The agent gave no answer"
	}
	c.Message, c.Fix = fmt.Sprintf("%s: %s", sel.ID, truncate(problem, 200)), testRunFix(sel.Driver.Harness, problem)
	return c
}

// The last error: earlier ones can be retries, e.g. "Reconnecting... 1/5".
func agentError(events []types.Event) string {
	for _, e := range slices.Backward(events) {
		if e.Type == "error" && e.Message != "" {
			return e.Message
		}
	}
	return ""
}

func testRunFix(h types.Harness, problem string) string {
	low := strings.ToLower(problem)
	for _, s := range []string{"quota", "billing", "credit balance", "usage limit"} {
		if strings.Contains(low, s) {
			return "The account behind this login or key has no quota left: add credits, wait for its limit to reset, or use another key or login. " + signInFor(h)
		}
	}
	return signInFor(h)
}

func truncate(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}

var doctorMarks = map[string]string{statusOK: "✓", statusSkipped: "-"}

func renderDoctor(r doctorReport) string {
	lines := []string{}
	for _, c := range r.Checks {
		mark := doctorMarks[c.Status]
		if mark == "" && c.Optional {
			mark = "-"
		}
		if mark == "" {
			mark = "✗"
		}
		name := c.Name
		if c.Agent != "" {
			name = string(c.Agent)
			if c.Name == "test_run" {
				name += " test run"
			}
		}
		message := c.Message
		if c.Optional && c.Status != statusOK {
			message += " (optional)"
		}
		lines = append(lines, fmt.Sprintf("%s %-22s %s", mark, name, message))
		switch {
		case c.Fix == "" || c.Status == statusOK:
		case c.blocks():
			lines = append(lines, "  Fix: "+c.Fix)
		case c.Optional:
			lines = append(lines, "  To use it: "+c.Fix)
		}
	}
	lines = append(lines, "")
	if r.OK {
		lines = append(lines, "Ready to run: lightsage check")
	} else {
		lines = append(lines, "Not ready yet. Fix the ✗ lines above, then run lightsage doctor again.")
	}
	return strings.Join(lines, "\n")
}
