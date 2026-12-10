// Package factions holds the heraldry players may choose for their factions: a palette of
// colours and a set of crests. The same heraldry.json is embedded by the mod (to validate and
// list choices in game), so it is the single source of truth for both.
package factions

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

//go:embed heraldry.json
var heraldryJSON []byte

type Color struct {
	Name  string `json:"name"`  // what players type and what is stored
	Label string `json:"label"` // display name
	Group string `json:"group"` // family, for listing
	Hex   string `json:"hex"`
}

type Crest struct {
	Name  string `json:"name"` // what players type and what is stored
	Label string `json:"label"`
	Glyph string `json:"glyph"` // a single symbol, drawn on the faction's shield
}

// MaxMottoRunes caps a faction motto. The mod enforces it too; this is the backstop.
const MaxMottoRunes = 80

var (
	palette      []Color
	colorsByName map[string]Color
	crests       []Crest
	crestsByName map[string]Crest
)

var hexRe = regexp.MustCompile(`^#[0-9a-f]{6}$`)

func init() {
	var doc struct {
		Colors []Color `json:"colors"`
		Crests []Crest `json:"crests"`
	}
	if err := json.Unmarshal(heraldryJSON, &doc); err != nil {
		panic(fmt.Sprintf("factions: bad heraldry.json: %v", err))
	}
	colorsByName = make(map[string]Color, len(doc.Colors))
	for _, c := range doc.Colors {
		// The hex lands in a style attribute, so it must be exactly a colour and nothing else.
		if !hexRe.MatchString(c.Hex) || c.Name == "" {
			panic(fmt.Sprintf("factions: bad colour %+v", c))
		}
		if _, dup := colorsByName[c.Name]; dup {
			panic(fmt.Sprintf("factions: duplicate colour %q", c.Name))
		}
		colorsByName[c.Name] = c
	}
	crestsByName = make(map[string]Crest, len(doc.Crests))
	for _, c := range doc.Crests {
		if c.Name == "" || utf8.RuneCountInString(c.Glyph) != 1 {
			panic(fmt.Sprintf("factions: bad crest %+v", c))
		}
		if _, dup := crestsByName[c.Name]; dup {
			panic(fmt.Sprintf("factions: duplicate crest %q", c.Name))
		}
		crestsByName[c.Name] = c
	}
	palette, crests = doc.Colors, doc.Crests
}

// LookupColor returns the palette colour with this name. Unknown names (from a newer mod, or a
// colour since retired) report false, and the faction is simply shown without it.
func LookupColor(name string) (Color, bool) {
	c, ok := colorsByName[name]
	return c, ok
}

// LookupCrest returns the crest with this name; unknown names report false.
func LookupCrest(name string) (Crest, bool) {
	c, ok := crestsByName[name]
	return c, ok
}

// Palette returns every colour, in display order.
func Palette() []Color { return append([]Color(nil), palette...) }

// Crests returns every crest, in display order.
func Crests() []Crest { return append([]Crest(nil), crests...) }

// CleanMotto normalises a motto for storage: whitespace collapsed, control characters dropped,
// and cut to MaxMottoRunes.
func CleanMotto(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > MaxMottoRunes {
		s = string([]rune(s)[:MaxMottoRunes])
	}
	return s
}
