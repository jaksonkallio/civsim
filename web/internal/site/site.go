// Package site serves the stats frontend: server-rendered HTML, kept live by Datastar over SSE.
// The browser runs no code of ours; Datastar opens one stream per page and morphs in the HTML
// fragments the server sends.
package site

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/starfederation/datastar-go/datastar"

	"github.com/jaksonkallio/realmkeeper/web/internal/accolades"
	"github.com/jaksonkallio/realmkeeper/web/internal/ingest"
	"github.com/jaksonkallio/realmkeeper/web/internal/live"
	"github.com/jaksonkallio/realmkeeper/web/internal/paths"
	"github.com/jaksonkallio/realmkeeper/web/internal/store"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

// Store is the read side the site needs. Implemented by store.Store.
type Store interface {
	ListWorlds(ctx context.Context) ([]store.World, error)
	GetWorld(ctx context.Context, worldID string) (store.World, error)
	ListPlayerSummaries(ctx context.Context, worldID string) ([]store.PlayerSummary, error)
	PlayerSummaryByName(ctx context.Context, worldID, name string) (store.PlayerSummary, error)
	PlayerSeries(ctx context.Context, worldID, playerUID string, since time.Time) ([]store.SeriesPoint, error)
	PlayerHourlyMinutes(ctx context.Context, worldID, playerUID string, since time.Time) ([]store.HourMinutes, error)
	PlayerTopSubjects(ctx context.Context, worldID, playerUID, action string, limit int) ([]store.SubjectCount, error)
	PlayerRecentDeaths(ctx context.Context, worldID, playerUID string, limit int) ([]store.DeathRecord, error)
	ListGroupMembers(ctx context.Context, worldID string) ([]store.GroupMember, error)
	AccoladeMetrics(ctx context.Context, worldID string, q store.MetricsQuery) ([]store.PlayerMetrics, error)
	ListChronicle(ctx context.Context, worldID string, before *store.ChronicleCursor, limit int) ([]store.ChronicleRecord, error)
	GetRealmSchedule(ctx context.Context, worldID string) (store.RealmSchedule, bool, error)
}

const (
	// A stream re-renders at most this often, however many changes arrive: a busy server sends
	// a snapshot per player every 5s, and one render covers all of them.
	streamThrottle = time.Second
	// A stream also re-renders on this interval with no changes, so a player who stops sending
	// snapshots (crash, lost connection) flips to offline without waiting for anyone else.
	streamRefresh = 10 * time.Second
)

type Site struct {
	store  Store
	hub    *live.Hub
	trails *live.Trails // recent positions for the map; may be nil
	log    *slog.Logger
	loc    *time.Location
	done   <-chan struct{}
	now    func() time.Time

	pages  map[string]*template.Template
	assets map[string]string // static file name -> versioned URL

	accolades accoladeCache
}

// New builds the site. done closes on server shutdown, ending open streams so graceful shutdown
// doesn't wait on them. Times display in loc.
func New(st Store, hub *live.Hub, trails *live.Trails, log *slog.Logger, loc *time.Location, done <-chan struct{}) (*Site, error) {
	s := &Site{store: st, hub: hub, trails: trails, log: log, loc: loc, done: done, now: time.Now, pages: map[string]*template.Template{}}
	if err := s.hashAssets(); err != nil {
		return nil, err
	}
	funcs := template.FuncMap{
		"asset":        func(name string) string { return s.assets[name] },
		"count":        formatCount,
		"pretty":       prettyCode,
		"minutes":      formatMinutes,
		"date":         func(t time.Time) string { return t.In(s.loc).Format("Jan 2, 2006") },
		"when":         func(t time.Time) string { return t.In(s.loc).Format("Jan 2, 15:04") },
		"ago":          func(t time.Time) string { return formatAgo(t, s.now()) },
		"cause":        deathCause,
		"pct":          func(v float64) string { return fmt.Sprintf("%.1f%%", v) },
		"worldURL":     worldURL,
		"accoladesURL": paths.Accolades,
		"mapURL":       paths.Map,
		"chronicleURL": chronicleURL,
		"sessionsURL":  sessionsURL,
		"icon":         lookupIcon,
		"iconAuthors":  iconAuthors,
	}
	for _, page := range []string{"worlds.html", "players.html", "player.html", "accolades.html", "map.html", "chronicle.html", "sessions.html", "message.html"} {
		t, err := template.New("").Funcs(funcs).ParseFS(templateFS, "templates/layout.html", "templates/partials.html", "templates/"+page)
		if err != nil {
			return nil, fmt.Errorf("parsing %s: %w", page, err)
		}
		s.pages[page] = t
	}
	return s, nil
}

