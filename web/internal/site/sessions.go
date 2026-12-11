package site

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/jaksonkallio/realmkeeper/web/internal/paths"
	"github.com/jaksonkallio/realmkeeper/web/internal/store"
)

// The realm's sessions: when it's open, as the game server's mod config schedules it. The mod
// enforces the schedule; the site only shows it.

const (
	// staleReport is how long after the mod's last report (it reports hourly) the page says it
	// hasn't heard from the server: the schedule still holds, but the server may be down.
	staleReport = 3 * time.Hour
	// upcomingShown is how many coming sessions the page lists.
	upcomingShown = 12
	// pastShown is how many past sessions the page lists.
	pastShown = 8
)

// Realm phases.
const (
	phaseOpen       = "open"
	phaseResting    = "resting"
	phaseNotStarted = "not-started"
	phaseEnded      = "ended"
)

// realmStatus is where the realm stands now, in a few words: the pill beside the world's tabs,
// and the head of the Sessions page.
type realmStatus struct {
	Phase    string // phaseOpen, phaseResting, phaseNotStarted or phaseEnded
	Headline string // "Open", "Resting", ...
	Detail   string // "until 11:00 PM CST", "next session Tue Dec 8, 7:00 PM CST"
	Relative string // "3h 20m left", "in 2 days"
	// Remaining is how long the running session has left, compactly ("2h", "14m"), for the Sessions
	// tab; empty when the realm is closed or open with no end.
	Remaining string
}

// realmStatusAt works out the realm's status from its schedule. Nil when the realm has no
// schedule: it's always open, and there's nothing to say.
func realmStatusAt(rs store.RealmSchedule, now time.Time, loc *time.Location) *realmStatus {
	if !rs.Enforced {
		return nil
	}
	var current, next *store.RealmSession
	for i := range rs.Sessions {
		ses := &rs.Sessions[i]
		if ses.EndsAt != nil && !ses.EndsAt.After(now) {
			continue
		}
		if !ses.StartsAt.After(now) {
			current = ses
		} else if next == nil {
			next = ses
		}
	}
	// A realm with bounds and no schedule is open between them, and may have no session with a
	// start to store (no Start bound).
	if current == nil && len(rs.Schedules) == 0 && (rs.StartsAt == nil || !rs.StartsAt.After(now)) && (rs.EndsAt == nil || rs.EndsAt.After(now)) {
		current = &store.RealmSession{StartsAt: now, EndsAt: rs.EndsAt}
	}

	switch {
	case current != nil:
		st := &realmStatus{Phase: phaseOpen, Headline: "Open"}
		if current.EndsAt != nil {
			st.Detail = "until " + formatSessionTime(*current.EndsAt, now, loc)
			st.Relative = formatSpan(current.EndsAt.Sub(now)) + " left"
			st.Remaining = formatRemaining(current.EndsAt.Sub(now))
		}
		return st
	case next != nil && rs.StartsAt != nil && now.Before(*rs.StartsAt):
		return &realmStatus{Phase: phaseNotStarted, Headline: "Opens soon",
			Detail: "first session " + formatSessionTime(next.StartsAt, now, loc), Relative: "in " + formatSpan(next.StartsAt.Sub(now))}
	case next != nil:
		return &realmStatus{Phase: phaseResting, Headline: "Resting",
			Detail: "next session " + formatSessionTime(next.StartsAt, now, loc), Relative: "in " + formatSpan(next.StartsAt.Sub(now))}
	case rs.EndsAt != nil && !now.Before(*rs.EndsAt):
		return &realmStatus{Phase: phaseEnded, Headline: "Ended", Detail: "on " + rs.EndsAt.In(loc).Format("Jan 2, 2006")}
	default:
		// Sessions are reported a few weeks ahead; a rarer schedule may have none in view yet.
		return &realmStatus{Phase: phaseResting, Headline: "Resting", Detail: "no session scheduled in the coming weeks"}
	}
}

// formatSessionTime is a time for a status line: just the time if it's today, else the day too.
func formatSessionTime(t, now time.Time, loc *time.Location) string {
	t, now = t.In(loc), now.In(loc)
	if t.YearDay() == now.YearDay() && t.Year() == now.Year() {
		return t.Format("3:04 PM MST")
	}
	if t.Sub(now) < 6*24*time.Hour {
		return t.Format("Mon 3:04 PM MST")
	}
	return t.Format("Mon Jan 2, 3:04 PM MST")
}

// formatSpan is a duration in the largest units that matter: "3 days", "5h 20m", "12 minutes".
func formatSpan(d time.Duration) string {
	minutes := int(d.Round(time.Minute) / time.Minute)
	switch {
	case minutes < 1:
		return "less than a minute"
	case minutes < 60:
		return plural(minutes, "minute")
	case minutes < 24*60:
		if minutes%60 == 0 {
			return plural(minutes/60, "hour")
		}
		return fmt.Sprintf("%dh %dm", minutes/60, minutes%60)
	default:
		days := (minutes + 12*60) / (24 * 60) // to the nearest day
		return plural(days, "day")
	}
}

