package ingest

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/labstack/echo/v5"

	"github.com/jaksonkallio/civilization-simulator/web/internal/wire"
)

// Ingester persists a batch. Implemented by store.Store.
type Ingester interface {
	Ingest(ctx context.Context, b *wire.Batch) (Result, error)
}

// Result is the response body for an accepted batch.
type Result struct {
	Received   int `json:"received"`
	Duplicates int `json:"duplicates"`
	Stored     int `json:"stored"`
	// Skipped counts events that were not stored, keyed by "type: reason".
	Skipped map[string]int `json:"skipped,omitempty"`
}

type Handler struct {
	ing Ingester
	log *slog.Logger
}

func NewHandler(ing Ingester, log *slog.Logger) *Handler {
	return &Handler{ing: ing, log: log}
}

// PostEvents handles POST /api/v1/events.
//
// Status codes matter to the mod: it retries on 5xx (and 408/429) and drops the batch on any
// other 4xx. So a malformed envelope is 400 (resending won't fix it), while a database problem is
// 500 so the batch comes back once the database does.
func (h *Handler) PostEvents(c *echo.Context) error {
	var b wire.Batch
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
	return c.JSON(http.StatusOK, res)
}
