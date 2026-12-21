package commands

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/lightsagehq/lightsage-cli/internal/local/agents"
	"github.com/lightsagehq/lightsage-cli/internal/local/config"
	"github.com/lightsagehq/lightsage-cli/internal/local/report"
	"github.com/lightsagehq/lightsage-cli/internal/local/run"
	"github.com/lightsagehq/lightsage-cli/internal/local/store"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
	"github.com/spf13/cobra"
)

// MaxSubscriptionParallel is about how many runs at a time most agent subscriptions allow before rate-limiting.
const MaxSubscriptionParallel = 4

type runFlags struct {
	agents             []string
	samples            int
	parallel           int
	timeout            float64
	judgeAgent         string
	upload             bool
	includeTranscripts bool
	failOn             []string
}

func addRunFlags(cmd *cobra.Command) {
	cmd.Flags().StringSlice("agents", nil, "agent IDs to run, e.g. claude-code:claude-sonnet-5-5, or a harness such as codex for its default model")
	cmd.Flags().Int("samples", 0, "runs per prompt and agent")
	cmd.Flags().Int("parallel", 0, "runs at a time")
	cmd.Flags().String("timeout", "", "minutes each run may take, or a duration like 15m (default 10)")
	cmd.Flags().String("judge-agent", "", "agent that judges criteria and reads discovery and preference answers (default: the first agent that runs)")
	cmd.Flags().Bool("upload", false, "upload the scorecard, verdicts, findings and answers to Lightsage (needs lightsage auth login)")
	cmd.Flags().Bool("include-transcripts", false, "with --upload, also upload transcripts (they can hold secrets)")
	cmd.Flags().StringSlice("fail-on", nil, "exit 1 when a score misses more than this, e.g. experience>0 or discovery>20% (repeatable; default: failOn in lightsage.yaml)")
}

