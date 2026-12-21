package store

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/lightsagehq/lightsage-cli/internal/local/ids"
	"github.com/lightsagehq/lightsage-cli/internal/local/report"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

func emptyCapture() types.Capture {
	return types.Capture{
		Searches: []types.CaptureSearch{}, PagesRead: []types.CapturePage{}, PagesCited: []types.CapturePage{}, Mentions: []types.BrandMention{},
		Commands: []types.CaptureCommand{}, MCPCalls: []types.CaptureMCPCall{}, HTTPCalls: []types.CaptureHTTPCall{}, SkillsUsed: []types.CaptureSkill{},
	}
}

type fixture struct {
	t     *testing.T
	cwd   string
	store *Store
	clock time.Time
}

func newFixture(t *testing.T) *fixture {
	cwd := t.TempDir()
	return &fixture{t: t, cwd: cwd, store: At(cwd), clock: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)}
}

func (f *fixture) session(items []types.ItemScore, command string) *SessionWriter {
	f.clock = f.clock.Add(time.Minute)
	w, err := f.store.StartSession(SessionInit{Command: command, StartedAt: ids.ISO(f.clock), Agents: []types.AgentID{"claude-code:claude-sonnet-5-5"}, ConfigHash: "abc"}, f.clock)
	if err != nil {
		f.t.Fatal(err)
	}
	scores := report.EmptyScores()
	exp := types.ScoreCount{}
	for _, i := range items {
		exp.Misses += i.Misses
		exp.Total += i.Total
	}
	scores[types.Experience] = exp
	if err := w.WriteScorecard(types.Scorecard{SessionID: w.ID(), CreatedAt: ids.ISO(f.clock), Agents: w.Session.Agents, Scores: scores, Items: items, Findings: []types.Finding{}}); err != nil {
		f.t.Fatal(err)
	}
	if err := w.Finish(f.clock); err != nil {
		f.t.Fatal(err)
	}
	return w
}

func item(id string, misses int) types.ItemScore {
	return types.ItemScore{Kind: types.Experience, ItemID: id, EvalKind: types.KindCLI, Misses: misses, Total: 2}
}

