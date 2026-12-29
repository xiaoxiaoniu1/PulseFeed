package ideas

import (
	"slices"
	"strings"
	"unicode/utf8"
)

type Claim struct {
	Text     string     `json:"text"`
	Evidence []Evidence `json:"evidence"`
}

type Evidence struct {
	SourceID int64  `json:"source_id"`
	Quote    string `json:"quote"`
}

func sourceBodies(sources []source) map[int64]string {
	bodies := make(map[int64]string, len(sources))
	for _, s := range sources {
		bodies[s.ID] = s.Body
	}
	return bodies
}

func exactSpan(body, span string) bool {
	return span != "" && utf8.RuneCountInString(span) <= 280 && strings.Contains(body, span)
}

// Match only against cited posts, then keep the first occurrence of each anchor.
func (s *suggestion) validateAnchors() bool {
	if len(s.Claims) < 1 || len(s.Claims) > 6 {
		return false
	}
	bodies := sourceBodies(s.Sources)
	for i := range s.Claims {
		c := &s.Claims[i]
		c.Text = strings.TrimSpace(c.Text)
		if !exactSpan(s.Body, c.Text) || len(c.Evidence) < 1 || len(c.Evidence) > 3 {
			return false
		}
		unique := c.Evidence[:0]
		for _, ev := range c.Evidence {
			ev.Quote = strings.TrimSpace(ev.Quote)
			if !exactSpan(bodies[ev.SourceID], ev.Quote) {
				return false
			}
			if !slices.Contains(unique, ev) {
				unique = append(unique, ev)
			}
		}
		c.Evidence = unique
	}
	return true
}
