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
	numberedItem = regexp.MustCompile(`^\s*(?:#{1,6}\s*)?(?:\*\*)?(\d{1,2})[.)]\s+(.*)$`)
)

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

func firstHit(found []*entity, text string) *entity {
	hits := []hit{}
	for _, e := range found {
		if i := e.matcher.First(text); i >= 0 {
			hits = append(hits, hit{e, i})
		}
	}
	if len(hits) == 0 {
		return nil
	}
	sort.SliceStable(hits, func(a, b int) bool { return hits[a].index < hits[b].index })
	return hits[0].e
}

// BrandMentions lists the brands the text names, in order of first mention, with their ranks in a numbered list.
// Which one the answer recommends is the judge's call, so Recommended is left false.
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
	for _, line := range strings.Split(text, "\n") {
		m := numberedItem.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		head := m[2]
		if len(head) > 80 {
			head = head[:80]
		}
		if e := firstHit(found, head); e != nil {
			if _, ok := ranks[e]; !ok {
				n, _ := strconv.Atoi(m[1])
				ranks[e] = n
			}
		}
	}

	out := []types.BrandMention{}
	for i, e := range found {
		out = append(out, types.BrandMention{Brand: e.name, IsOwnBrand: e.isOwnBrand, Position: i + 1, Rank: ranks[e], Seq: seq})
	}
	return out
}
