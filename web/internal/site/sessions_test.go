package site

import (
	"strings"
	"testing"
	"time"

	"github.com/jaksonkallio/realmkeeper/web/internal/store"
)

// The tests' now is Thursday, December 10, 2026, 9:30 AM in Chicago (15:30 UTC).

func utc(month time.Month, day, hour int) time.Time {
	year := 2026
	if month == time.January {
		year = 2027
	}
	return time.Date(year, month, day, hour, 0, 0, 0, time.UTC)
}

func session(start, end time.Time) store.RealmSession {
	return store.RealmSession{StartsAt: start, EndsAt: &end}
}

func decemberRealm() store.RealmSchedule {
	return store.RealmSchedule{
		ReportedAt: now.Add(-10 * time.Minute), Enforced: true, TimeZone: "America/Chicago",
		StartsAt: ptr(utc(time.December, 1, 6)), EndsAt: ptr(utc(time.January, 1, 6)),
		Schedules: []store.RealmScheduleEntry{
			{Duration: 4 * time.Hour, Description: "Mondays and Tuesdays at 7:00 PM"},
			{Duration: 8 * time.Hour, Description: "Saturdays at 3:00 PM"},
		},
		Sessions: []store.RealmSession{
			session(utc(time.December, 8, 1), utc(time.December, 8, 5)),    // Mon Dec 7, 7-11 PM
			session(utc(time.December, 12, 21), utc(time.December, 13, 5)), // Sat Dec 12, 3-11 PM
			session(utc(time.December, 15, 1), utc(time.December, 15, 5)),  // Mon Dec 14
		},
	}
}

func TestRealmStatus(t *testing.T) {
	chicago, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatal(err)
	}
	with := func(change func(*store.RealmSchedule)) store.RealmSchedule {
		rs := decemberRealm()
		change(&rs)
		return rs
	}
	for _, tc := range []struct {
		name string
		rs   store.RealmSchedule
		want string // phase|headline|detail|relative
	}{
		{"resting", decemberRealm(), "resting|Resting|next session Sat 3:00 PM CST|in 2 days"},
		{"open", with(func(rs *store.RealmSchedule) {
			rs.Sessions = append(rs.Sessions, session(utc(time.December, 10, 15), utc(time.December, 10, 17)))
		}), "open|Open|until 11:00 AM CST|1h 30m left"},
		{"not started", with(func(rs *store.RealmSchedule) { rs.StartsAt = ptr(utc(time.December, 12, 6)) }),
			"not-started|Opens soon|first session Sat 3:00 PM CST|in 2 days"},
		{"ended", with(func(rs *store.RealmSchedule) { rs.EndsAt, rs.Sessions = ptr(utc(time.December, 10, 6)), nil }),
			"ended|Ended|on Dec 10, 2026|"},
		{"nothing in view", with(func(rs *store.RealmSchedule) { rs.Sessions = rs.Sessions[:1] }),
			"resting|Resting|no session scheduled in the coming weeks|"},
		{"bounds only", with(func(rs *store.RealmSchedule) { rs.Schedules, rs.Sessions = nil, nil }),
			"open|Open|until Fri Jan 1, 12:00 AM CST|22 days left"},
		{"next week", with(func(rs *store.RealmSchedule) { rs.Sessions = rs.Sessions[2:] }),
			"resting|Resting|next session Mon 7:00 PM CST|in 4 days"},
	} {
		got := realmStatusAt(tc.rs, now, chicago)
		if got == nil {
			t.Errorf("%s: nil", tc.name)
			continue
		}
		if s := strings.Join([]string{got.Phase, got.Headline, got.Detail, got.Relative}, "|"); s != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, s, tc.want)
		}
	}

	if got := realmStatusAt(with(func(rs *store.RealmSchedule) { rs.Enforced = false }), now, chicago); got != nil {
		t.Errorf("unenforced: %+v", got)
	}
}

