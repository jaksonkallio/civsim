package site

import (
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jaksonkallio/civilization-simulator/web/internal/store"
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
	Online   bool
	URL      string
	PlayTime string
	LastSeen string // relative, e.g. "3h ago"

	HealthPct  float64
	HealthText string
	SatPct     float64
	SatText    string
}

// maxSaturation is Vintage Story's default saturation cap, used to scale the satiety bar.
const maxSaturation = 1500

func newPlayerView(worldID string, p store.PlayerSummary, now time.Time) playerView {
	v := playerView{
		PlayerSummary: p,
		Online:        isOnline(p, now),
		URL:           playerURL(worldID, p.Name),
		PlayTime:      formatMinutes(p.OnlineMinutes),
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

// sortPlayers puts online players first, then the most played, then by name.
func sortPlayers(ps []playerView) {
	sort.SliceStable(ps, func(i, j int) bool {
		a, b := ps[i], ps[j]
		if a.Online != b.Online {
			return a.Online
		}
		if a.OnlineMinutes != b.OnlineMinutes {
			return a.OnlineMinutes > b.OnlineMinutes
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
}

func worldURL(worldID string) string { return "/worlds/" + url.PathEscape(worldID) + "/players" }

func playerURL(worldID, name string) string {
	return worldURL(worldID) + "/" + url.PathEscape(name)
}

// streamURL builds the SSE endpoint for a page. It ends up inside a single-quoted string in a
// Datastar expression, so a quote must not survive escaping (PathEscape leaves ' alone).
func streamURL(parts ...string) string {
	escaped := make([]string, len(parts))
	for i, p := range parts {
		escaped[i] = strings.ReplaceAll(url.PathEscape(p), "'", "%27")
	}
	return "/" + strings.Join(escaped, "/")
}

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
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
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
