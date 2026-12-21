package report

import (
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/lightsagehq/lightsage-cli/internal/local/checks"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

var severityOrder = map[string]int{"error": 0, "warning": 1, "info": 2}

var missRules = map[string]bool{"brand-not-mentioned": true, "lost-to-competitor": true}

// RunMiss: discovery, the brand isn't mentioned; preference, the competitor won; experience, the run errored or any verdict failed.
// A run that couldn't be called either way is a miss too.
func RunMiss(r types.RunResult, cfg *types.Config) bool {
	if RunUndecided(r, cfg) {
		return true
	}
	switch r.Run.Kind {
	case types.Discovery:
		for _, m := range r.Capture.Mentions {
			if m.IsOwnBrand {
				return false
			}
		}
		return true
	case types.Preference:
		outcome := preferenceOf(r)
		return outcome != nil && outcome.Winner == "competitor"
	}
	if r.Status != types.StatusCompleted {
		return true
	}
	for _, v := range r.RuleVerdicts {
		if !v.Pass {
			return true
		}
	}
	for _, v := range r.JudgeVerdicts {
		if v.Pass != nil && !*v.Pass {
			return true
		}
	}
	return false
}

// RunUndecided says whether the run couldn't be called pass or fail: a criterion the judge didn't decide,
// a preference no one could call, or a discovery answer the judge couldn't read.
func RunUndecided(r types.RunResult, cfg *types.Config) bool {
	for _, f := range r.Findings {
		if f.RuleID == checks.Undecided {
			return true
		}
	}
	switch r.Run.Kind {
	case types.Preference:
		return checks.PreferenceUndecided(preferenceOf(r))
	case types.Experience:
		for _, v := range r.JudgeVerdicts {
			if v.Pass == nil {
				return true
			}
		}
	}
	return false
}

func preferenceOf(r types.RunResult) *types.PreferenceOutcome {
	return r.Preference
}

func itemName(cfg *types.Config, kind types.RunKind, itemID string) string {
	switch kind {
	case types.Discovery:
		for _, p := range cfg.Prompts {
			if p.ID == itemID {
				return p.Text
			}
		}
	case types.Preference:
		for _, p := range cfg.Preference {
			if p.ID == itemID {
				return p.Prompt
			}
		}
	default:
		for _, e := range cfg.Evals {
			if e.ID == itemID {
				return e.Name
			}
		}
	}
	return ""
}

// missReasons lists what a missed run gives as reasons, most telling first: what went wrong before what was missing.
func missReasons(r types.RunResult) []string {
	findings := []types.Finding{}
	for _, f := range r.Findings {
		if !missRules[f.RuleID] {
			findings = append(findings, f)
		}
	}
	sort.SliceStable(findings, func(i, j int) bool { return severityOrder[findings[i].Severity] < severityOrder[findings[j].Severity] })
	reasons := []string{}
	if r.Preference != nil && r.Preference.Winner == "competitor" {
		reasons = append(reasons, r.Preference.Reasons...)
	}
	reasons = append(reasons, r.Error)
	for _, f := range findings {
		if f.Severity == "error" {
			reasons = append(reasons, f.Message)
		}
	}
	for _, v := range r.JudgeVerdicts {
		switch {
		case v.Pass == nil:
			reasons = append(reasons, strings.TrimSuffix("Undecided: "+v.Reason, ": "))
		case !*v.Pass:
			reasons = append(reasons, v.Reason)
		}
	}
	for _, v := range r.RuleVerdicts {
		if !v.Pass {
			reasons = append(reasons, v.Message)
		}
	}
	for _, f := range findings {
		if f.Severity != "error" {
			reasons = append(reasons, f.Message)
		}
	}
	out := []string{}
	for _, r := range reasons {
		if strings.TrimSpace(r) != "" {
			out = append(out, r)
		}
	}
	return out
}

func mostCommon(values []string) string {
	counts := map[string]int{}
	best, bestCount := "", 0
	for _, v := range values {
		counts[v]++
	}
	for _, v := range values {
		if counts[v] > bestCount {
			best, bestCount = v, counts[v]
		}
	}
	return best
}

type group struct {
	finding  types.Finding
	messages []string
	items    map[string]bool
}

// GroupFindings keeps one finding per rule, item and key, with every run it came from. Identical messages across items merge too.
func GroupFindings(findings []types.Finding) []types.Finding {
	var order []string
	groups := map[string]*group{}
	for _, f := range findings {
		key := f.Key
		if key == "" {
			key = f.Message
		}
		id := strings.Join([]string{string(f.Score), f.RuleID, f.ItemID, key}, "\x00")
		g, ok := groups[id]
		if !ok {
			copied := f
			copied.Runs = []types.RunRef{}
			g = &group{finding: copied, items: map[string]bool{f.ItemID: true}}
			groups[id] = g
			order = append(order, id)
		}
		g.finding.Runs = append(g.finding.Runs, f.Runs...)
		g.messages = append(g.messages, f.Message)
		if severityOrder[f.Severity] < severityOrder[g.finding.Severity] {
			g.finding.Severity = f.Severity
		}
	}
	var mergedOrder []string
	merged := map[string]*group{}
	for _, id := range order {
		g := groups[id]
		if m := mostCommon(g.messages); m != "" {
			g.finding.Message = m
		}
		mid := strings.Join([]string{string(g.finding.Score), g.finding.RuleID, g.finding.Message}, "\x00")
		existing, ok := merged[mid]
		if !ok {
			merged[mid] = g
			mergedOrder = append(mergedOrder, mid)
			continue
		}
		existing.finding.Runs = append(existing.finding.Runs, g.finding.Runs...)
		for i := range g.items {
			existing.items[i] = true
		}
		if len(existing.items) > 1 {
			existing.finding.ItemID = ""
		}
	}
	out := []types.Finding{}
	for _, id := range mergedOrder {
		out = append(out, merged[id].finding)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if severityOrder[a.Severity] != severityOrder[b.Severity] {
			return severityOrder[a.Severity] < severityOrder[b.Severity]
		}
		if len(a.Runs) != len(b.Runs) {
			return len(a.Runs) > len(b.Runs)
		}
		return slices.Index(types.RunKinds, a.Score) < slices.Index(types.RunKinds, b.Score)
	})
	return out
}