// formatRemaining is a time left in one unit, for a tab: "3d", "2h" (whole hours, rounded down),
// "14m" (rounded up, so it never reads 0m while the session is still open).
func formatRemaining(d time.Duration) string {
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	case d >= time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	default:
		return fmt.Sprintf("%dm", int((d+time.Minute-1)/time.Minute))
	}
}

// formatLength is a session's length: "4 hours", "1 hour 30 minutes".
func formatLength(d time.Duration) string {
	h, m := int(d/time.Hour), int(d%time.Hour/time.Minute)
	switch {
	case h == 0:
		return plural(m, "minute")
	case m == 0:
		return plural(h, "hour")
	default:
		return plural(h, "hour") + " " + plural(m, "minute")
	}
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// realmLocation is where the realm's schedule is written, falling back to the site's zone.
func (s *Site) realmLocation(rs store.RealmSchedule) *time.Location {
	if rs.TimeZone != "" {
		if loc, err := time.LoadLocation(rs.TimeZone); err == nil {
			return loc
		}
	}
	return s.loc
}

// realmStatus loads the realm's status for a page's header. A failure only loses the pill.
func (s *Site) realmStatus(ctx context.Context, worldID string) *realmStatus {
	rs, ok, err := s.store.GetRealmSchedule(ctx, worldID)
	if err != nil {
		s.log.Warn("loading realm schedule", "world_id", worldID, "err", err)
		return nil
	}
	if !ok {
		return nil
	}
	return realmStatusAt(rs, s.now(), s.realmLocation(rs))
}

// --- Page ----------------------------------------------------------------------------------

type sessionsData struct {
	layout
	Reported  bool   // the mod has reported a schedule
	Enforced  bool   // and it limits when the realm is open
	LastHeard string // set when the server hasn't reported in a while: "5 hours ago"
	Upcoming  []sessionView
	MoreCount int // coming sessions beyond those listed
	Past      []sessionView
	PastCount int
}

type sessionView struct {
	Day    string // "Tue, Dec 8"
	Hours  string // "7:00 PM – 11:00 PM CST"
	Length string
	Now    bool
}

func (s *Site) sessionsPage(c *echo.Context) error {
	ctx := c.Request().Context()
	world, err := s.loadWorld(ctx, c.Param("worldID"))
	if err != nil {
		return s.worldError(c, err)
	}
	rs, ok, err := s.store.GetRealmSchedule(ctx, world.WorldID)
	if err != nil {
		return s.serverError(c, err)
	}
	now := s.now()
	loc := s.realmLocation(rs)
	d := sessionsData{
		layout: layout{
			Title: "Sessions of " + world.DisplayName(), World: &world, Online: s.onlineCount(ctx, world.WorldID), Section: "sessions",
			Crumbs: []crumb{{"Realms", "/"}, {world.DisplayName(), worldURL(world.WorldID)}, {"Sessions", ""}},
		},
		Reported: ok,
		Enforced: rs.Enforced,
	}
	if ok {
		d.Realm = realmStatusAt(rs, now, loc)
		d.fill(rs, now, loc)
	}
	return s.render(c, http.StatusOK, "sessions.html", "layout", d)
}

func (d *sessionsData) fill(rs store.RealmSchedule, now time.Time, loc *time.Location) {
	if since := now.Sub(rs.ReportedAt); since > staleReport {
		d.LastHeard = formatSpan(since) + " ago"
	}
	var past []sessionView
	for _, ses := range rs.Sessions {
		v := sessionView{Day: ses.StartsAt.In(loc).Format("Mon, Jan 2"), Hours: ses.StartsAt.In(loc).Format("3:04 PM")}
		if ses.EndsAt != nil {
			end := ses.EndsAt.In(loc)
			v.Hours += " – " + end.Format("3:04 PM MST")
			if end.YearDay() != ses.StartsAt.In(loc).YearDay() {
				v.Hours += " (" + end.Format("Mon") + ")"
			}
			v.Length = formatLength(ses.EndsAt.Sub(ses.StartsAt))
		} else {
			v.Hours += " onwards"
		}
		switch {
		case ses.EndsAt != nil && !ses.EndsAt.After(now):
			past = append(past, v)
		case len(d.Upcoming) < upcomingShown:
			v.Now = !ses.StartsAt.After(now)
			d.Upcoming = append(d.Upcoming, v)
		default:
			d.MoreCount++
		}
	}
	d.PastCount = len(past)
	// Most recent first.
	for i := len(past) - 1; i >= 0 && len(d.Past) < pastShown; i-- {
		d.Past = append(d.Past, past[i])
	}
}

func sessionsURL(worldID string) string { return paths.Sessions(worldID) }