func TestWritesAndReadsBack(t *testing.T) {
	f := newFixture(t)
	w, err := f.store.StartSession(SessionInit{Command: "check", StartedAt: "2026-12-14T10:00:00.000Z", Agents: []types.AgentID{"codex:gpt-6-1-terra"}, ConfigHash: "abc"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	run := ids.Run(types.Experience, "create-payment-intent", "codex:gpt-6-1-terra", 0)
	transcript := types.Transcript{
		Meta: types.TranscriptMeta{RunID: run, Agent: "codex:gpt-6-1-terra", StartedAt: "a", EndedAt: "b", ExitCode: types.IntPtr(0)},
		Events: []types.Event{
			{Seq: 1, Type: "command", Cmd: "stripe login", Output: "Press Enter", TimedOut: true},
			{Seq: 2, Type: "final", Text: "Stuck on login"},
		},
	}
	path, err := w.WriteTranscript(transcript)
	if err != nil {
		t.Fatal(err)
	}
	_ = w.WriteCapture(run, emptyCapture())
	_ = w.WriteDiff(run, "diff --git a/x b/x\n")
	result := types.RunResult{
		Run:    types.Run{ID: run, Kind: types.Experience, ItemID: "create-payment-intent", EvalKind: types.KindCLI, Agent: "codex:gpt-6-1-terra", Prompt: "p"},
		Status: types.StatusCompleted, TranscriptPath: path, Capture: emptyCapture(),
		RuleVerdicts:  []types.RuleVerdict{{RuleID: "no_blocking_prompt", Message: "Blocked on `stripe login`", Seqs: []int{1}}},
		JudgeVerdicts: []types.JudgeVerdict{}, Miss: true, Findings: []types.Finding{}, DurationMs: 10,
	}
	_ = w.WriteResult(result)
	_ = w.WriteResult(result)

	if run != "experience.create-payment-intent.codex_gpt-6-1-terra.0" || path != filepath.Join("results", run, "transcript.jsonl") {
		t.Fatal(run, path)
	}
	got, err := f.store.ReadTranscript(w.ID(), run)
	if err != nil || !reflect.DeepEqual(got, transcript) {
		t.Fatalf("%#v %v", got, err)
	}
	results, _ := f.store.ReadResults(w.ID())
	if !reflect.DeepEqual(results, []types.RunResult{result}) {
		t.Fatalf("%#v", results)
	}
	session, _ := f.store.ReadSession(w.ID())
	if !reflect.DeepEqual(session.RunIDs, []string{run}) {
		t.Fatal(session.RunIDs)
	}
	if diff, _ := f.store.ReadDiff(w.ID(), run); diff != "diff --git a/x b/x\n" {
		t.Fatal(diff)
	}
	if data, _ := os.ReadFile(filepath.Join(f.cwd, ".lightsage/.gitignore")); string(data) != "*\n" {
		t.Fatal(string(data))
	}
}

func TestKeepsNewestSessions(t *testing.T) {
	f := newFixture(t)
	made := []string{}
	for i := 0; i < 12; i++ {
		made = append(made, f.session([]types.ItemScore{item("a", 0)}, "eval run").ID())
	}
	entries, _ := os.ReadDir(f.store.RunsDir)
	kept := []string{}
	for _, e := range entries {
		kept = append(kept, e.Name())
	}
	want := append([]string{}, made[2:]...)
	sort.Strings(want)
	sort.Strings(kept)
	if !reflect.DeepEqual(kept, want) {
		t.Fatal(kept)
	}
	sessions, _ := f.store.ListSessions()
	listed := []string{}
	for _, s := range sessions {
		listed = append(listed, s.ID)
	}
	for i, j := 0, len(want)-1; i < j; i, j = i+1, j-1 {
		want[i], want[j] = want[j], want[i]
	}
	reversed := append([]string{}, made[2:]...)
	for i, j := 0, len(reversed)-1; i < j; i, j = i+1, j-1 {
		reversed[i], reversed[j] = reversed[j], reversed[i]
	}
	if !reflect.DeepEqual(listed, reversed) {
		t.Fatal(listed)
	}
}

func TestLastFailedEvalIDs(t *testing.T) {
	f := newFixture(t)
	if got, _ := f.store.LastFailedEvalIDs(); len(got) != 0 {
		t.Fatal(got)
	}
	f.session([]types.ItemScore{item("a", 1), item("b", 0)}, "eval run")
	f.session([]types.ItemScore{item("a", 0), item("b", 2), item("c", 1)}, "eval run")
	f.session([]types.ItemScore{{Kind: types.Discovery, ItemID: "p", Misses: 1, Total: 1}}, "check")
	if got, _ := f.store.LastFailedEvalIDs(); !reflect.DeepEqual(got, []string{"b", "c"}) {
		t.Fatal(got)
	}
}

func TestComparePair(t *testing.T) {
	f := newFixture(t)
	var se *Error
	if _, _, err := f.store.ComparePair("", ""); !errors.As(err, &se) {
		t.Fatal(err)
	}
	first := f.session([]types.ItemScore{item("a", 2)}, "eval run")
	second := f.session([]types.ItemScore{item("a", 1)}, "eval run")
	discoveryOnly := f.session([]types.ItemScore{{Kind: types.Discovery, ItemID: "p", Misses: 1, Total: 1}}, "check")
	third := f.session([]types.ItemScore{item("a", 0)}, "eval run")

	before, after, err := f.store.ComparePair("", "")
	if err != nil || before.Session.ID != second.ID() || after.Session.ID != third.ID() {
		t.Fatal(err, before.Session.ID, after.Session.ID)
	}
	before, _, _ = f.store.ComparePair(first.ID(), third.ID())
	if before.Scorecard.Scores[types.Experience].Misses != 2 {
		t.Fatal(before.Scorecard.Scores)
	}
	before, after, _ = f.store.ComparePair("", second.ID())
	if before.Session.ID != first.ID() || after.Session.ID != second.ID() {
		t.Fatal(before.Session.ID, after.Session.ID)
	}
	before, after, err = f.store.ComparePair(first.ID(), "")
	if err != nil || before.Session.ID != first.ID() || after.Session.ID != third.ID() {
		t.Fatal(err, before.Session.ID, after.Session.ID)
	}
	if _, _, err := f.store.ComparePair(third.ID(), ""); !errors.As(err, &se) {
		t.Fatal(err)
	}
	if _, _, err := f.store.ComparePair(discoveryOnly.ID(), ""); !errors.As(err, &se) || !strings.Contains(err.Error(), "no Agent Experience evals") {
		t.Fatal(err)
	}
	if _, _, err := f.store.ComparePair("nope", ""); err == nil {
		t.Fatal("unknown before id")
	}
}

func TestRejectsEscapingIDs(t *testing.T) {
	var se *Error
	if _, err := At(t.TempDir()).ReadSession("../etc"); !errors.As(err, &se) {
		t.Fatal(err)
	}
}

func TestRunsArePrivateToTheUser(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Unix modes on Windows")
	}
	f := newFixture(t)
	if err := os.MkdirAll(f.store.RunsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	w := f.session(nil, "check")
	run := ids.Run(types.Experience, "e", "codex:gpt-6-1-terra", 0)
	path, err := w.WriteTranscript(types.Transcript{Meta: types.TranscriptMeta{RunID: run}})
	if err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]os.FileMode{
		f.store.RunsDir:                          0o700,
		w.Dir:                                    0o700,
		filepath.Dir(filepath.Join(w.Dir, path)): 0o700,
		filepath.Join(w.Dir, path):               0o600,
	} {
		info, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s: mode %v, want %v", file, info.Mode().Perm(), want)
		}
	}
}
