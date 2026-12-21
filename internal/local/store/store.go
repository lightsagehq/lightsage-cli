package store

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/lightsagehq/lightsage-cli/internal/local/ids"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

const (
	Dir          = ".lightsage"
	KeepSessions = 10

	sessionFile   = "session.json"
	scorecardFile = "scorecard.json"
	resultsDir    = "results"
)

var runID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

type Error struct{ msg string }

func (e *Error) Error() string { return e.msg }

func errorf(format string, a ...any) error { return &Error{fmt.Sprintf(format, a...)} }

type StoredSession struct {
	Session   types.Session
	Scorecard types.Scorecard
}

type Store struct {
	Root    string
	RunsDir string
}

func New(root string) *Store { return &Store{Root: root, RunsDir: filepath.Join(root, "runs")} }

func At(cwd string) *Store { return New(filepath.Join(cwd, Dir)) }

type SessionInit struct {
	Command    string
	StartedAt  string
	Agents     []types.AgentID
	JudgeAgent types.AgentID
	ConfigHash string
}

func (s *Store) StartSession(init SessionInit, now time.Time) (*SessionWriter, error) {
	if err := PrivateDirs(s.Root, s.RunsDir); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(s.Root, ".gitignore"), []byte("*\n"), 0o600); err != nil {
		return nil, err
	}
	session := types.Session{ID: ids.Session(now), Command: init.Command, StartedAt: init.StartedAt, Agents: init.Agents, JudgeAgent: init.JudgeAgent, ConfigHash: init.ConfigHash, RunIDs: []string{}}
	w, err := newWriter(s, session)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(w.Dir, 0o700); err != nil {
		return nil, err
	}
	return w, w.write(sessionFile, jsonText(session))
}

func (s *Store) SessionDir(id string) (string, error) {
	if !runID.MatchString(id) {
		return "", errorf("Invalid session id: %s", id)
	}
	return filepath.Join(s.RunsDir, id), nil
}

// ListSessions returns the sessions newest first.
func (s *Store) ListSessions() ([]types.Session, error) {
	entries, err := os.ReadDir(s.RunsDir)
	if errors.Is(err, fs.ErrNotExist) {
		return []types.Session{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []types.Session{}
	for _, e := range entries {
		if !runID.MatchString(e.Name()) {
			continue
		}
		var session types.Session
		ok, err := readJSON(filepath.Join(s.RunsDir, e.Name(), sessionFile), &session)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, session)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].StartedAt != out[j].StartedAt {
			return out[i].StartedAt > out[j].StartedAt
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

func (s *Store) ReadSession(id string) (types.Session, error) {
	dir, err := s.SessionDir(id)
	if err != nil {
		return types.Session{}, err
	}
	var session types.Session
	ok, err := readJSON(filepath.Join(dir, sessionFile), &session)
	if err != nil {
		return session, err
	}
	if !ok {
		return session, errorf("No run %s in %s", id, s.RunsDir)
	}
	return session, nil
}

func (s *Store) ReadScorecard(id string) (*types.Scorecard, error) {
	dir, err := s.SessionDir(id)
	if err != nil {
		return nil, err
	}
	var card types.Scorecard
	ok, err := readJSON(filepath.Join(dir, scorecardFile), &card)
	if err != nil || !ok {
		return nil, err
	}
	return &card, nil
}

func (s *Store) ReadResults(id string) ([]types.RunResult, error) {
	session, err := s.ReadSession(id)
	if err != nil {
		return nil, err
	}
	dir, _ := s.SessionDir(id)
	out := []types.RunResult{}
	for _, r := range session.RunIDs {
		file, err := runPath(r, "result.json")
		if err != nil {
			return nil, err
		}
		var result types.RunResult
		ok, err := readJSON(filepath.Join(dir, file), &result)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, result)
		}
	}
	return out, nil
}

func (s *Store) ReadTranscript(id, run string) (types.Transcript, error) {
	dir, err := s.SessionDir(id)
	if err != nil {
		return types.Transcript{}, err
	}
	rel, err := runPath(run, "transcript.jsonl")
	if err != nil {
		return types.Transcript{}, err
	}
	file := filepath.Join(dir, rel)
	data, err := os.ReadFile(file)
	if err != nil {
		return types.Transcript{}, err
	}
	var lines [][]byte
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 1<<20), 1<<30)
	for scanner.Scan() {
		if len(scanner.Bytes()) > 0 {
			lines = append(lines, slices.Clone(scanner.Bytes()))
		}
	}
	if err := scanner.Err(); err != nil {
		return types.Transcript{}, err
	}
	if len(lines) == 0 {
		return types.Transcript{}, errorf("Empty transcript: %s", file)
	}
	var header struct {
		Meta types.TranscriptMeta `json:"meta"`
	}
	if err := json.Unmarshal(lines[0], &header); err != nil {
		return types.Transcript{}, err
	}
	t := types.Transcript{Meta: header.Meta, Events: []types.Event{}}
	for _, line := range lines[1:] {
		var e types.Event
		if err := json.Unmarshal(line, &e); err != nil {
			return types.Transcript{}, err
		}
		t.Events = append(t.Events, e)
	}
	return t, nil
}

