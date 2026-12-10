// Package paths builds the site's URL paths. The site routes them, and anything that links to
// the site from elsewhere (webhook messages) builds its links here too, so they can't drift.
package paths

import (
	"net/url"
	"strconv"
)

func world(worldID string) string { return "/worlds/" + url.PathEscape(worldID) }

// Players is a world's main page: its adventurers by faction.
func Players(worldID string) string { return world(worldID) + "/players" }

func Player(worldID, name string) string { return Players(worldID) + "/" + url.PathEscape(name) }

func Accolades(worldID string) string { return world(worldID) + "/accolades" }

func Map(worldID string) string { return world(worldID) + "/map" }

func Chronicle(worldID string) string { return world(worldID) + "/chronicle" }

// Sessions is when the realm is open: its schedule, as the game server reports it.
func Sessions(worldID string) string { return world(worldID) + "/sessions" }

// FactionAnchor is a faction's element id on the players page.
func FactionAnchor(groupUID int) string { return "faction-" + strconv.Itoa(groupUID) }

// Faction links to a faction's box on the players page.
func Faction(worldID string, groupUID int) string {
	return Players(worldID) + "#" + FactionAnchor(groupUID)
}
