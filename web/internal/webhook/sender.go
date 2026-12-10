package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/jaksonkallio/civilization-simulator/web/internal/chronicle"
	"github.com/jaksonkallio/civilization-simulator/web/internal/store"
)

const (
	// Freshness is how recent an entry must be to be sent. Entries the projector writes late
	// (stats buffered by the mod while this service was down) are history by then, not news.
	Freshness = 5 * time.Minute
	// MaxAttempts is how many times a message is tried before it's dropped.
	MaxAttempts = 5
	// queueSize bounds each webhook's backlog of messages; when full, the oldest is dropped.
	queueSize = 100
	// jobQueueSize bounds the batches of new entries waiting to be looked up.
	jobQueueSize = 256
)

// Store is what the sender reads. Implemented by store.Store.
type Store interface {
	GetWorld(ctx context.Context, worldID string) (store.World, error)
	ChronicleRecordsByKey(ctx context.Context, worldID string, keys []string) ([]store.ChronicleRecord, error)
}

// Sender mirrors new Chronicle entries to the configured webhooks. It implements
// chronicle.Mirror; Run does the work.
type Sender struct {
	store  Store
	base   string // the site's public URL, for links; may be empty
	log    *slog.Logger
	client *http.Client
	now    func() time.Time
	// retryBase is the first retry's delay; each later one doubles it.
	retryBase time.Duration

	jobs    chan job
	workers []*worker
}

type job struct {
	worldID string
	keys    []string
}

// worker delivers one webhook's messages, in order.
type worker struct {
	hook  Hook
	queue chan []byte
}

func NewSender(st Store, cfg Config, publicURL string, log *slog.Logger) *Sender {
	s := &Sender{
		store: st, base: publicURL, log: log, now: time.Now, retryBase: 2 * time.Second,
		client: &http.Client{Timeout: 15 * time.Second},
		jobs:   make(chan job, jobQueueSize),
	}
	for _, h := range cfg.Webhooks {
		s.workers = append(s.workers, &worker{hook: h, queue: make(chan []byte, queueSize)})
	}
	return s
}

// ChronicleAdded implements chronicle.Mirror. It never blocks: if the sender is far behind, the
// entries are dropped.
func (s *Sender) ChronicleAdded(worldID string, keys []string) {
	select {
	case s.jobs <- job{worldID, keys}:
	default:
		s.log.Warn("webhooks: backlog full, dropping new chronicle entries", "world_id", worldID, "entries", len(keys))
	}
}

// Run sends messages until ctx ends.
func (s *Sender) Run(ctx context.Context) {
	for _, w := range s.workers {
		go s.deliverAll(ctx, w)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-s.jobs:
			s.dispatch(ctx, j)
		}
	}
}

// dispatch looks up new entries, then queues a message for each webhook that wants any of them.
func (s *Sender) dispatch(ctx context.Context, j job) {
	world, err := s.store.GetWorld(ctx, j.worldID)
	if err != nil {
		s.log.Error("webhooks: loading world", "world_id", j.worldID, "err", err)
		return
	}
	records, err := s.store.ChronicleRecordsByKey(ctx, j.worldID, j.keys)
	if err != nil {
		s.log.Error("webhooks: loading entries", "world_id", j.worldID, "err", err)
		return
	}
	var fresh []told
	cutoff := s.now().Add(-Freshness)
	for _, r := range records {
		if r.At.Before(cutoff) {
			continue
		}
		if st, ok := chronicle.Tell(r, world); ok {
			fresh = append(fresh, told{r, st})
		}
	}
	for _, w := range s.workers {
		var wanted []told
		for _, e := range fresh {
			if w.hook.wants(world.ServerID, e.Kind) {
				wanted = append(wanted, e)
			}
		}
		for len(wanted) > 0 {
			n := min(len(wanted), maxPerMessage)
			body, err := s.format(w.hook, world, wanted[:n])
			if err != nil {
				s.log.Error("webhooks: formatting", "webhook", w.hook.Name, "err", err)
				break
			}
			s.enqueue(w, body)
			wanted = wanted[n:]
		}
	}
}

func (s *Sender) format(h Hook, world store.World, entries []told) ([]byte, error) {
	if h.Format == FormatDiscord {
		return discordBody(h, world, s.base, entries)
	}
	return jsonBody(world, s.base, entries)
}

// enqueue adds a message to a webhook's queue, dropping the oldest waiting one if it's full.
func (s *Sender) enqueue(w *worker, body []byte) {
	for {
		select {
		case w.queue <- body:
			return
		default:
		}
		select {
		case <-w.queue:
			s.log.Warn("webhooks: queue full, dropped the oldest message", "webhook", w.hook.Name)
		default:
		}
	}
}

func (s *Sender) deliverAll(ctx context.Context, w *worker) {
	for {
		select {
		case <-ctx.Done():
			return
		case body := <-w.queue:
			s.deliver(ctx, w.hook, body)
		}
	}
}

// deliver posts one message, retrying server errors, network errors and rate limits with
// backoff, up to MaxAttempts. Anything else, or running out of attempts, drops the message.
func (s *Sender) deliver(ctx context.Context, h Hook, body []byte) {
	for attempt := 1; ; attempt++ {
		wait, retry, err := s.post(ctx, h, body)
		if err == nil {
			return
		}
		if !retry || attempt >= MaxAttempts {
			s.log.Warn("webhooks: giving up on a message", "webhook", h.Name, "attempts", attempt, "err", err)
			return
		}
		if wait == 0 {
			wait = s.retryBase << (attempt - 1)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// post sends one request. On failure it says whether to retry, and how long the server asked us
// to wait (zero: use the backoff).
func (s *Sender) post(ctx context.Context, h Hook, body []byte) (wait time.Duration, retry bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.URL, bytes.NewReader(body))
	if err != nil {
		return 0, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "civsim-chronicle-webhook")
	if h.Format == FormatJSON && h.Secret != "" {
		ts := strconv.FormatInt(s.now().Unix(), 10)
		req.Header.Set("X-Civsim-Timestamp", ts)
		req.Header.Set("X-Civsim-Signature", "sha256="+signature(h.Secret, ts, body))
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, true, err // the network, a timeout: worth another try
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return 0, false, nil
	case resp.StatusCode == http.StatusTooManyRequests:
		return retryAfter(resp, respBody), true, httpError(resp)
	case resp.StatusCode >= 500 || resp.StatusCode == http.StatusRequestTimeout:
		return 0, true, httpError(resp)
	default:
		return 0, false, httpError(resp) // a bad or revoked webhook: retrying won't help
	}
}

// signature is how a JSON webhook proves a payload is ours: the hex HMAC-SHA256, keyed by the
// webhook's secret, of the X-Civsim-Timestamp header, a ".", and the body.
func signature(secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "."))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// retryAfter reads how long a rate-limited request should wait: Discord's JSON retry_after
// (seconds), else the Retry-After header, capped at a minute.
func retryAfter(resp *http.Response, body []byte) time.Duration {
	var d time.Duration
	var discord struct {
		RetryAfter float64 `json:"retry_after"`
	}
	if json.Unmarshal(body, &discord) == nil && discord.RetryAfter > 0 {
		d = time.Duration(discord.RetryAfter * float64(time.Second))
	} else if secs, err := strconv.ParseFloat(resp.Header.Get("Retry-After"), 64); err == nil && secs > 0 {
		d = time.Duration(secs * float64(time.Second))
	}
	return min(d, time.Minute)
}

type statusError struct{ status string }

func (e statusError) Error() string { return "webhook responded " + e.status }

func httpError(resp *http.Response) error { return statusError{resp.Status} }