// ReadDiff returns the run's saved `git diff`; the error is fs.ErrNotExist when none was saved.
func (s *Store) ReadDiff(id, run string) (string, error) {
	dir, err := s.SessionDir(id)
	if err != nil {
		return "", err
	}
	rel, err := runPath(run, "diff.patch")
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(filepath.Join(dir, rel))
	return string(data), err
}

// OpenSession gives a writer for an existing session, to rewrite its results and scorecard.
func (s *Store) OpenSession(id string) (*SessionWriter, error) {
	session, err := s.ReadSession(id)
	if err != nil {
		return nil, err
	}
	return newWriter(s, session)
}

// LastFailedEvalIDs lists eval ids that missed at least once in the newest session that ran Agent Experience evals.
func (s *Store) LastFailedEvalIDs() ([]string, error) {
	sessions, err := s.ListSessions()
	if err != nil {
		return nil, err
	}
	for _, session := range sessions {
		card, err := s.ReadScorecard(session.ID)
		if err != nil {
			return nil, err
		}
		if card == nil {
			continue
		}
		var items []types.ItemScore
		for _, i := range card.Items {
			if i.Kind == types.Experience {
				items = append(items, i)
			}
		}
		if len(items) > 0 {
			out := []string{}
			for _, i := range items {
				if i.Misses > 0 {
					out = append(out, i.ItemID)
				}
			}
			return out, nil
		}
	}
	return []string{}, nil
}

func hasExperience(card *types.Scorecard) bool {
	if card == nil {
		return false
	}
	for _, i := range card.Items {
		if i.Kind == types.Experience {
			return true
		}
	}
	return false
}

// ComparePair picks the two sessions to compare. It defaults to the newest two that ran Agent Experience evals;
// given only a before session, it compares that with the newest later one that did.
func (s *Store) ComparePair(beforeID, afterID string) (before, after StoredSession, err error) {
	if beforeID != "" && afterID != "" {
		if before, err = s.loadScored(beforeID); err != nil {
			return
		}
		after, err = s.loadScored(afterID)
		return
	}
	sessions, err := s.ListSessions()
	if err != nil {
		return
	}
	if beforeID != "" {
		if before, err = s.loadScored(beforeID); err != nil {
			return
		}
		if !hasExperience(&before.Scorecard) {
			err = errorf("Run %s has no Agent Experience evals to compare", beforeID)
			return
		}
		for _, session := range sessions {
			if session.ID == beforeID {
				break
			}
			card, e := s.ReadScorecard(session.ID)
			if e != nil {
				return before, after, e
			}
			if hasExperience(card) {
				return before, StoredSession{session, *card}, nil
			}
		}
		err = errorf("No run after %s has Agent Experience evals. Run `lightsage eval run` again first", beforeID)
		return
	}
	scored := []StoredSession{}
	for _, session := range sessions {
		if afterID != "" && len(scored) == 0 && session.ID != afterID {
			continue
		}
		card, e := s.ReadScorecard(session.ID)
		if e != nil {
			return before, after, e
		}
		if hasExperience(card) {
			scored = append(scored, StoredSession{session, *card})
		}
		if len(scored) == 2 {
			return scored[1], scored[0], nil
		}
	}
	err = errorf("Compare needs two runs with Agent Experience evals. Run `lightsage eval run` again first")
	return
}