// hashAssets gives each static file a content-hashed URL so it can be cached forever and still
// update on deploy.
func (s *Site) hashAssets() error {
	s.assets = map[string]string{}
	return fs.WalkDir(staticFS, "static", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := staticFS.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(body)
		name := strings.TrimPrefix(path, "static/")
		s.assets[name] = "/static/" + name + "?v=" + hex.EncodeToString(sum[:6])
		return nil
	})
}

func (s *Site) Register(e *echo.Echo) {
	static, _ := fs.Sub(staticFS, "static")
	files := http.StripPrefix("/static/", http.FileServerFS(static))
	e.GET("/static/*", func(c *echo.Context) error {
		if c.QueryParam("v") != "" {
			c.Response().Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		files.ServeHTTP(c.Response(), c.Request())
		return nil
	})

	e.GET("/", s.worldsPage)
	e.GET("/worlds", func(c *echo.Context) error { return c.Redirect(http.StatusMovedPermanently, "/") })
	e.GET("/worlds/:worldID", func(c *echo.Context) error {
		return c.Redirect(http.StatusFound, worldURL(c.Param("worldID")))
	})
	e.GET("/worlds/:worldID/players", s.playersPage)
	e.GET("/worlds/:worldID/players/:username", s.playerPage)
	// Streams live outside /players/ so a player named "live" can't collide with them.
	e.GET("/worlds/:worldID/live/players", s.playersStream)
	e.GET("/worlds/:worldID/live/players/:username", s.playerStream)
	e.GET("/worlds/:worldID/accolades", s.accoladesPage)
	e.GET("/worlds/:worldID/live/accolades", s.accoladesStream)
	e.GET("/worlds/:worldID/map", s.mapPage)
	e.GET("/worlds/:worldID/live/map", s.mapStream)
	e.GET("/worlds/:worldID/chronicle", s.chroniclePage)
	e.GET("/worlds/:worldID/live/chronicle", s.chronicleStream)
	e.GET("/worlds/:worldID/sessions", s.sessionsPage)
}

// layout is what every page passes to the layout template.
type layout struct {
	Title  string
	World  *store.World // the selected world, if any
	Crumbs []crumb
	// Section highlights a tab in the world navigation: "players", "accolades", "map", "chronicle" or "sessions".
	Section string
	// Realm is where the realm stands in its schedule; nil when it has none.
	Realm *realmStatus
	// Online is how many adventurers are in the realm now, for the Adventurers tab.
	Online int
}

type crumb struct {
	Label string
	URL   string // empty for the current page
}

// --- Pages ---------------------------------------------------------------------------------

type worldsData struct {
	layout
	Latest *store.World
	Older  []store.World
}

func (s *Site) worldsPage(c *echo.Context) error {
	worlds, err := s.store.ListWorlds(c.Request().Context())
	if err != nil {
		return s.serverError(c, err)
	}
	d := worldsData{layout: layout{Title: "Realms"}}
	if len(worlds) > 0 {
		d.Latest, d.Older = &worlds[0], worlds[1:]
	}
	return s.render(c, http.StatusOK, "worlds.html", "layout", d)
}

type playersData struct {
	layout
	LiveURL string
	Live    playersLive
}

// playersLive is the part of the players page that streams.
type playersLive struct {
	World     store.World
	Factions  []factionView
	Wanderers wanderersView
	Total     int // distinct players, however many factions they're in
	Online    int
}

func (s *Site) loadPlayersLive(ctx context.Context, world store.World) (playersLive, error) {
	summaries, err := s.store.ListPlayerSummaries(ctx, world.WorldID)
	if err != nil {
		return playersLive{}, err
	}
	members, err := s.store.ListGroupMembers(ctx, world.WorldID)
	if err != nil {
		return playersLive{}, err
	}
	now := s.now()
	l := playersLive{World: world, Total: len(summaries)}
	views := make([]playerView, len(summaries))
	for i, p := range summaries {
		views[i] = newPlayerView(world.WorldID, p, now)
		if views[i].Online {
			l.Online++
		}
	}
	standings, err := s.accolades.get(ctx, s.store, world.WorldID, now)
	if err != nil {
		return playersLive{}, err
	}
	for i := range views {
		if held := accolades.Held(standings, views[i].UID); len(held) > 0 {
			views[i].Accolade = &held[0] // the most prominent, by definition order
		}
	}
	l.Factions, l.Wanderers = buildFactions(views, members)
	return l, nil
}

func (s *Site) playersPage(c *echo.Context) error {
	ctx := c.Request().Context()
	world, err := s.loadWorld(ctx, c.Param("worldID"))
	if err != nil {
		return s.worldError(c, err)
	}
	l, err := s.loadPlayersLive(ctx, world)
	if err != nil {
		return s.serverError(c, err)
	}
	d := playersData{
		layout: layout{
			Title: "Adventurers of " + world.DisplayName(), World: &world, Realm: s.realmStatus(ctx, world.WorldID), Online: s.onlineCount(ctx, world.WorldID),
			Crumbs: []crumb{{"Realms", "/"}, {world.DisplayName(), worldURL(world.WorldID)}, {"Adventurers", ""}}, Section: "players",
		},
		LiveURL: streamURL("worlds", world.WorldID, "live", "players"),
		Live:    l,
	}
	return s.render(c, http.StatusOK, "players.html", "layout", d)
}

type playerData struct {
	layout
	LiveURL string
	Live    playerLive

	Ranges     []rangeLink
	Range      chartRange
	Health     lineChart
	Saturation lineChart
	Heatmap    heatmap
	TopBroken  []store.SubjectCount
	TopPlaced  []store.SubjectCount
	TopSlain   []store.SubjectCount
	Deaths     []store.DeathRecord
}

// playerLive is the part of the player page that streams.
type playerLive struct {
	World     store.World
	Player    playerView
	Factions  []factionRole          // the player's memberships, leader roles first
	Accolades []accolades.Definition // titles the player holds, most prominent first
}

func (s *Site) loadPlayerLive(ctx context.Context, world store.World, p store.PlayerSummary) (playerLive, error) {
	members, err := s.store.ListGroupMembers(ctx, world.WorldID)
	if err != nil {
		return playerLive{}, err
	}
	l := playerLive{World: world, Player: newPlayerView(world.WorldID, p, s.now())}
	standings, err := s.accolades.get(ctx, s.store, world.WorldID, s.now())
	if err != nil {
		return playerLive{}, err
	}
	l.Accolades = accolades.Held(standings, p.UID)
	for _, m := range members {
		if m.PlayerUID == p.UID {
			l.Factions = append(l.Factions, factionRole{GroupMember: m, Heraldry: resolveHeraldry(m)})
		}
	}
	sort.SliceStable(l.Factions, func(i, j int) bool { return levelRank(l.Factions[i].Level) < levelRank(l.Factions[j].Level) })
	return l, nil
}

type rangeLink struct {
	Label  string
	URL    string
	Active bool
}

func (s *Site) playerPage(c *echo.Context) error {
	ctx := c.Request().Context()
	world, err := s.loadWorld(ctx, c.Param("worldID"))
	if err != nil {
		return s.worldError(c, err)
	}
	p, err := s.store.PlayerSummaryByName(ctx, world.WorldID, c.Param("username"))
	if errors.Is(err, store.ErrNotFound) {
		return s.message(c, http.StatusNotFound, "No such adventurer",
			"Nobody by that name has been seen in "+world.DisplayName()+".", worldURL(world.WorldID), "Back to the adventurers")
	}
	if err != nil {
		return s.serverError(c, err)
	}

	now := s.now()
	r := findRange(c.QueryParam("range"))
	pl, err := s.loadPlayerLive(ctx, world, p)
	if err != nil {
		return s.serverError(c, err)
	}
	view := pl.Player
	d := playerData{
		layout: layout{
			Title: p.Name + " · " + world.DisplayName(), World: &world, Realm: s.realmStatus(ctx, world.WorldID), Online: s.onlineCount(ctx, world.WorldID),
			Crumbs: []crumb{{"Realms", "/"}, {world.DisplayName(), worldURL(world.WorldID)}, {"Adventurers", worldURL(world.WorldID)}, {p.Name, ""}}, Section: "players",
		},
		LiveURL: streamURL("worlds", world.WorldID, "live", "players", p.Name),
		Live:    pl,
		Range:   r,
	}
	for _, opt := range chartRanges {
		d.Ranges = append(d.Ranges, rangeLink{Label: opt.Label, URL: view.URL + "?range=" + opt.Key, Active: opt.Key == r.Key})
	}

	series, err := s.store.PlayerSeries(ctx, world.WorldID, p.UID, now.Add(-r.Span))
	if err != nil {
		return s.serverError(c, err)
	}
	healthMax := 0.0
	for _, pt := range series {
		if pt.MaxHealth != nil && *pt.MaxHealth > healthMax {
			healthMax = *pt.MaxHealth
		}
	}
	if healthMax == 0 {
		healthMax = 15 // Vintage Story's default max health
	}
	d.Health = buildLineChart(series, func(p store.SeriesPoint) *float64 { return p.Health }, now, r, healthMax, s.loc)
	d.Saturation = buildLineChart(series, func(p store.SeriesPoint) *float64 { return p.Saturation }, now, r, maxSaturation, s.loc)

	first, weeks := heatmapStart(now, world.FirstSeenAt, s.loc)
	hours, err := s.store.PlayerHourlyMinutes(ctx, world.WorldID, p.UID, first)
	if err != nil {
		return s.serverError(c, err)
	}
	d.Heatmap = buildHeatmap(hours, first, weeks, now, s.loc)

	for _, q := range []struct {
		action string
		dst    *[]store.SubjectCount
	}{
		{ingest.ActionBlockBroken, &d.TopBroken},
		{ingest.ActionBlockPlaced, &d.TopPlaced},
		{ingest.ActionCreatureKilled, &d.TopSlain},
	} {
		if *q.dst, err = s.store.PlayerTopSubjects(ctx, world.WorldID, p.UID, q.action, 8); err != nil {
			return s.serverError(c, err)
		}
	}
	if d.Deaths, err = s.store.PlayerRecentDeaths(ctx, world.WorldID, p.UID, 10); err != nil {
		return s.serverError(c, err)
	}
	return s.render(c, http.StatusOK, "player.html", "layout", d)
}

// --- Streams -------------------------------------------------------------------------------

func (s *Site) playersStream(c *echo.Context) error {
	world, err := s.store.GetWorld(c.Request().Context(), c.Param("worldID"))
	if err != nil {
		return s.worldError(c, err)
	}
	return s.stream(c, world, "players", func(ch live.Change) bool { return !ch.Chronicle }, func(ctx context.Context) (string, error) {
		l, err := s.loadPlayersLive(ctx, world)
		if err != nil {
			return "", err
		}
		return s.renderString("players.html", "players-live", l)
	})
}

func (s *Site) playerStream(c *echo.Context) error {
	ctx := c.Request().Context()
	world, err := s.store.GetWorld(ctx, c.Param("worldID"))
	if err != nil {
		return s.worldError(c, err)
	}
	p, err := s.store.PlayerSummaryByName(ctx, world.WorldID, c.Param("username"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return c.NoContent(http.StatusNotFound)
		}
		return err
	}
	uid := p.UID
	return s.stream(c, world, "players", func(ch live.Change) bool { return ch.Has(uid) }, func(ctx context.Context) (string, error) {
		p, err := s.store.PlayerSummaryByName(ctx, world.WorldID, p.Name)
		if err != nil {
			return "", err
		}
		l, err := s.loadPlayerLive(ctx, world, p)
		if err != nil {
			return "", err
		}
		return s.renderString("player.html", "player-stream", l)
	})
}

// stream holds an SSE connection open, sending a freshly rendered fragment when a relevant change
// arrives (throttled) and on a refresh timer. Datastar morphs the fragment into the page by id.
// Each update also carries the realm's tabs, so the counts in them (adventurers online, time left
// in the session) stay current; section is the page's tab.
func (s *Site) stream(c *echo.Context, world store.World, section string, relevant func(live.Change) bool, render func(context.Context) (string, error)) error {
	worldID := world.WorldID
	sub := s.hub.Subscribe(worldID)
	defer sub.Close()

	sse := datastar.NewSSE(c.Response(), c.Request())
	ctx := sse.Context()
	send := func() bool {
		html, err := render(ctx)
		if err == nil {
			var nav string
			nav, err = s.renderString("players.html", "world-nav", layout{
				World: &world, Section: section, Realm: s.realmStatus(ctx, worldID), Online: s.onlineCount(ctx, worldID),
			})
			html += nav
		}
		if err != nil {
			if ctx.Err() == nil {
				s.log.Error("rendering live fragment", "world_id", worldID, "err", err)
			}
			return ctx.Err() == nil // keep the stream; the next change or refresh retries
		}
		return sse.PatchElements(html) == nil
	}

	// Render immediately: the page may be stale by the time the stream opens (or reopens after
	// the tab was hidden).
	if !send() {
		return nil
	}
	refresh := time.NewTicker(streamRefresh)
	defer refresh.Stop()
	var throttle <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-s.done:
			return nil
		case ch := <-sub.C:
			if throttle == nil && relevant(ch) {
				throttle = time.After(streamThrottle)
			}
		case <-throttle:
			throttle = nil
			if !send() {
				return nil
			}
		case <-refresh.C:
			if !send() {
				return nil
			}
		}
	}
}

