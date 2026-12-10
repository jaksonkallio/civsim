package webhook

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/jaksonkallio/civilization-simulator/web/internal/chronicle"
	"github.com/jaksonkallio/civilization-simulator/web/internal/factions"
	"github.com/jaksonkallio/civilization-simulator/web/internal/paths"
	"github.com/jaksonkallio/civilization-simulator/web/internal/store"
)

// told is an entry with its story, ready to format.
type told struct {
	store.ChronicleRecord
	story chronicle.Story
}

// maxPerMessage is how many entries one message carries: Discord's limit on embeds.
const maxPerMessage = 10

// --- Discord ---------------------------------------------------------------------------------

// The outgoing message, in Discord's webhook format. These types are Discord's wire format and
// stay in this file.
type discordMessage struct {
	Username        string                 `json:"username,omitempty"`
	AllowedMentions discordAllowedMentions `json:"allowed_mentions"`
	Embeds          []discordEmbed         `json:"embeds"`
}

type discordAllowedMentions struct {
	Parse []string `json:"parse"` // empty: nothing in the message can ping anyone
}

type discordEmbed struct {
	Description string         `json:"description"`
	Color       int            `json:"color,omitempty"`
	Timestamp   string         `json:"timestamp"`
	Footer      *discordFooter `json:"footer,omitempty"`
}

type discordFooter struct {
	Text string `json:"text"`
}

// Embed edge colours, matching the site's palette.
const (
	colorDire  = 0x8b2e22 // oxblood
	colorGlory = 0x9a7228 // gold
	colorPlain = 0x6b5a45 // soft ink
)

func discordBody(h Hook, world store.World, base string, entries []told) ([]byte, error) {
	msg := discordMessage{Username: h.Username, AllowedMentions: discordAllowedMentions{Parse: []string{}}}
	for _, e := range entries {
		var b strings.Builder
		if e.story.Emoji != "" {
			b.WriteString(e.story.Emoji + " ")
		}
		for _, p := range e.story.Parts {
			b.WriteString(markdownPart(p, base))
		}
		footer := world.DisplayName()
		if e.story.Note != "" {
			footer = e.story.Note + " · " + footer
		}
		msg.Embeds = append(msg.Embeds, discordEmbed{
			Description: b.String(),
			Color:       embedColor(e),
			Timestamp:   e.At.UTC().Format(time.RFC3339),
			Footer:      &discordFooter{Text: footer},
		})
	}
	return json.Marshal(msg)
}

// markdownPart renders a piece of a sentence for Discord. Names are players' own words, so
// Markdown in them is escaped; a linked part is a Markdown link when the public URL is known,
// otherwise bold.
//
// Discord doesn't honour backslash escapes inside a link's label (it shows them, as in
// "Nyx\_Thorn"), so a label isn't escaped: only its square brackets are swapped for parentheses,
// so a name can't end the label early or smuggle in a link of its own. Markdown left in a label
// can at most style it, since mentions are disabled; and Discord doesn't italicize an underscore
// inside a word, as in most player names.
func markdownPart(p chronicle.Part, base string) string {
	switch {
	case p.Path == "":
		return escapeMarkdown(p.Text)
	case base == "":
		return "**" + escapeMarkdown(p.Text) + "**"
	default:
		return "[" + linkLabel(p.Text) + "](" + linkURL(base, p.Path) + ")"
	}
}

var labelBrackets = strings.NewReplacer("[", "(", "]", ")")

func linkLabel(s string) string { return labelBrackets.Replace(s) }

var markdownEscaper = strings.NewReplacer(
	`\`, `\\`, `*`, `\*`, `_`, `\_`, `~`, `\~`, "`", "\\`", `|`, `\|`, `[`, `\[`, `]`, `\]`, `(`, `\(`, `)`, `\)`,
)

func escapeMarkdown(s string) string { return markdownEscaper.Replace(s) }

// linkURL joins the public URL and a site path. Parentheses would end a Markdown link early, so
// they're percent-encoded (url.PathEscape leaves them alone).
func linkURL(base, path string) string {
	return base + strings.NewReplacer("(", "%28", ")", "%29").Replace(path)
}

// embedColor is the faction's colour for faction entries, otherwise the entry's tone.
func embedColor(e told) int {
	if e.Kind == chronicle.KindFactionFounded || e.Kind == chronicle.KindFactionJoined {
		if c, ok := factions.LookupColor(e.PrimaryColor); ok {
			if v, err := strconv.ParseInt(strings.TrimPrefix(c.Hex, "#"), 16, 32); err == nil {
				return int(v)
			}
		}
	}
	switch e.story.Tone {
	case chronicle.ToneDire:
		return colorDire
	case chronicle.ToneGlory:
		return colorGlory
	default:
		return colorPlain
	}
}

// --- JSON ------------------------------------------------------------------------------------

// The outgoing payload for FormatJSON webhooks: our own wire format, documented in the README.
type jsonPayload struct {
	World   jsonWorld   `json:"world"`
	Entries []jsonEntry `json:"entries"`
}

type jsonWorld struct {
	ID       string `json:"id"`
	ServerID string `json:"server_id"`
	Name     string `json:"name"`
	URL      string `json:"url,omitempty"` // the world's Chronicle page
}

type jsonEntry struct {
	Key         string      `json:"key"` // unique per world and stable: use it to drop duplicates
	Kind        string      `json:"kind"`
	OccurredAt  time.Time   `json:"occurred_at"`
	Text        string      `json:"text"`
	Note        string      `json:"note,omitempty"`
	Icon        string      `json:"icon"` // a game-icons.net icon name
	Emoji       string      `json:"emoji"`
	Player      *jsonPlayer `json:"player,omitempty"`
	OtherPlayer *jsonPlayer `json:"other_player,omitempty"`
	Faction     *jsonGroup  `json:"faction,omitempty"`
	Subject     string      `json:"subject,omitempty"`
	Detail      string      `json:"detail,omitempty"`
	Value       *float64    `json:"value,omitempty"`
}

type jsonPlayer struct {
	UID  string `json:"uid"`
	Name string `json:"name"`
	URL  string `json:"url,omitempty"`
}

type jsonGroup struct {
	UID  int    `json:"uid"`
	Name string `json:"name"`
	URL  string `json:"url,omitempty"`
}

func jsonBody(world store.World, base string, entries []told) ([]byte, error) {
	abs := func(path string) string {
		if base == "" {
			return ""
		}
		return base + path
	}
	p := jsonPayload{World: jsonWorld{ID: world.WorldID, ServerID: world.ServerID, Name: world.DisplayName(), URL: abs(paths.Chronicle(world.WorldID))}}
	player := func(uid, name string) *jsonPlayer {
		if uid == "" {
			return nil
		}
		return &jsonPlayer{UID: uid, Name: name, URL: abs(paths.Player(world.WorldID, name))}
	}
	for _, e := range entries {
		je := jsonEntry{
			Key: e.Key, Kind: e.Kind, OccurredAt: e.At.UTC(), Text: e.story.Text(), Note: e.story.Note,
			Icon: e.story.Icon, Emoji: e.story.Emoji,
			Player: player(e.PlayerUID, e.PlayerName), OtherPlayer: player(e.OtherPlayerUID, e.OtherName),
			Subject: e.Subject, Detail: e.Detail, Value: e.Value,
		}
		if e.GroupUID != nil {
			je.Faction = &jsonGroup{UID: *e.GroupUID, Name: e.GroupName, URL: abs(paths.Faction(world.WorldID, *e.GroupUID))}
		}
		p.Entries = append(p.Entries, je)
	}
	return json.Marshal(p)
}
