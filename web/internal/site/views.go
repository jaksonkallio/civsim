package site

import (
	"context"
	"fmt"
	"html/template"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jaksonkallio/realmkeeper/web/internal/accolades"
	"github.com/jaksonkallio/realmkeeper/web/internal/factions"
	"github.com/jaksonkallio/realmkeeper/web/internal/humanize"
	"github.com/jaksonkallio/realmkeeper/web/internal/paths"
	"github.com/jaksonkallio/realmkeeper/web/internal/store"
)

// OnlineWindow is how recently a player must have been seen (snapshot or join) to count as
// online. The mod samples every 5s and flushes every 5s, so data is normally under 10s old; the
// margin absorbs a slow flush without flickering players offline.
const OnlineWindow = 30 * time.Second

// isOnline decides presence from snapshots rather than trusting join/leave pairs, which can be
// missed (a crash sends no leave). A leave newer than the last sign of life is still honoured, so
// a clean disconnect shows immediately instead of after OnlineWindow.
func isOnline(p store.PlayerSummary, now time.Time) bool {
	var presence time.Time
	if p.LastSnapshotAt != nil {
		presence = *p.LastSnapshotAt
	}
	if p.LastJoinAt != nil && p.LastJoinAt.After(presence) {
		presence = *p.LastJoinAt
	}
	if presence.IsZero() {
		return false
	}
	if p.LastLeaveAt != nil && !p.LastLeaveAt.Before(presence) {
		return false
	}
	return now.Sub(presence) <= OnlineWindow
}

// playerView is a player summary prepared for display.
type playerView struct {
	store.PlayerSummary
	Online    bool
	URL       string
	PlayTime  string // hours and minutes, for a single player's detail
	PlayHours string // whole hours, for comparing players in a list
	LastSeen  string // relative, e.g. "3h ago"

	HealthPct  float64
	HealthText string
	SatPct     float64
	SatText    string

	// Accolade is the most prominent title the player holds, if any; set by the caller, which
	// has the world's standings.
	Accolade *accolades.Definition
}

// maxSaturation is Vintage Story's default saturation cap, used to scale the satiety bar.
const maxSaturation = 1500

func newPlayerView(worldID string, p store.PlayerSummary, now time.Time) playerView {
	v := playerView{
		PlayerSummary: p,
		Online:        isOnline(p, now),
		URL:           playerURL(worldID, p.Name),
		PlayTime:      formatMinutes(p.OnlineMinutes),
		PlayHours:     formatHours(p.OnlineMinutes),
		LastSeen:      formatAgo(p.LastSeenAt, now),
	}
	if p.Health != nil && p.MaxHealth != nil && *p.MaxHealth > 0 {
		v.HealthPct = clampPct(*p.Health / *p.MaxHealth * 100)
		v.HealthText = fmt.Sprintf("%s / %s", trimFloat(*p.Health), trimFloat(*p.MaxHealth))
	}
	if p.Saturation != nil {
		v.SatPct = clampPct(*p.Saturation / maxSaturation * 100)
		v.SatText = fmt.Sprintf("%s / %d", trimFloat(*p.Saturation), maxSaturation)
	}
	return v
}

// factionView is one box on the players page: a Vintage Story player group and its members.
type factionView struct {
	Anchor   string // the faction's element id on the players page, for links to it
	Name     string
	Heraldry heraldryView
	Members  []memberView
	Online   int
}

// wanderersView is the players in no faction. They are deliberately not a faction: the page
// shows them as loose tiles below the faction boxes.
type wanderersView struct {
	Players []memberView
	Online  int
}

// memberView is a player as listed inside a faction.
type memberView struct {
	playerView
	Level string // "owner" (leader), "op" (officer), "member", or "" for wanderers
}

// levelRank orders membership levels: the leader first, then officers, then members.
func levelRank(level string) int {
	switch level {
	case "owner":
		return 0
	case "op":
		return 1
	default:
		return 2
	}
}