// --- Helpers -------------------------------------------------------------------------------

func (s *Site) loadWorld(ctx context.Context, worldID string) (store.World, error) {
	return s.store.GetWorld(ctx, worldID)
}

func (s *Site) worldError(c *echo.Context, err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return s.message(c, http.StatusNotFound, "No such realm", "That world isn't in the records.", "/", "Choose a realm")
	}
	return s.serverError(c, err)
}

type messageData struct {
	layout
	Heading  string
	Body     string
	LinkURL  string
	LinkText string
}

func (s *Site) message(c *echo.Context, code int, heading, body, linkURL, linkText string) error {
	return s.render(c, code, "message.html", "layout", messageData{
		layout: layout{Title: heading}, Heading: heading, Body: body, LinkURL: linkURL, LinkText: linkText,
	})
}

func (s *Site) serverError(c *echo.Context, err error) error {
	s.log.Error("rendering page", "path", c.Request().URL.Path, "err", err)
	return s.message(c, http.StatusInternalServerError, "Something went wrong",
		"The scribes couldn't read the records just now. Try again shortly.", "/", "Back to the realms")
}

func (s *Site) render(c *echo.Context, code int, page, name string, data any) error {
	var buf bytes.Buffer
	if err := s.pages[page].ExecuteTemplate(&buf, name, data); err != nil {
		s.log.Error("executing template", "page", page, "err", err)
		return c.String(http.StatusInternalServerError, "template error")
	}
	return c.HTMLBlob(code, buf.Bytes())
}

func (s *Site) renderString(page, name string, data any) (string, error) {
	var buf bytes.Buffer
	if err := s.pages[page].ExecuteTemplate(&buf, name, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}