type Meta struct {
	SessionID string
	CreatedAt string
}

func EmptyScores() map[types.RunKind]types.ScoreCount {
	out := map[types.RunKind]types.ScoreCount{}
	for _, k := range types.RunKinds {
		out[k] = types.ScoreCount{}
	}
	return out
}

func ScoreRuns(results []types.RunResult, cfg *types.Config, meta Meta) types.Scorecard {
	scores := EmptyScores()
	type item struct {
		types.ItemScore
		reasons []string
	}
	var order []string
	items := map[string]*item{}
	agents := []types.AgentID{}
	all := []types.Finding{}
	for _, r := range results {
		run := r.Run
		all = append(all, r.Findings...)
		if !slices.Contains(agents, run.Agent) {
			agents = append(agents, run.Agent)
		}
		miss := RunMiss(r, cfg)
		s := scores[run.Kind]
		s.Total++
		key := string(run.Kind) + "\x00" + run.ItemID
		it, ok := items[key]
		if !ok {
			it = &item{ItemScore: types.ItemScore{Kind: run.Kind, ItemID: run.ItemID, EvalKind: run.EvalKind, Name: itemName(cfg, run.Kind, run.ItemID)}}
			items[key] = it
			order = append(order, key)
		}
		it.Total++
		if miss {
			s.Misses++
			it.Misses++
			if !slices.Contains(it.AgentsMissed, run.Agent) {
				it.AgentsMissed = append(it.AgentsMissed, run.Agent)
			}
			if reasons := missReasons(r); len(reasons) > 0 {
				it.reasons = append(it.reasons, reasons[0])
			}
		}
		scores[run.Kind] = s
	}
	list := []types.ItemScore{}
	for _, key := range order {
		it := items[key]
		it.TopReason = mostCommon(it.reasons)
		list = append(list, it.ItemScore)
	}
	sort.SliceStable(list, func(i, j int) bool {
		return slices.Index(types.RunKinds, list[i].Kind) < slices.Index(types.RunKinds, list[j].Kind)
	})
	if meta.CreatedAt == "" {
		meta.CreatedAt = time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	}
	return types.Scorecard{SessionID: meta.SessionID, CreatedAt: meta.CreatedAt, Agents: agents, Scores: scores, Items: list, Findings: GroupFindings(all)}
}
