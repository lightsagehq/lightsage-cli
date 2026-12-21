package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/lightsagehq/lightsage-cli/internal/local/ids"
	"github.com/lightsagehq/lightsage-cli/internal/local/judge"
	"github.com/lightsagehq/lightsage-cli/internal/local/redact"
	"github.com/lightsagehq/lightsage-cli/internal/local/report"
	"github.com/lightsagehq/lightsage-cli/internal/local/store"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

const DefaultTimeout = 600

type SessionOptions struct {
	Command string
	Config  *types.Config
	// ConfigText is the lightsage.yaml text, hashed into the session.
	ConfigText string
	// ConfigDir is the folder that the config's relative paths resolve from.
	ConfigDir string
	Runs      []types.Run
	Agents    []SelectedAgent
	// JudgeAgent judges criteria and undecided captures; nil leaves them undecided.
	JudgeAgent *SelectedAgent
	Runner     types.Runner
	Image      string
	Store      *store.Store
	Parallel   int
	// Timeout is the seconds per run.
	Timeout float64
	// Env is the host environment that named secrets are read from.
	Env      map[string]string
	Progress Progress
	// HandleSignals removes every container and stops starting runs on Ctrl-C, SIGTERM or SIGHUP; a second one exits.
	HandleSignals bool
	Interrupt     InterruptOptions
	// AllowOutsidePaths lets config paths point outside the config's folder.
	AllowOutsidePaths bool
}

type SessionOutcome struct {
	Session     types.Session
	Scorecard   types.Scorecard
	Results     []types.RunResult
	Interrupted bool
}

func ConfigHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func transcriptFor(r types.Run, started string, out *AgentRunOutput) types.Transcript {
	t := types.Transcript{Meta: types.TranscriptMeta{RunID: r.ID, Agent: r.Agent, StartedAt: started, EndedAt: ids.ISO(time.Now())}, Events: []types.Event{}}
	if out != nil {
		if out.StartedAt != "" {
			t.Meta.StartedAt = out.StartedAt
		}
		if out.EndedAt != "" {
			t.Meta.EndedAt = out.EndedAt
		}
		t.Meta.ExitCode = out.ExitCode
		t.Meta.TimedOut = out.TimedOut
		t.Events = out.Events
	}
	return t
}

// RunSession runs every run in a box, judges and scores them, and saves it all as one session in the store.
func RunSession(parent context.Context, o SessionOptions) (SessionOutcome, error) {
	progress := o.Progress
	if progress == nil {
		progress = Silent
	}
	timeout := o.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	tracker := NewBoxTracker(o.Runner)
	if o.Progress != nil {
		tracker.Warn = progress.Note
	}
	byID := map[types.AgentID]SelectedAgent{}
	agentIDs := []types.AgentID{}
	for _, a := range o.Agents {
		byID[a.ID] = a
		agentIDs = append(agentIDs, a.ID)
	}
	var j judge.Judge
	var judgeID types.AgentID
	if o.JudgeAgent != nil {
		j = AgentJudge(tracker, o.Image, *o.JudgeAgent, 0)
		judgeID = o.JudgeAgent.ID
	}

	writer, err := o.Store.StartSession(store.SessionInit{
		Command: o.Command, StartedAt: ids.ISO(time.Now()), Agents: agentIDs, JudgeAgent: judgeID, ConfigHash: ConfigHash(o.ConfigText),
	}, time.Now())
	if err != nil {
		return SessionOutcome{}, err
	}

	stopListening := func() {}
	if o.HandleSignals {
		opts := o.Interrupt
		opts.OnFirst = func() {
			cancel()
			progress.Note("Stopping: removing containers… (press Ctrl-C again to quit now)")
		}
		stopListening = OnInterrupt(tracker.CloseAll, opts)
	}
	configSecrets := []string{}
	for _, name := range o.Config.Secrets {
		if v := o.Env[name]; v != "" {
			configSecrets = append(configSecrets, v)
		}
	}

	var writes sync.Mutex
	done := 0
	runOne := func(r types.Run, _ int) (*types.RunResult, error) {
		agent, ok := byID[r.Agent]
		if !ok {
			return nil, fmt.Errorf("No signed-in agent for %s", r.Agent)
		}
		started := time.Now()
		var out *AgentRunOutput
		status := types.StatusCompleted
		errText := ""
		setup, err := Setup(r, SetupContext{Config: o.Config, BaseDir: o.ConfigDir, Driver: agent.Driver, Env: o.Env, AllowOutsidePaths: o.AllowOutsidePaths})
		if err == nil {
			var res AgentRunOutput
			res, err = RunAgentInBox(ctx, AgentRunInput{
				Tracker: tracker, Image: o.Image, Driver: agent.Driver, Credentials: agent.Credentials, Model: agent.Model,
				Prompt: PromptWithNotes(r.Prompt, setup.Notes), WebSearch: true, Timeout: timeout, Setup: setup,
				Diff: r.Kind == types.Experience, Labels: map[string]string{"lightsage.run": r.ID},
			})
			if err == nil {
				out = &res
				switch {
				case res.TimedOut:
					status = types.StatusTimedOut
				case res.Error != "":
					status = types.StatusError
				}
				errText = res.Error
			}
		}
		if err != nil {
			status = types.StatusError
			secrets := append([]string{}, configSecrets...)
			for _, v := range agent.Credentials.Env {
				secrets = append(secrets, v)
			}
			errText = redact.String(err.Error(), secrets)
		}
		if ctx.Err() != nil {
			return nil, nil
		}

		t := transcriptFor(r, ids.ISO(started), out)
		writes.Lock()
		path, err := writer.WriteTranscript(t)
		if err == nil && out != nil && out.Diff != nil {
			err = writer.WriteDiff(r.ID, *out.Diff)
		}
		if err == nil && out != nil && out.SetupDiff != nil {
			err = writer.WriteSetupDiff(r.ID, *out.SetupDiff)
		}
		writes.Unlock()
		if err != nil {
			return nil, err
		}
		in := EvaluateInput{Config: o.Config, Run: r, Transcript: t, Status: status, Error: errText, Judge: j, TranscriptPath: path, DurationMs: time.Since(started).Milliseconds()}
		if out != nil {
			in.Diff, in.Files = out.Diff, out.Files
		}
		result := EvaluateRun(ctx, in)
		if ctx.Err() != nil {
			return nil, nil
		}
		writes.Lock()
		defer writes.Unlock()
		if err := writer.WriteCapture(r.ID, result.Capture); err != nil {
			return nil, err
		}
		if err := writer.WriteResult(result); err != nil {
			return nil, err
		}
		done++
		progress.Finished(result, done, len(o.Runs))
		return &result, nil
	}

	progress.Start(len(o.Runs), agentIDs, o.Parallel)
	finished, err := Pool(ctx, o.Runs, o.Parallel, runOne)
	stopListening()
	tracker.CloseAll()
	if err != nil {
		return SessionOutcome{}, err
	}
	results := []types.RunResult{}
	for _, r := range finished {
		if r != nil {
			results = append(results, *r)
		}
	}
	card := report.ScoreRuns(results, o.Config, report.Meta{SessionID: writer.ID(), CreatedAt: writer.Session.StartedAt})
	if err := writer.WriteScorecard(card); err != nil {
		return SessionOutcome{}, err
	}
	if err := writer.Finish(time.Now()); err != nil {
		return SessionOutcome{}, err
	}
	return SessionOutcome{Session: writer.Session, Scorecard: card, Results: results, Interrupted: ctx.Err() != nil}, nil
}

