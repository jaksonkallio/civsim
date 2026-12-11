package site

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/jaksonkallio/realmkeeper/web/internal/chronicle"
	"github.com/jaksonkallio/realmkeeper/web/internal/live"
	"github.com/jaksonkallio/realmkeeper/web/internal/paths"
	"github.com/jaksonkallio/realmkeeper/web/internal/store"
)

// chroniclePageSize is how many entries one page of the Chronicle shows.
const chroniclePageSize = 60

func chronicleURL(worldID string) string { return paths.Chronicle(worldID) }

type chronicleData struct {
	layout
	LiveURL string // empty on older pages, which don't change
	Live    chronicleLive
}

// chronicleLive is the part of the Chronicle page that streams.
type chronicleLive struct {
	Days     []chronicleDay
	OlderURL string // the next page back; empty at the beginning of the Chronicle
	Older    bool   // this is an older page, not the latest
	World    store.World
}

type chronicleDay struct {
	Label   string
	Entries []chronicleEntry
}

type chronicleEntry struct {
	ID    string // stable across renders, so a live update only adds the new entries
	Icon  string
	Tone  string       // "dire", "glory" or "" (CSS colours the icon by it)
	Style template.CSS // the faction's colours, for faction entries
	Parts []prosePart
	Note  string // a muted aside, e.g. the value a title was won with
	Time  string
	Stamp string // full date and time, for the tooltip
}

// prosePart is a piece of an entry's sentence: plain text, or a link to a player, faction or
// accolade.
type prosePart struct {
	Text   string
	URL    string
	Shield *heraldryView // drawn before a faction's name
}

func (s *Site) chroniclePage(c *echo.Context) error {
	ctx := c.Request().Context()
	world, err := s.loadWorld(ctx, c.Param("worldID"))
	if err != nil {
		return s.worldError(c, err)
	}
	before, ok := parseChronicleCursor(c.QueryParam("before"))
	if !ok {
		return c.Redirect(http.StatusFound, chronicleURL(world.WorldID))
	}
	l, err := s.loadChronicle(ctx, world, before)
	if err != nil {
		return s.serverError(c, err)
	}
	d := chronicleData{
		layout: layout{
			Title: "Chronicle of " + world.DisplayName(), World: &world, Realm: s.realmStatus(ctx, world.WorldID), Online: s.onlineCount(ctx, world.WorldID), Section: "chronicle",
			Crumbs: []crumb{{"Realms", "/"}, {world.DisplayName(), worldURL(world.WorldID)}, {"Chronicle", ""}},
		},
		Live: l,
	}
	if before == nil {
		d.LiveURL = streamURL("worlds", world.WorldID, "live", "chronicle")
	}
	return s.render(c, http.StatusOK, "chronicle.html", "layout", d)
}

// chronicleStream re-renders the latest page whenever the Chronicle gains entries.
func (s *Site) chronicleStream(c *echo.Context) error {
	world, err := s.store.GetWorld(c.Request().Context(), c.Param("worldID"))
	if err != nil {
		return s.worldError(c, err)
	}
	return s.stream(c, world, "chronicle", func(ch live.Change) bool { return ch.Chronicle }, func(ctx context.Context) (string, error) {
		l, err := s.loadChronicle(ctx, world, nil)
		if err != nil {
			return "", err
		}
		return s.renderString("chronicle.html", "chronicle-live", l)
	})
}

func (s *Site) loadChronicle(ctx context.Context, world store.World, before *store.ChronicleCursor) (chronicleLive, error) {
	// One extra entry says whether there's an older page.
	records, err := s.store.ListChronicle(ctx, world.WorldID, before, chroniclePageSize+1)
	if err != nil {
		return chronicleLive{}, err
	}
	l := chronicleLive{World: world, Older: before != nil}
	if len(records) > chroniclePageSize {
		records = records[:chroniclePageSize]
		last := records[len(records)-1]
		l.OlderURL = chronicleURL(world.WorldID) + "?before=" + url.QueryEscape(formatChronicleCursor(last.At, last.Key))
	}
	now := s.now().In(s.loc)
	for _, r := range records {
		e, ok := s.chronicleEntry(world, r)
		if !ok {
			continue
		}
		label := dayLabel(r.At.In(s.loc), now)
		if n := len(l.Days); n == 0 || l.Days[n-1].Label != label {
			l.Days = append(l.Days, chronicleDay{Label: label})
		}
		l.Days[len(l.Days)-1].Entries = append(l.Days[len(l.Days)-1].Entries, e)
	}
	return l, nil
}

// The cursor in an older page's URL: the last entry shown, as "<unix nanoseconds>~<entry key>".
func formatChronicleCursor(at time.Time, key string) string {
	return strconv.FormatInt(at.UnixNano(), 10) + "~" + key
}

// parseChronicleCursor reads a cursor; an empty one is the latest page (nil, true).
func parseChronicleCursor(s string) (*store.ChronicleCursor, bool) {
	if s == "" {
		return nil, true
	}
	ns, key, found := strings.Cut(s, "~")
	n, err := strconv.ParseInt(ns, 10, 64)
	if !found || err != nil {
		return nil, false
	}
	return &store.ChronicleCursor{At: time.Unix(0, n), Key: key}, true
}

// dayLabel heads a day of entries: "Today", "Yesterday", "Monday, December 8", and the year too
// when it isn't this one.
func dayLabel(t, now time.Time) string {
	y1, m1, d1 := t.Date()
	day := time.Date(y1, m1, d1, 0, 0, 0, 0, t.Location())
	y2, m2, d2 := now.Date()
	today := time.Date(y2, m2, d2, 0, 0, 0, 0, now.Location())
	switch {
	case day.Equal(today):
		return "Today"
	case day.Equal(today.AddDate(0, 0, -1)):
		return "Yesterday"
	case y1 == y2:
		return t.Format("Monday, January 2")
	default:
		return t.Format("Monday, January 2, 2006")
	}
}

// chronicleEntry renders one entry. ok is false for an entry this version can't tell (an
// accolade that no longer exists), which is left out.
func (s *Site) chronicleEntry(world store.World, r store.ChronicleRecord) (chronicleEntry, bool) {
	story, ok := chronicle.Tell(r, world)
	if !ok {
		return chronicleEntry{}, false
	}
	sum := sha256.Sum256([]byte(r.Key))
	e := chronicleEntry{
		ID:    "ch-" + hex.EncodeToString(sum[:6]),
		Icon:  story.Icon,
		Tone:  story.Tone,
		Note:  story.Note,
		Time:  r.At.In(s.loc).Format("15:04"),
		Stamp: r.At.In(s.loc).Format("Monday, January 2, 2006 at 15:04"),
	}
	var shield *heraldryView
	if r.GroupUID != nil {
		h := resolveHeraldry(store.GroupMember{PrimaryColor: r.PrimaryColor, SecondaryColor: r.SecondaryColor, Crest: r.Crest})
		e.Style = h.Style()
		if h.HasShield() {
			shield = &h
		}
	}
	for _, p := range story.Parts {
		part := prosePart{Text: p.Text, URL: p.Path}
		if p.Faction {
			part.Shield = shield
		}
		e.Parts = append(e.Parts, part)
	}
	return e, true
}