func parseMinutes(v string) (float64, error) {
	if v == "" {
		return 0, nil
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 1 {
		return float64(n * 60), nil
	}
	if d, err := time.ParseDuration(v); err == nil && d >= time.Second {
		return d.Seconds(), nil
	}
	return 0, usageError("--timeout %q: use whole minutes (10) or a duration (15m)", v)
}

func runFlagsOf(cmd *cobra.Command) (runFlags, error) {
	f := runFlags{}
	f.agents, _ = cmd.Flags().GetStringSlice("agents")
	f.samples, _ = cmd.Flags().GetInt("samples")
	f.parallel, _ = cmd.Flags().GetInt("parallel")
	f.judgeAgent, _ = cmd.Flags().GetString("judge-agent")
	f.upload, _ = cmd.Flags().GetBool("upload")
	f.includeTranscripts, _ = cmd.Flags().GetBool("include-transcripts")
	f.failOn, _ = cmd.Flags().GetStringSlice("fail-on")
	if cmd.Flags().Changed("samples") && f.samples < 1 || cmd.Flags().Changed("parallel") && f.parallel < 1 {
		return f, usageError("--samples and --parallel must be whole numbers of at least 1")
	}
	timeout, _ := cmd.Flags().GetString("timeout")
	var err error
	f.timeout, err = parseMinutes(timeout)
	return f, err
}

// ready checks Docker (removing containers left by runs whose process is gone), then returns the
// signed-in agents among those requested, with logins that last seconds.
func ready(ctx context.Context, cmd *cobra.Command, requested []string, configured []types.AgentID, d Deps, seconds float64) (types.Runner, []agents.Detected, []run.SelectedAgent, error) {
	runner := d.Runner()
	if err := runner.Available(ctx); err != nil {
		return nil, nil, nil, setupError("%s", err.Error())
	}
	if removed := runner.RemoveOrphans(ctx); removed > 0 {
		info(cmd, "Removed %d container%s left behind by an earlier run.", removed, plural(removed))
	}
	detected := d.Detect(ctx)
	sel, err := run.SelectAgents(requested, configured, detected)
	if err != nil {
		return nil, nil, nil, selectionError("", err)
	}
	for _, s := range sel.Skipped {
		info(cmd, "Skipping %s: %s", s.ID, s.Reason)
	}
	selected, err := skipExpiredOptional(cmd, sel.Agents, seconds)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := loginsFresh(selected, seconds); err != nil {
		return nil, nil, nil, err
	}
	return runner, detected, selected, nil
}

// An optional agent (OpenCode, Pi) whose login won't last the run is skipped, unless no other agent
// would run.
func skipExpiredOptional(cmd *cobra.Command, selected []run.SelectedAgent, seconds float64) ([]run.SelectedAgent, error) {
	kept, skipped := []run.SelectedAgent{}, []error{}
	for _, a := range selected {
		if agents.IsOptional(a.Driver.Harness) {
			if err := run.AssertLoginFresh(a.Driver.Harness, a.Driver.Label, a.Credentials, seconds, run.NowMs()); err != nil {
				skipped = append(skipped, err)
				info(cmd, "Skipping %s: %s", a.ID, err.Error())
				continue
			}
		}
		kept = append(kept, a)
	}
	if len(kept) == 0 && len(skipped) > 0 {
		return nil, setupError("%s", skipped[0].Error())
	}
	return kept, nil
}

func selectionError(prefix string, err error) error {
	var sel *run.AgentSelectionError
	if errors.As(err, &sel) && sel.Unknown {
		return usageError("%s%s", prefix, err.Error())
	}
	return setupError("%s%s", prefix, err.Error())
}

func loginsFresh(selected []run.SelectedAgent, seconds float64) error {
	for _, a := range selected {
		if err := run.AssertLoginFresh(a.Driver.Harness, a.Driver.Label, a.Credentials, seconds, run.NowMs()); err != nil {
			return setupError("%s", err.Error())
		}
	}
	return nil
}

func printScorecard(cmd *cobra.Command, card types.Scorecard, sessionDir string) error {
	if machine(cmd) {
		return emit(cmd, card, "")
	}
	text := report.RenderScorecard(card, report.RenderOptions{Color: report.ColorEnabled(isTerminal(cmd.OutOrStdout()), lookupEnv)})
	fmt.Fprintln(cmd.OutOrStdout(), text)
	info(cmd, "Saved to %s", sessionDir)
	return nil
}

func lookupEnv(k string) (string, bool) { return lookupOS(k) }

type selection struct {
	kinds     []types.RunKind
	evalKinds []types.EvalKind
	ids       []string
	// quick runs a few prompts and evals on one agent with one sample, unless flags say otherwise.
	quick bool
}

var quickItems = map[types.RunKind]int{types.Discovery: 3, types.Preference: 2, types.Experience: 3}

func quickIDs(cfg *types.Config) (ids []string, total int) {
	take := func(kind types.RunKind, all []string) {
		total += len(all)
		ids = append(ids, all[:min(len(all), quickItems[kind])]...)
	}
	prompts, prefs, evals := []string{}, []string{}, []string{}
	for _, p := range cfg.Prompts {
		prompts = append(prompts, p.ID)
	}
	for _, p := range cfg.Preference {
		prefs = append(prefs, p.ID)
	}
	for _, e := range cfg.Evals {
		evals = append(evals, e.ID)
	}
	take(types.Discovery, prompts)
	take(types.Preference, prefs)
	take(types.Experience, evals)
	return ids, total
}

type execution struct {
	command string
	loaded  config.Loaded
	sel     selection
	flags   runFlags
	g       globals
}

// executeRuns expands, runs, judges and scores the selected runs as one session, prints the scorecard,
// and fails with exit 1 when it breaks a --fail-on threshold.
func executeRuns(ctx context.Context, cmd *cobra.Command, x execution, d Deps) error {
	cfg := x.loaded.Config
	f := x.flags
	if f.includeTranscripts && !f.upload {
		return usageError("--include-transcripts only works with --upload")
	}
	thresholdValues := f.failOn
	if len(thresholdValues) == 0 {
		thresholdValues = cfg.FailOn
	}
	thresholds, err := config.ParseThresholds(thresholdValues)
	if err != nil {
		return usageError("--fail-on: %s", err.Error())
	}
	if f.upload {
		if err := canUpload(cmd, d, true); err != nil {
			return err
		}
	}
	timeout := f.timeout
	if timeout == 0 {
		timeout = run.DefaultTimeout
	}
	runner, detected, selected, err := ready(ctx, cmd, f.agents, cfg.Agents, d, timeout)
	if err != nil {
		return err
	}
	judgeAgent, err := run.PickJudge(f.judgeAgent, selected, detected)
	if err != nil {
		return selectionError("--judge-agent: ", err)
	}
	if err := loginsFresh([]run.SelectedAgent{judgeAgent}, run.JudgeTimeout); err != nil {
		return err
	}

	samples := f.samples
	if samples == 0 {
		samples = cfg.Samples
	}
	quickNote := ""
	if x.sel.quick {
		if f.samples == 0 {
			samples = 1
		}
		if len(f.agents) == 0 && len(selected) > 1 {
			selected = selected[:1]
		}
		ids, total := quickIDs(cfg)
		x.sel.ids = ids
		if len(ids) < total || samples < cfg.Samples || len(selected) < max(1, len(cfg.Agents)) {
			quickNote = fmt.Sprintf("Quick check: %d of %d prompts and evals on %s, %d sample%s each. Run lightsage check --full for every prompt and eval on every signed-in agent.", len(ids), total, selected[0].ID, samples, plural(samples))
		}
	}
	ids := make([]types.AgentID, len(selected))
	for i, a := range selected {
		ids[i] = a.ID
	}
	runs := run.ExpandRuns(cfg, run.ExpandOptions{Agents: ids, Samples: samples, Kinds: x.sel.kinds, EvalKinds: x.sel.evalKinds, IDs: x.sel.ids})
	if len(runs) == 0 {
		return usageError("Nothing to run: no prompts or evals match")
	}
	parallel := f.parallel
	if parallel == 0 {
		parallel = cfg.Parallel
	}
	if n := min(parallel, len(runs)); n > MaxSubscriptionParallel {
		info(cmd, "Warning: running %d at a time. Most agent subscriptions rate-limit above about %d parallel runs, so some runs may fail or slow down; lower it with --parallel or parallel in lightsage.yaml.", n, MaxSubscriptionParallel)
	}
	st := store.At(x.g.cwd)
	outcome, err := run.RunSession(ctx, run.SessionOptions{
		Command: x.command, Config: cfg, ConfigText: x.loaded.Text, ConfigDir: filepath.Dir(x.loaded.Path),
		Runs: runs, Agents: selected, JudgeAgent: &judgeAgent, Runner: runner, Image: d.Image, Store: st,
		Parallel: parallel, Timeout: timeout, Env: d.Env, AllowOutsidePaths: x.g.allowOutside,
		Progress: run.StreamProgress(cmd.ErrOrStderr(), isTerminal(cmd.ErrOrStderr()) && !hasEnv("NO_COLOR")), HandleSignals: d.HandleSignals,
	})
	if err != nil {
		return err
	}
	dir, _ := st.SessionDir(outcome.Session.ID)
	if err := printScorecard(cmd, outcome.Scorecard, x.g.rel(dir)); err != nil {
		return err
	}
	if outcome.Interrupted {
		info(cmd, "Stopped early: the scorecard covers only the runs that finished.")
		if f.upload {
			info(cmd, "Not uploading a session that stopped early. To upload what finished: lightsage upload %s", outcome.Session.ID)
		}
		return &Error{Code: ExitInterrupt, rendered: true}
	}
	if f.upload {
		if err := uploadAfterRun(ctx, cmd, x.g, outcome.Session.ID, cfg, f.includeTranscripts, d); err != nil {
			return err
		}
	}
	if quickNote != "" {
		info(cmd, "%s", quickNote)
	}
	if failed := config.Failed(thresholds, outcome.Scorecard.Scores); len(failed) > 0 {
		info(cmd, "Failed --fail-on: %s", strings.Join(failed, "; "))
		return &Error{Code: ExitFailed, msg: "Failed --fail-on: " + strings.Join(failed, "; "), rendered: true}
	}
	return nil
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
