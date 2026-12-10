package site

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"hash/fnv"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/jaksonkallio/civilization-simulator/web/internal/accolades"
	"github.com/jaksonkallio/civilization-simulator/web/internal/chronicle"
	"github.com/jaksonkallio/civilization-simulator/web/internal/live"
	"github.com/jaksonkallio/civilization-simulator/web/internal/store"
)

// chroniclePageSize is how many entries one page of the Chronicle shows.
const chroniclePageSize = 60

func chronicleURL(worldID string) string { return "/worlds/" + url.PathEscape(worldID) + "/chronicle" }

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
	world, worlds, err := s.loadWorld(ctx, c.Param("worldID"))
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
			Title: "Chronicle of " + world.DisplayName(), World: &world, Worlds: worlds, Section: "chronicle",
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
	return s.stream(c, world.WorldID, func(ch live.Change) bool { return ch.Chronicle }, func(ctx context.Context) (string, error) {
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

// chronicleEntry tells one entry. ok is false for an entry this version of the site can't tell
// (an accolade that no longer exists), which is left out.
func (s *Site) chronicleEntry(world store.World, r store.ChronicleRecord) (chronicleEntry, bool) {
	sum := sha256.Sum256([]byte(r.Key))
	e := chronicleEntry{
		ID:    "ch-" + hex.EncodeToString(sum[:6]),
		Time:  r.At.In(s.loc).Format("15:04"),
		Stamp: r.At.In(s.loc).Format("Monday, January 2, 2006 at 15:04"),
	}
	parts := map[string]prosePart{
		"P": s.playerPart(world, r.PlayerName),
		"O": s.playerPart(world, r.OtherName),
	}
	var variants []string

	switch r.Kind {
	case chronicle.KindWorldBegun:
		e.Icon, e.Tone = "quill-ink", "glory"
		parts["W"] = prosePart{Text: world.DisplayName()}
		variants = []string{"Here begins the Chronicle of {W}."}

	case chronicle.KindArrived:
		e.Icon = "footprint"
		variants = []string{
			"{P} arrived in the realm.",
			"{P} set foot in the realm for the first time.",
			"A stranger named {P} wandered into the realm.",
		}

	case chronicle.KindDied:
		e.Tone = "dire"
		e.Icon, variants = deathProse(r)
		parts["C"] = prosePart{Text: creatureName(r.Subject)}
		parts["S"] = prosePart{Text: strings.ToLower(r.Subject)}

	case chronicle.KindSlain:
		e.Icon, e.Tone = "bloody-sword", "dire"
		variants = []string{
			"{O} slew {P}.",
			"{P} fell by the hand of {O}.",
			"{O} struck down {P}.",
		}

	case chronicle.KindFactionFounded, chronicle.KindFactionJoined:
		h := resolveHeraldry(store.GroupMember{PrimaryColor: r.PrimaryColor, SecondaryColor: r.SecondaryColor, Crest: r.Crest})
		f := prosePart{Text: r.GroupName, URL: worldURL(world.WorldID)}
		if r.GroupUID != nil {
			f.URL += "#" + factionAnchor(*r.GroupUID)
		}
		if f.Text == "" {
			f = prosePart{Text: "a faction"}
		}
		if h.HasShield() {
			f.Shield = &h
		}
		parts["F"] = f
		e.Style = h.Style()
		if r.Kind == chronicle.KindFactionFounded {
			e.Icon = "flying-flag"
			variants = []string{"{P} founded {F}.", "{P} raised the banner of {F}."}
		} else {
			e.Icon = "shaking-hands"
			variants = []string{"{P} joined {F}.", "{P} swore fealty to {F}.", "{P} took up the banner of {F}."}
		}

	case chronicle.KindAccoladeClaimed:
		def, ok := accolades.ByKey(r.Subject)
		if !ok {
			return e, false
		}
		e.Icon, e.Tone = def.Icon, "glory"
		parts["T"] = prosePart{Text: def.Title, URL: "/worlds/" + url.PathEscape(world.WorldID) + "/accolades"}
		if r.OtherName != "" {
			variants = []string{"{P} took the title of {T} from {O}.", "{P} wrested the title of {T} from {O}."}
		} else {
			variants = []string{"{P} became the realm's first {T}.", "{P} was named the first {T} of the realm."}
		}
		if r.Value != nil {
			e.Note = def.Description + ": " + formatAccoladeValue(def, *r.Value, world)
		}

	case chronicle.KindMilestone:
		if r.Value == nil {
			return e, false
		}
		e.Tone = "glory"
		parts["N"] = prosePart{Text: formatCount(int64(*r.Value))}
		switch r.Subject {
		case store.MilestoneHours:
			e.Icon = "sands-of-time"
			variants = []string{"{P} has spent {N} hours in the realm.", "{P} passed {N} hours in the realm."}
		case store.MilestoneBlocksPlaced:
			e.Icon = "stone-block"
			variants = []string{"{P} has laid {N} blocks.", "{P} placed their {N}th block."}
		default:
			return e, false
		}

	default:
		return e, false
	}

	e.Parts = expandProse(pickVariant(variants, r.Key), parts)
	return e, true
}

// deathProse picks the icon and phrasings for a death that wasn't at another player's hands.
func deathProse(r store.ChronicleRecord) (icon string, variants []string) {
	switch r.Detail {
	case chronicle.DeathCreature:
		return "skull-crack", []string{"{P} was slain by {C}.", "{P} fell to {C}.", "{P} was felled by {C}."}
	case chronicle.DeathFall:
		return "broken-bone", []string{"{P} fell to their death.", "{P} misjudged a long drop.", "{P} learned that the ground is unforgiving."}
	case chronicle.DeathDrown:
		return "drowning", []string{"{P} drowned.", "{P} was claimed by the waters."}
	case chronicle.DeathFire:
		return "fire-ring", []string{"{P} burned to death.", "{P} perished in flames."}
	case chronicle.DeathHunger:
		return "ribcage", []string{"{P} starved to death.", "{P} wasted away from hunger."}
	case chronicle.DeathPoison:
		return "poison-bottle", []string{"{P} succumbed to poison.", "{P} was poisoned."}
	case chronicle.DeathOwnHand:
		return "tombstone", []string{"{P} gave up the ghost.", "{P} sought a swift end."}
	}
	if r.Subject != "" {
		return "tombstone", []string{"{P} perished ({S})."}
	}
	return "tombstone", []string{"{P} perished.", "{P} met their end."}
}

// pickVariant chooses a phrasing by the entry's key, so an entry reads the same on every render
// while the Chronicle as a whole doesn't repeat itself.
func pickVariant(variants []string, key string) string {
	h := fnv.New32a()
	h.Write([]byte(key))
	return variants[h.Sum32()%uint32(len(variants))]
}

// expandProse fills a phrasing's {X} placeholders with parts.
func expandProse(tpl string, parts map[string]prosePart) []prosePart {
	var out []prosePart
	for tpl != "" {
		open := strings.IndexByte(tpl, '{')
		if open < 0 {
			out = append(out, prosePart{Text: tpl})
			break
		}
		end := strings.IndexByte(tpl[open:], '}')
		if end < 0 {
			out = append(out, prosePart{Text: tpl})
			break
		}
		if open > 0 {
			out = append(out, prosePart{Text: tpl[:open]})
		}
		out = append(out, parts[tpl[open+1:open+end]])
		tpl = tpl[open+end+1:]
	}
	return out
}

func (s *Site) playerPart(world store.World, name string) prosePart {
	if name == "" {
		return prosePart{Text: "someone"}
	}
	return prosePart{Text: name, URL: playerURL(world.WorldID, name)}
}

// creatureName turns a creature code into a phrase: "game:drifter-normal" is "a drifter",
// "game:eidolon-immobile" "an eidolon". The variant suffixes (sex, age, colour) are dropped.
func creatureName(code string) string {
	if _, rest, ok := strings.Cut(code, ":"); ok {
		code = rest
	}
	name, _, _ := strings.Cut(code, "-")
	if name == "" {
		return "something"
	}
	if strings.ContainsRune("aeiou", rune(name[0])) {
		return "an " + name
	}
	return "a " + name
}

// factionAnchor is a faction's element id on the players page.
func factionAnchor(groupUID int) string { return "faction-" + strconv.Itoa(groupUID) }
