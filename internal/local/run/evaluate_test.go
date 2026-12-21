package run

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/lightsagehq/lightsage-cli/internal/local/judge"
	"github.com/lightsagehq/lightsage-cli/internal/local/testutil"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

// replyJudge answers every prompt with reply and keeps the prompts it was given.
func replyJudge(prompts *[]string, reply string) judge.Func {
	return func(_ context.Context, prompt string) (string, error) {
		*prompts = append(*prompts, prompt)
		return reply, nil
	}
}

// Answers the capture's phrase matching misreads, in either direction. The judge decides all of them.
func TestJudgeDecidesEveryDiscoveryAnswer(t *testing.T) {
	type want struct {
		recommended bool
		rank        int
	}
	cases := []struct {
		name, answer, reply string
		want                map[string]want
	}{
		{
			name:   "negation after the phrase, read as a brand win",
			answer: "My pick wouldn't be Stripe; go with Adyen.",
			reply:  `{"mentions":[{"brand":"Stripe","recommended":false,"seqs":[1]},{"brand":"Adyen","recommended":true,"seqs":[1]}]}`,
			want:   map[string]want{"Stripe": {}, "Adyen": {recommended: true}},
		},
		{
			name:   "negated phrase naming no brand, read as rejecting the next one",
			answer: "I wouldn't recommend that here; Adyen is better. Stripe is fine for small shops.",
			reply:  `{"mentions":[{"brand":"Adyen","recommended":true,"seqs":[1]},{"brand":"Stripe","recommended":false,"seqs":[1]}]}`,
			want:   map[string]want{"Adyen": {recommended: true}, "Stripe": {}},
		},
		{
			name:   "emphasis, read as a rejection; ranks still come from the list",
			answer: "Options:\n1. Stripe - popular\n2. Adyen - enterprise\n\nI can't recommend Stripe enough.",
			reply:  `{"mentions":[{"brand":"Stripe","recommended":true,"seqs":[1]},{"brand":"Adyen","recommended":false,"seqs":[1]}]}`,
			want:   map[string]want{"Stripe": {recommended: true, rank: 1}, "Adyen": {rank: 2}},
		},
		{
			name:   "a brand the cited answer never names is dropped",
			answer: "Stripe is the one to use.",
			reply:  `{"mentions":[{"brand":"Stripe","recommended":true,"seqs":[1]},{"brand":"Adyen","recommended":true,"seqs":[1]}]}`,
			want:   map[string]want{"Stripe": {recommended: true}},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var prompts []string
			answer := testutil.Transcript([]types.Event{{Type: "final", Text: c.answer}})
			r := EvaluateRun(context.Background(), EvaluateInput{
				Config: testutil.Config(), Run: testutil.Run(types.Discovery, "best-payments-api", "", 0),
				Transcript: answer, Status: types.StatusCompleted, Judge: replyJudge(&prompts, c.reply),
			})
			if len(prompts) != 1 || !strings.Contains(prompts[0], "which it recommends") {
				t.Fatalf("judge prompts = %q", prompts)
			}
			got := map[string]want{}
			for _, m := range r.Capture.Mentions {
				got[m.Brand] = want{recommended: m.Recommended, rank: m.Rank}
			}
			if len(got) != len(c.want) {
				t.Fatalf("mentions = %+v, want %+v", r.Capture.Mentions, c.want)
			}
			for brand, w := range c.want {
				if got[brand] != w {
					t.Fatalf("%s = %+v, want %+v (mentions %+v)", brand, got[brand], w, r.Capture.Mentions)
				}
			}
		})
	}
}

// Without the judge's reading, an answer is undecided, however clear its wording looks: capture only matches names.
func TestRunsWithoutAJudgesReadingAreUndecided(t *testing.T) {
	answer := testutil.Transcript([]types.Event{{Type: "final", Text: "I recommend Stripe over Adyen."}})
	var prompts []string
	for name, c := range map[string]struct {
		kind  types.RunKind
		item  string
		judge judge.Judge
	}{
		"discovery, judge fails":      {types.Discovery, "best-payments-api", failingJudge{}},
		"discovery, no judge":         {types.Discovery, "best-payments-api", nil},
		"preference, judge fails":     {types.Preference, "stripe-vs-adyen", failingJudge{}},
		"preference, no judge":        {types.Preference, "stripe-vs-adyen", nil},
		"preference, judge can't say": {types.Preference, "stripe-vs-adyen", replyJudge(&prompts, `{"chose":"unclear","reasons":["It never picked one"],"seqs":[1]}`)},
	} {
		t.Run(name, func(t *testing.T) {
			r := EvaluateRun(context.Background(), EvaluateInput{
				Config: testutil.Config(), Run: testutil.Run(c.kind, c.item, "", 0),
				Transcript: answer, Status: types.StatusCompleted, Judge: c.judge,
			})
			ids := []string{}
			for _, f := range r.Findings {
				ids = append(ids, f.RuleID)
			}
			if !slices.Contains(ids, "undecided") || !r.Miss {
				t.Fatalf("findings = %q, miss = %v", ids, r.Miss)
			}
			if slices.ContainsFunc(r.Capture.Mentions, func(m types.BrandMention) bool { return m.Recommended }) {
				t.Fatalf("capture decided a recommendation: %+v", r.Capture.Mentions)
			}
		})
	}
}

func TestJudgeDecidesPreferenceWhenTheCaptureSaysTheBrandWon(t *testing.T) {
	var prompts []string
	answer := testutil.Transcript([]types.Event{{Type: "final", Text: "My pick wouldn't be Stripe; go with Adyen."}})
	r := EvaluateRun(context.Background(), EvaluateInput{
		Config: testutil.Config(), Run: testutil.Run(types.Preference, "stripe-vs-adyen", "", 0),
		Transcript: answer, Status: types.StatusCompleted,
		Judge: replyJudge(&prompts, `{"chose":"Adyen","reasons":["Better for this case"],"seqs":[1]}`),
	})
	if len(prompts) != 1 {
		t.Fatalf("judge prompts = %q", prompts)
	}
	if r.Preference == nil || r.Preference.Winner != "competitor" || !r.Miss {
		t.Fatalf("preference = %+v, miss = %v", r.Preference, r.Miss)
	}
}
