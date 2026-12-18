package capture

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/lightsagehq/lightsage-cli/internal/local/config"
	"github.com/lightsagehq/lightsage-cli/internal/local/types"
)

var (
	recommend    = regexp.MustCompile(`(?i)\b(?:i(?:'d| would)? recommend|recommend(?:ed|ation)?|go with|best (?:choice|option|pick|bet|fit)|top (?:pick|choice)|my pick|i(?:'d| would) (?:pick|choose|use|go with)|winner|bottom line|verdict)\b`)
	numberedItem = regexp.MustCompile(`^\s*(?:#{1,6}\s*)?(?:\*\*)?(\d{1,2})[.)]\s+(.*)$`)
	negation     = regexp.MustCompile(`(?i)(?:\b(?:not|never|cannot)\b|n['’]t\b)`)
	clauseBreak  = regexp.MustCompile(`(?i)[,;:]|\bbut\b`)
)

const negationWindow = 4

type entity struct {
	name       string
	isOwnBrand bool
	matcher    *config.Matcher
}

func entities(brand types.Brand, competitors []types.Competitor) []*entity {
	all := []*entity{}
	add := func(e types.Entity, own bool) {
		if m := config.NewMatcher(config.NamesFor(e)); m != nil {
			all = append(all, &entity{name: e.Name, isOwnBrand: own, matcher: m})
		}
	}
	add(brand.Entity(), true)
	for _, c := range competitors {
		add(c.Entity(), false)
	}
	return all
}

func Sentences(text string) []string {
	out := []string{}
	var cur strings.Builder
	runes := []rune(text)
	flush := func() {
		if strings.TrimSpace(cur.String()) != "" {
			out = append(out, cur.String())
		}
		cur.Reset()
	}
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if r == '\n' {
			flush()
			for i+1 < len(runes) && runes[i+1] == '\n' {
				i++
			}
			continue
		}
		if unicode.IsSpace(r) && i > 0 && strings.ContainsRune(".!?", runes[i-1]) {
			flush()
			for i+1 < len(runes) && unicode.IsSpace(runes[i+1]) && runes[i+1] != '\n' {
				i++
			}
			continue
		}
		cur.WriteRune(r)
	}
	flush()
	return out
}

type hit struct {
	e     *entity
	index int
}

func firstHit(found []*entity, text string, last bool) *entity {
	hits := []hit{}
	for _, e := range found {
		i := e.matcher.First(text)
		if last {
			i = e.matcher.Last(text)
		}
		if i >= 0 {
			hits = append(hits, hit{e, i})
		}
	}
	if len(hits) == 0 {
		return nil
	}
	sort.SliceStable(hits, func(a, b int) bool {
		if last {
			return hits[a].index > hits[b].index
		}
		return hits[a].index < hits[b].index
	})
	return hits[0].e
}

func negated(before string) bool {
	if breaks := clauseBreak.FindAllStringIndex(before, -1); len(breaks) > 0 {
		before = before[breaks[len(breaks)-1][1]:]
	}
	words := strings.Fields(before)
	if len(words) > negationWindow {
		words = words[len(words)-negationWindow:]
	}
	return negation.MatchString(strings.Join(words, " "))
}

// BrandMentions lists the brands the text mentions, in order of first mention, with ranks and recommendations.
func BrandMentions(text string, seq int, brand types.Brand, competitors []types.Competitor) []types.BrandMention {
	type located struct {
		e     *entity
		index int
	}
	locs := []located{}
	for _, e := range entities(brand, competitors) {
		if i := e.matcher.First(text); i >= 0 {
			locs = append(locs, located{e, i})
		}
	}
	sort.SliceStable(locs, func(a, b int) bool { return locs[a].index < locs[b].index })
	found := make([]*entity, len(locs))
	for i, l := range locs {
		found[i] = l.e
	}

	ranks := map[*entity]int{}
	rankOrder := []*entity{}
	for _, line := range strings.Split(text, "\n") {
		m := numberedItem.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		head := m[2]
		if len(head) > 80 {
			head = head[:80]
		}
		if e := firstHit(found, head, false); e != nil {
			if _, ok := ranks[e]; !ok {
				n, _ := strconv.Atoi(m[1])
				ranks[e] = n
				rankOrder = append(rankOrder, e)
			}
		}
	}

	recommended := map[*entity]bool{}
	rejected := map[*entity]bool{}
	for _, sentence := range Sentences(text) {
		cues := recommend.FindAllStringIndex(sentence, -1)
		for i, loc := range cues {
			end := len(sentence)
			if i+1 < len(cues) {
				end = cues[i+1][0]
			}
			pick := firstHit(found, sentence[loc[0]:end], false)
			if pick == nil && end < len(sentence) {
				continue
			}
			if pick == nil {
				pick = firstHit(found, sentence[:loc[0]], true)
			}
			if negated(sentence[:loc[0]]) {
				if pick != nil {
					rejected[pick] = true
				}
				continue
			}
			if pick != nil {
				recommended[pick] = true
			}
			break
		}
	}
	if len(recommended) == 0 {
		for _, e := range rankOrder {
			if ranks[e] == 1 && !rejected[e] {
				recommended[e] = true
			}
		}
	}

	out := []types.BrandMention{}
	for i, e := range found {
		out = append(out, types.BrandMention{Brand: e.name, IsOwnBrand: e.isOwnBrand, Position: i + 1, Rank: ranks[e], Recommended: recommended[e], Seq: seq})
	}
	return out
}
