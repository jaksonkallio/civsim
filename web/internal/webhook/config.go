// Package webhook mirrors new Chronicle entries to webhooks: Discord channels, or any endpoint
// that takes JSON.
//
// It is a best-effort mirror. The Chronicle on the site is the record; nothing here is stored.
// Only entries the projector has just written are sent, and only while they are fresh, so a
// rebuild or a backlog after downtime doesn't flood a channel. Each message gets a few retries,
// tracked in memory, and is then dropped.
package webhook

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/jaksonkallio/realmkeeper/web/internal/chronicle"
)

// Formats a webhook can take.
const (
	FormatDiscord = "discord"
	FormatJSON    = "json"
)

// Config is the webhooks file (REALMKEEPER_WEBHOOKS_FILE), e.g.
//
//	{"webhooks": [
//	  {"name": "discord", "format": "discord", "url": "https://discord.com/api/webhooks/…",
//	   "kinds": ["slain", "accolade_claimed", "faction_founded"]},
//	  {"name": "bot", "format": "json", "url": "https://example.com/realmkeeper", "secret": "…"}
//	]}
type Config struct {
	Webhooks []Hook `json:"webhooks"`
}

type Hook struct {
	// Name identifies the webhook in logs; its URL is a secret and is never logged.
	Name   string `json:"name"`
	URL    string `json:"url"`
	Format string `json:"format"` // FormatDiscord or FormatJSON
	// Servers limits the webhook to these servers (the mod's ServerId), so it follows a server
	// across world resets. Empty: every server.
	Servers []string `json:"servers"`
	// Kinds limits the webhook to these entry kinds (see chronicle.Kinds). Empty: every kind.
	Kinds []string `json:"kinds"`
	// Username is the name Discord shows messages under. Default "The Chronicle".
	Username string `json:"username"`
	// Secret signs JSON payloads (see signature); empty sends them unsigned.
	Secret string `json:"secret"`
}

// LoadConfig reads and checks a webhooks file.
func LoadConfig(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("reading webhooks file: %w", err)
	}
	var cfg Config
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("parsing webhooks file: %w", err)
	}
	if err := cfg.validate(); err != nil {
		return Config{}, fmt.Errorf("webhooks file: %w", err)
	}
	return cfg, nil
}

func (c *Config) validate() error {
	for i := range c.Webhooks {
		h := &c.Webhooks[i]
		if h.Name == "" {
			h.Name = fmt.Sprintf("webhook %d", i+1)
		}
		u, err := url.Parse(h.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return fmt.Errorf("%s: url must be an http(s) URL", h.Name)
		}
		switch h.Format {
		case FormatDiscord:
			if h.Username == "" {
				h.Username = "The Chronicle"
			}
		case FormatJSON:
		default:
			return fmt.Errorf("%s: format must be %q or %q", h.Name, FormatDiscord, FormatJSON)
		}
		for _, k := range h.Kinds {
			if !slices.Contains(chronicle.Kinds, k) {
				return fmt.Errorf("%s: unknown kind %q (known: %s)", h.Name, k, strings.Join(chronicle.Kinds, ", "))
			}
		}
	}
	return nil
}

// PublicURL checks the site's public base URL (REALMKEEPER_PUBLIC_URL), which webhook messages link
// to, and returns it without a trailing slash. Empty is allowed: messages then carry no links.
func PublicURL(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", errors.New("REALMKEEPER_PUBLIC_URL must be an http(s) URL, e.g. https://realmkeeper.example.com")
	}
	return strings.TrimRight(raw, "/"), nil
}

// wants reports whether the hook takes an entry of this kind from this server.
func (h Hook) wants(serverID, kind string) bool {
	return (len(h.Servers) == 0 || slices.Contains(h.Servers, serverID)) &&
		(len(h.Kinds) == 0 || slices.Contains(h.Kinds, kind))
}