func (s *Store) Prune(keep int) ([]string, error) {
	sessions, err := s.ListSessions()
	if err != nil {
		return nil, err
	}
	removed := []string{}
	if len(sessions) <= keep {
		return removed, nil
	}
	for _, session := range sessions[keep:] {
		dir, err := s.SessionDir(session.ID)
		if err != nil {
			return nil, err
		}
		if err := os.RemoveAll(dir); err != nil {
			return nil, err
		}
		removed = append(removed, session.ID)
	}
	return removed, nil
}

func (s *Store) loadScored(id string) (StoredSession, error) {
	session, err := s.ReadSession(id)
	if err != nil {
		return StoredSession{}, err
	}
	card, err := s.ReadScorecard(id)
	if err != nil {
		return StoredSession{}, err
	}
	if card == nil {
		return StoredSession{}, errorf("Run %s has no scorecard", id)
	}
	return StoredSession{session, *card}, nil
}

type SessionWriter struct {
	store   *Store
	Session types.Session
	Dir     string
}

func newWriter(s *Store, session types.Session) (*SessionWriter, error) {
	dir, err := s.SessionDir(session.ID)
	if err != nil {
		return nil, err
	}
	return &SessionWriter{store: s, Session: session, Dir: dir}, nil
}

func (w *SessionWriter) ID() string { return w.Session.ID }

// WriteTranscript returns the path relative to the session folder, for RunResult.TranscriptPath.
func (w *SessionWriter) WriteTranscript(t types.Transcript) (string, error) {
	rel, err := runPath(t.Meta.RunID, "transcript.jsonl")
	if err != nil {
		return "", err
	}
	var b strings.Builder
	header, _ := json.Marshal(map[string]any{"meta": t.Meta})
	b.Write(header)
	b.WriteByte('\n')
	for _, e := range t.Events {
		line, err := json.Marshal(e)
		if err != nil {
			return "", err
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	return rel, w.write(rel, b.String())
}

func (w *SessionWriter) WriteCapture(run string, c types.Capture) error {
	rel, err := runPath(run, "capture.json")
	if err != nil {
		return err
	}
	return w.write(rel, jsonText(c))
}

func (w *SessionWriter) WriteDiff(run, patch string) error {
	rel, err := runPath(run, "diff.patch")
	if err != nil {
		return err
	}
	return w.write(rel, patch)
}

func (w *SessionWriter) WriteResult(r types.RunResult) error {
	rel, err := runPath(r.Run.ID, "result.json")
	if err != nil {
		return err
	}
	if err := w.write(rel, jsonText(r)); err != nil {
		return err
	}
	if !slices.Contains(w.Session.RunIDs, r.Run.ID) {
		w.Session.RunIDs = append(w.Session.RunIDs, r.Run.ID)
		return w.write(sessionFile, jsonText(w.Session))
	}
	return nil
}

func (w *SessionWriter) WriteScorecard(card types.Scorecard) error {
	return w.write(scorecardFile, jsonText(card))
}

// Finish records the end time and keeps only the newest sessions.
func (w *SessionWriter) Finish(endedAt time.Time) error {
	w.Session.EndedAt = ids.ISO(endedAt)
	if err := w.write(sessionFile, jsonText(w.Session)); err != nil {
		return err
	}
	_, err := w.store.Prune(KeepSessions)
	return err
}

func (w *SessionWriter) write(rel, content string) error {
	return WriteAtomic(filepath.Join(w.Dir, rel), []byte(content), 0o600)
}

func runPath(run, file string) (string, error) {
	if !runID.MatchString(run) {
		return "", errorf("Invalid run id: %s", run)
	}
	return filepath.Join(resultsDir, run, file), nil
}

func jsonText(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
	return b.String()
}

// PrivateDirs creates each folder, or makes an existing one, readable only by the user.
func PrivateDirs(dirs ...string) error {
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// WriteAtomic writes through a temporary file and a rename, so readers never see half a file.
func WriteAtomic(file string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	tmp := fmt.Sprintf("%s.%d-%s.tmp", file, os.Getpid(), hex.EncodeToString(suffix))
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	if err := os.Rename(tmp, file); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func readJSON(file string, v any) (bool, error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(data, v)
}
