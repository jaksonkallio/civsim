package ingest

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/labstack/echo/v5"
)

// Ingester persists a batch. Implemented by store.Store.
type Ingester interface {
	Ingest(ctx context.Context, b *Batch) (Result, error)
}

// Result is the response body for an accepted batch.
type Result struct {
	Received   int `json:"received"`
	Duplicates int `json:"duplicates"`
	Stored     int `json:"stored"`
	// Skipped counts events that were not stored, keyed by "type: reason".
	Skipped map[string]int `json:"skipped,omitempty"`
}

// Notifier is told which players' stats changed after a batch is stored, to drive live views.
// Implemented by live.Hub.
type Notifier interface {
	PlayersChanged(worldID string, playerUIDs []string)
}

type Handler struct {
	ing    Ingester
	notify Notifier // may be nil
	log    *slog.Logger
}

func NewHandler(ing Ingester, notify Notifier, log *slog.Logger) *Handler {
	return &Handler{ing: ing, notify: notify, log: log}
}

// PostEvents handles POST /api/v1/events.
//
// Status codes matter to the mod: it retries on 5xx (and 408/429) and drops the batch on any
// other 4xx. So a malformed envelope is 400 (resending won't fix it), while a database problem is
// 500 so the batch comes back once the database does.
func (h *Handler) PostEvents(c *echo.Context) error {
	var b Batch
	if err := json.NewDecoder(c.Request().Body).Decode(&b); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid JSON: "+err.Error())
	}
	if err := b.Validate(); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}

	res, err := h.ing.Ingest(c.Request().Context(), &b)
	if err != nil {
		h.log.Error("ingesting batch failed", "server_id", b.ServerID, "world_id", b.WorldID, "events", len(b.Events), "err", err)
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to store events")
	}

	if len(res.Skipped) > 0 {
		h.log.Warn("skipped events", "server_id", b.ServerID, "world_id", b.WorldID, "skipped", res.Skipped)
	}
	h.log.Debug("ingested batch", "server_id", b.ServerID, "world_id", b.WorldID,
		"received", res.Received, "stored", res.Stored, "duplicates", res.Duplicates)

	// Only after the commit, so anything a live view re-reads already includes this batch.
	if h.notify != nil && res.Stored > 0 {
		h.notify.PlayersChanged(b.WorldID, changedPlayers(b.Events))
	}
	return c.JSON(http.StatusOK, res)
}

// changedPlayers lists the distinct players an event batch touches: each event's player, plus
// the killer of a PvP death (their kill count changed too).
func changedPlayers(events []Event) []string {
	seen := map[string]bool{}
	var uids []string
	add := func(uid string) {
		if uid != "" && !seen[uid] {
			seen[uid] = true
			uids = append(uids, uid)
		}
	}
	for i := range events {
		e := &events[i]
		if e.Player != nil {
			add(e.Player.UID)
		}
		if e.Type == TypePlayerDeath {
			var d PlayerDeathData
			if e.DecodeData(&d) == nil && d.KillerPlayer != nil {
				add(d.KillerPlayer.UID)
			}
		}
	}
	return uids
}