func TestFormatSpan(t *testing.T) {
	for d, want := range map[time.Duration]string{
		20 * time.Second:              "less than a minute",
		time.Minute:                   "1 minute",
		45 * time.Minute:              "45 minutes",
		2 * time.Hour:                 "2 hours",
		2*time.Hour + 5*time.Minute:   "2h 5m",
		30 * time.Hour:                "1 day",
		60 * time.Hour:                "3 days",
		6*24*time.Hour + 11*time.Hour: "6 days",
		6*24*time.Hour + 13*time.Hour: "7 days",
	} {
		if got := formatSpan(d); got != want {
			t.Errorf("formatSpan(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestSessionsPage(t *testing.T) {
	_, e, _, fs := newTestSite(t)

	// Before the mod reports a schedule: no tab, and the page says so.
	if body := get(e, "/worlds/w-jan/players").Body.String(); strings.Contains(body, "Sessions") {
		t.Error("players page shows a Sessions tab with no schedule")
	}
	if body := get(e, "/worlds/w-jan/sessions").Body.String(); !strings.Contains(body, "hasn't sent a schedule") {
		t.Errorf("unreported sessions page:\n%s", body)
	}

	rs := decemberRealm()
	fs.realm = &rs
	// Closed: the tab is plain, and a banner says when the realm next opens.
	players := get(e, "/worlds/w-jan/players").Body.String()
	for _, want := range []string{`href="/worlds/w-jan/sessions">Sessions</a>`, `class="realm-banner"`,
		"<strong>Resting</strong> · next session Sat 3:00 PM CST", `href="/worlds/w-jan/sessions">See sessions →</a>`} {
		if !strings.Contains(players, want) {
			t.Errorf("players page, realm resting, lacks %q", want)
		}
	}

	// Open: the tab says how long the session has left.
	open := decemberRealm()
	open.Sessions = append(open.Sessions, session(utc(time.December, 10, 15), utc(time.December, 10, 17)))
	fs.realm = &open
	if players := get(e, "/worlds/w-jan/players").Body.String(); !strings.Contains(players,
		`href="/worlds/w-jan/sessions">Sessions <span class="tab-note" title="Open until 11:00 AM CST">1h</span></a>`) {
		t.Error("players page's Sessions tab lacks the time left in the session")
	}
	if players := get(e, "/worlds/w-jan/players").Body.String(); strings.Contains(players, `class="realm-banner"`) {
		t.Error("players page shows the closed-realm banner during a session")
	}
	fs.realm = &rs

	rec := get(e, "/worlds/w-jan/sessions")
	body := rec.Body.String()
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	for _, want := range []string{
		`aria-current="page">Sessions</a>`, `class="panel realm-now resting"`, "<h2>Resting</h2>",
		"Sat, Dec 12", "3:00 PM – 11:00 PM CST", "8 hours", "Mon, Dec 14", "7:00 PM – 11:00 PM CST",
		"Past sessions", "1 held", "Mon, Dec 7",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("sessions page lacks %q", want)
		}
	}
	// The schedule's definition isn't shown, only the sessions it makes.
	if strings.Contains(body, "Mondays and Tuesdays") {
		t.Error("sessions page shows the schedule definition")
	}
	if strings.Contains(body, "may be down") {
		t.Error("fresh report called stale")
	}

	rs.ReportedAt = now.Add(-5 * time.Hour)
	if body := get(e, "/worlds/w-jan/sessions").Body.String(); !strings.Contains(body, "last reported 5 hours ago; it may be down") {
		t.Error("stale report not flagged")
	}
}

func TestFormatRemaining(t *testing.T) {
	for d, want := range map[time.Duration]string{
		30 * time.Second:              "1m",
		14 * time.Minute:              "14m",
		14*time.Minute + time.Second:  "15m",
		59 * time.Minute:              "59m",
		time.Hour:                     "1h",
		2*time.Hour + 50*time.Minute:  "2h",
		23*time.Hour + 59*time.Minute: "23h",
		24 * time.Hour:                "1d",
		70 * time.Hour:                "2d",
	} {
		if got := formatRemaining(d); got != want {
			t.Errorf("formatRemaining(%v) = %q, want %q", d, got, want)
		}
	}
}
