package site

import (
	"sort"
	"strings"
)

// gameIcon is one game-icons.net icon (see icons_gen.go). The templates draw it as an inline
// SVG filled with currentColor, so it takes the colour of the text around it.
type gameIcon struct {
	Title  string
	Author string
	Path   string // SVG path data on a 512×512 view box
}

// lookupIcon returns the icon with this key, or nil (templates then draw nothing).
func lookupIcon(key string) *gameIcon {
	if ic, ok := gameIcons[key]; ok {
		return &ic
	}
	return nil
}

// iconAuthors credits everyone whose icons the site uses, e.g. "Delapouite and Lorc". Derived
// from the icons themselves so the footer credit can't fall out of date.
func iconAuthors() string {
	seen := map[string]bool{}
	var authors []string
	for _, ic := range gameIcons {
		if !seen[ic.Author] {
			seen[ic.Author] = true
			authors = append(authors, ic.Author)
		}
	}
	sort.Strings(authors)
	switch len(authors) {
	case 0:
		return ""
	case 1:
		return authors[0]
	default:
		return strings.Join(authors[:len(authors)-1], ", ") + " and " + authors[len(authors)-1]
	}
}