// buildFactions groups players by group membership. A player in several groups appears in each;
// players in none are returned separately as wanderers. Factions with the most players online
// come first, then the largest.
func buildFactions(players []playerView, members []store.GroupMember) ([]factionView, wanderersView) {
	byUID := make(map[string]playerView, len(players))
	for _, p := range players {
		byUID[p.UID] = p
	}

	var factions []factionView
	index := map[int]int{} // group uid -> position in factions
	inGroup := map[string]bool{}
	for _, m := range members {
		p, ok := byUID[m.PlayerUID]
		if !ok {
			continue
		}
		i, ok := index[m.GroupUID]
		if !ok {
			i = len(factions)
			index[m.GroupUID] = i
			factions = append(factions, factionView{Anchor: paths.FactionAnchor(m.GroupUID), Name: m.GroupName, Heraldry: resolveHeraldry(m)})
		}
		factions[i].Members = append(factions[i].Members, memberView{playerView: p, Level: m.Level})
		inGroup[m.PlayerUID] = true
	}
	for i := range factions {
		sortMembers(factions[i].Members)
		factions[i].Online = countOnline(factions[i].Members)
	}
	sort.SliceStable(factions, func(i, j int) bool {
		a, b := factions[i], factions[j]
		if a.Online != b.Online {
			return a.Online > b.Online
		}
		if len(a.Members) != len(b.Members) {
			return len(a.Members) > len(b.Members)
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})

	var w wanderersView
	for _, p := range players {
		if !inGroup[p.UID] {
			w.Players = append(w.Players, memberView{playerView: p})
		}
	}
	sortMembers(w.Players)
	w.Online = countOnline(w.Players)
	return factions, w
}

// sortMembers puts the leader first, then officers, then members; within each, online players
// first, then the most played, then by name.
func sortMembers(ms []memberView) {
	sort.SliceStable(ms, func(i, j int) bool {
		a, b := ms[i], ms[j]
		if ra, rb := levelRank(a.Level), levelRank(b.Level); ra != rb {
			return ra < rb
		}
		if a.Online != b.Online {
			return a.Online
		}
		if a.OnlineMinutes != b.OnlineMinutes {
			return a.OnlineMinutes > b.OnlineMinutes
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
}

func countOnline(ms []memberView) int {
	n := 0
	for _, m := range ms {
		if m.Online {
			n++
		}
	}
	return n
}

func worldURL(worldID string) string { return paths.Players(worldID) }

func playerURL(worldID, name string) string { return paths.Player(worldID, name) }

// streamURL builds the SSE endpoint for a page. It ends up inside a single-quoted string in a
// Datastar expression, so a quote must not survive escaping (PathEscape leaves ' alone).
func streamURL(parts ...string) string {
	escaped := make([]string, len(parts))
	for i, p := range parts {
		escaped[i] = strings.ReplaceAll(url.PathEscape(p), "'", "%27")
	}
	return "/" + strings.Join(escaped, "/")
}

// formatHours renders a play time in whole hours, truncated rather than rounded so a time is
// never overstated: 59 minutes is "0h", 1,439 is "23h", 3,120 is "52h". Lists use it so play
// times compare at a glance in one unit; formatMinutes is for a single player's detail.
func formatHours(minutes int) string { return humanize.Hours(minutes) }

// formatMinutes renders a play time: "45m", "3h 12m", "2d 4h".
func formatMinutes(m int) string {
	switch {
	case m < 60:
		return fmt.Sprintf("%dm", m)
	case m < 24*60:
		return fmt.Sprintf("%dh %dm", m/60, m%60)
	default:
		return fmt.Sprintf("%dd %dh", m/(24*60), (m%(24*60))/60)
	}
}

// formatAgo renders a past time relative to now: "just now", "5m ago", "3h ago", "4d ago".
func formatAgo(t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

// formatCount adds thousands separators: 12345 -> "12,345".
func formatCount(n int64) string {
	return humanize.Count(n)
}

// prettyCode turns an asset code into words: "game:fox-red-adult-female" -> "Fox red adult female".
func prettyCode(code string) string {
	if _, rest, ok := strings.Cut(code, ":"); ok {
		code = rest
	}
	code = strings.ReplaceAll(code, "-", " ")
	if code == "" {
		return ""
	}
	return strings.ToUpper(code[:1]) + code[1:]
}

// deathCause describes how a player died, in plain words.
func deathCause(d store.DeathRecord) string {
	switch {
	case d.KillerName != "":
		return "Slain by " + d.KillerName
	case d.KillerEntityCode != "" && d.KillerEntityCode != "game:player":
		return "Slain by " + strings.ToLower(prettyCode(d.KillerEntityCode))
	}
	switch d.DamageSource {
	case "Fall":
		return "Fell to their death"
	case "Drown":
		return "Drowned"
	case "Suicide":
		return "Took their own life"
	}
	switch d.DamageType {
	case "Fire":
		return "Burned"
	case "Hunger":
		return "Starved"
	case "Poison":
		return "Poisoned"
	}
	if d.DamageSource != "" {
		return "Died (" + strings.ToLower(d.DamageSource) + ")"
	}
	return "Died"
}

func clampPct(v float64) float64 {
	switch {
	case v < 0:
		return 0
	case v > 100:
		return 100
	default:
		return v
	}
}

// trimFloat formats with at most one decimal, dropping a trailing ".0".
func trimFloat(v float64) string {
	return strings.TrimSuffix(strconv.FormatFloat(v, 'f', 1, 64), ".0")
}

// heraldryView is a faction's heraldry resolved for display. Players choose palette and crest
// names in game; unknown names (a newer mod, a retired colour) are dropped here.
type heraldryView struct {
	Field  string // primary colour hex; empty when the faction has no colours
	Charge string // secondary colour hex
	Glyph  string // crest symbol, with a text-presentation selector
	Motto  string
}

// resolveHeraldry looks up a group's heraldry. Colours only count as a pair, as they're set.
func resolveHeraldry(m store.GroupMember) heraldryView {
	var h heraldryView
	p, ok1 := factions.LookupColor(m.PrimaryColor)
	s, ok2 := factions.LookupColor(m.SecondaryColor)
	if ok1 && ok2 {
		h.Field, h.Charge = p.Hex, s.Hex
	}
	if c, ok := factions.LookupCrest(m.Crest); ok {
		// U+FE0E asks for the plain text glyph; without it some fonts draw ⚓ or ☀ as a
		// colour emoji, which would ignore the faction's charge colour.
		h.Glyph = c.Glyph + "︎"
	}
	h.Motto = m.Motto
	return h
}

// HasShield reports whether there's anything to draw on a shield.
func (h heraldryView) HasShield() bool { return h.Field != "" || h.Glyph != "" }

// Style sets the faction's colours as CSS custom properties. Safe to mark as CSS: the values can
// only be palette hexes, which the factions package validates as exactly #rrggbb.
func (h heraldryView) Style() template.CSS {
	if h.Field == "" {
		return ""
	}
	return template.CSS("--faction-field: " + h.Field + "; --faction-charge: " + h.Charge)
}

// factionRole is one of a player's memberships, for their own page.
type factionRole struct {
	store.GroupMember
	Heraldry heraldryView
}

// onlineCount is how many adventurers are in the realm now, by isOnline. A failure only loses the
// count on the Adventurers tab.
func (s *Site) onlineCount(ctx context.Context, worldID string) int {
	players, err := s.store.ListPlayerSummaries(ctx, worldID)
	if err != nil {
		s.log.Warn("counting adventurers online", "world_id", worldID, "err", err)
		return 0
	}
	now, n := s.now(), 0
	for _, p := range players {
		if isOnline(p, now) {
			n++
		}
	}
	return n
}