type RejudgeOptions struct {
	Config    *types.Config
	Store     *store.Store
	SessionID string
	// RunID limits it to one run; empty is every run in the session.
	RunID    string
	Judge    judge.Judge
	Progress Progress
}

// RejudgeSession captures, checks and judges stored transcripts again with the current config, and rescores the session.
func RejudgeSession(ctx context.Context, o RejudgeOptions) (types.Scorecard, []types.RunResult, error) {
	progress := o.Progress
	if progress == nil {
		progress = Silent
	}
	previous, err := o.Store.ReadResults(o.SessionID)
	if err != nil {
		return types.Scorecard{}, nil, err
	}
	if o.RunID != "" && !containsRun(previous, o.RunID) {
		return types.Scorecard{}, nil, fmt.Errorf("No run %s in session %s", o.RunID, o.SessionID)
	}
	writer, err := o.Store.OpenSession(o.SessionID)
	if err != nil {
		return types.Scorecard{}, nil, err
	}
	targets := []types.RunResult{}
	for _, r := range previous {
		if o.RunID == "" || r.Run.ID == o.RunID {
			targets = append(targets, r)
		}
	}
	updated := map[string]types.RunResult{}
	for i, old := range targets {
		t, err := o.Store.ReadTranscript(o.SessionID, old.Run.ID)
		if err != nil {
			return types.Scorecard{}, nil, err
		}
		diff, err := o.Store.ReadDiff(o.SessionID, old.Run.ID)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return types.Scorecard{}, nil, err
		}
		in := EvaluateInput{Config: o.Config, Run: old.Run, Transcript: t, Status: old.Status, Error: old.Error, Judge: o.Judge, TranscriptPath: old.TranscriptPath, DurationMs: old.DurationMs, Files: old.WorkspaceFiles}
		if err == nil {
			in.Diff = &diff
		}
		started := time.Now()
		result := EvaluateRun(ctx, in)
		if err := writer.WriteCapture(old.Run.ID, result.Capture); err != nil {
			return types.Scorecard{}, nil, err
		}
		if err := writer.WriteResult(result); err != nil {
			return types.Scorecard{}, nil, err
		}
		updated[old.Run.ID] = result
		judged := result
		judged.DurationMs = time.Since(started).Milliseconds()
		progress.Finished(judged, i+1, len(targets))
	}
	results := make([]types.RunResult, len(previous))
	for i, r := range previous {
		if u, ok := updated[r.Run.ID]; ok {
			r = u
		}
		results[i] = r
	}
	card := report.ScoreRuns(results, o.Config, report.Meta{SessionID: o.SessionID, CreatedAt: writer.Session.StartedAt})
	return card, results, writer.WriteScorecard(card)
}

func containsRun(results []types.RunResult, id string) bool {
	for _, r := range results {
		if r.Run.ID == id {
			return true
		}
	}
	return false
}
