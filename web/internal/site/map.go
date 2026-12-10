package site

import (
	"context"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/jaksonkallio/civsim/web/internal/live"
	"github.com/jaksonkallio/civsim/web/internal/store"
)

type mapLive struct {
	World  store.World
	Map    realmMap
	Online int // drawn, i.e. online in the overworld
}

func (s *Site) loadMapLive(ctx context.Context, world store.World) (mapLive, error) {
	summaries, err := s.store.ListPlayerSummaries(ctx, world.WorldID)
	if err != nil {
		return mapLive{}, err
	}
	members, err := s.store.ListGroupMembers(ctx, world.WorldID)
	if err != nil {
		return mapLive{}, err
	}
	color := dotColors(members)
	var recent map[string][]live.TrailPoint
	if s.trails != nil {
		recent = s.trails.Recent(world.WorldID)
	}

	now := s.now()
	var players []mapPlayer
	offworld := 0
	for _, p := range summaries {
		if !isOnline(p, now) || p.LastX == nil || p.LastZ == nil {
			continue
		}
		// Other dimensions have their own coordinates; plotting them would mislead.
		if p.LastDimension != nil && *p.LastDimension != 0 {
			offworld++
			continue
		}
		players = append(players, mapPlayer{
			UID: p.UID, Name: p.Name, URL: playerURL(world.WorldID, p.Name),
			X: *p.LastX, Z: *p.LastZ, Color: color[p.UID], Trail: trailOf(recent[p.UID], now),
		})
	}
	return mapLive{World: world, Map: buildRealmMap(players, offworld, world.SpawnX, world.SpawnZ), Online: len(players)}, nil
}

type mapData struct {
	layout
	LiveURL string
	Live    mapLive
}

func (s *Site) mapPage(c *echo.Context) error {
	ctx := c.Request().Context()
	world, worlds, err := s.loadWorld(ctx, c.Param("worldID"))
	if err != nil {
		return s.worldError(c, err)
	}
	l, err := s.loadMapLive(ctx, world)
	if err != nil {
		return s.serverError(c, err)
	}
	return s.render(c, http.StatusOK, "map.html", "layout", mapData{
		layout: layout{
			Title: "Map of " + world.DisplayName(), World: &world, Worlds: worlds, Realm: s.realmStatus(ctx, world.WorldID), Section: "map",
			Crumbs: []crumb{{"Realms", "/"}, {world.DisplayName(), worldURL(world.WorldID)}, {"Map", ""}},
		},
		LiveURL: streamURL("worlds", world.WorldID, "live", "map"),
		Live:    l,
	})
}

// mapStream re-renders the map on any change in the world: every snapshot can move a dot.
func (s *Site) mapStream(c *echo.Context) error {
	world, err := s.store.GetWorld(c.Request().Context(), c.Param("worldID"))
	if err != nil {
		return s.worldError(c, err)
	}
	return s.stream(c, world.WorldID, func(ch live.Change) bool { return !ch.Chronicle }, func(ctx context.Context) (string, error) {
		l, err := s.loadMapLive(ctx, world)
		if err != nil {
			return "", err
		}
		return s.renderString("map.html", "map-live", l)
	})
}

// dotColors picks each player's map colour: that of their most senior faction with colours
// (leader over officer over member). Between factions of equal standing, the one they have
// belonged to longest wins; a membership with no recorded join time counts as newest, and the
// faction name settles anything left so the choice is stable.
func dotColors(members []store.GroupMember) map[string]string {
	best := map[string]store.GroupMember{}
	better := func(a, b store.GroupMember) bool {
		if ra, rb := levelRank(a.Level), levelRank(b.Level); ra != rb {
			return ra < rb
		}
		switch {
		case a.JoinedAt != nil && b.JoinedAt != nil && !a.JoinedAt.Equal(*b.JoinedAt):
			return a.JoinedAt.Before(*b.JoinedAt)
		case a.JoinedAt != nil && b.JoinedAt == nil:
			return true
		case a.JoinedAt == nil && b.JoinedAt != nil:
			return false
		}
		return a.GroupName < b.GroupName
	}
	for _, m := range members {
		if resolveHeraldry(m).Field == "" {
			continue // a faction without colours can't colour a dot
		}
		if cur, ok := best[m.PlayerUID]; !ok || better(m, cur) {
			best[m.PlayerUID] = m
		}
	}
	colors := make(map[string]string, len(best))
	for uid, m := range best {
		colors[uid] = resolveHeraldry(m).Field
	}
	return colors
}

// trailOf converts a player's recorded positions for the map builder.
func trailOf(points []live.TrailPoint, now time.Time) []trailPoint {
	out := make([]trailPoint, len(points))
	for i, p := range points {
		out[i] = trailPoint{X: p.X, Z: p.Z, Dimension: p.Dimension, Age: now.Sub(p.At)}
	}
	return out
}
