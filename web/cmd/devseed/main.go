// Command devseed fills a local stats backend with fake players for frontend development. It
// speaks the mod's wire format to the real ingest endpoint, so the data takes the same path as a
// real game server's.
//
//	go run ./cmd/devseed -world <world_id> -server <server_id>          # ~3 weeks of history
//	go run ./cmd/devseed -world <world_id> -server <server_id> -live    # then keep players online
//
// Pass the world's real server_id: each batch updates worlds.server_id. Fake players' uids start
// with "devseed-"; see web/README.md for removing them. History event ids are derived from the
// seed and the date, so re-running on the same day is a no-op.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math"
	"math/rand/v2"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"syscall"
	"time"

	"github.com/jaksonkallio/civilization-simulator/web/internal/ingest"
)

type faction struct {
	uid   int
	name  string
	style ingest.GroupStyle // as set with /faction in game
}

var (
	// Full heraldry: colours, crest and motto.
	ironPact = faction{1001, "The Iron Pact", ingest.GroupStyle{PrimaryColor: "gules", SecondaryColor: "or", Crest: "swords", Motto: "Steel before silver"}}
	// Colours and motto, no crest: the shield is parted.
	gildedOak = faction{1002, "Order of the Gilded Oak", ingest.GroupStyle{PrimaryColor: "vert", SecondaryColor: "or", Motto: "Rooted, we endure"}}
	saltmarsh = faction{1003, "Saltmarsh Traders", ingest.GroupStyle{PrimaryColor: "azure", SecondaryColor: "argent", Crest: "anchor", Motto: "Every tide, a trade"}}
	// A crest but no colours: shown in the theme's tones.
	ashenWards = faction{1004, "Ashen Vale Wardens", ingest.GroupStyle{Crest: "snowflake"}}
)

type membership struct {
	f     faction
	level string
}

type fakePlayer struct {
	name     string
	activity float64 // chance of playing on a given day
	groups   []membership
}

func (p fakePlayer) uid() string { return "devseed-" + p.name }

// formerGroups are memberships held for the first half of the history, before the player settled
// into their current faction: material for the Fickle accolade.
var formerGroups = map[string][]membership{
	"Perrin_Wade": {{gildedOak, "member"}, {ashenWards, "member"}},
}

var roster = []fakePlayer{
	{"Aldric_Stone", 0.85, []membership{{ironPact, "owner"}}},
	{"Brynja", 0.7, []membership{{ironPact, "op"}}},
	{"Halvard", 0.5, []membership{{ironPact, "member"}}},
	{"Jorund", 0.6, []membership{{ironPact, "member"}, {saltmarsh, "member"}}}, // in two factions
	{"Osric", 0.3, []membership{{ironPact, "member"}}},
	{"Gwendolyn", 0.8, []membership{{gildedOak, "owner"}}},
	{"Leofric", 0.55, []membership{{gildedOak, "op"}}},
	{"Rowena", 0.45, []membership{{gildedOak, "member"}}},
	{"Cedric_of_Vale", 0.35, []membership{{gildedOak, "member"}}},
	{"Maelis", 0.75, []membership{{saltmarsh, "owner"}}},
	{"Perrin_Wade", 0.5, []membership{{saltmarsh, "member"}}},
	{"Fennick", 0.4, []membership{{saltmarsh, "member"}}},
	{"Isolde_Ash", 0.65, []membership{{ashenWards, "owner"}}},
	{"Kestrel", 0.5, []membership{{ashenWards, "member"}}},
	{"Nyx_Thorn", 0.4, nil},
	{"Dagny", 0.25, nil},
	{"Eldra", 0.15, nil},
}

var (
	minedBlocks  = []string{"game:crop-carrot-7", "game:crop-flax-9", "game:crop-turnip-5", "game:rock-granite", "game:rock-andesite", "game:soil-medium-normal", "game:log-grown-oak-ud", "game:gravel-granite", "game:ore-poor-nativecopper-granite", "game:tallgrass-tall-free", "game:clay-blue-none"}
	placedBlocks = []string{"game:planks-oak-ud", "game:cobblestone-granite", "game:soil-medium-none", "game:torch-basic-lit-up", "game:claybricks-fire", "game:chest-east"}
	creatures    = []string{"game:chicken-rooster", "game:hare-male-ashgrey", "game:wolf-male", "game:drifter-normal", "game:fox-red-adult-female", "game:pig-wild-male", "game:bear-brown-male"}
)

type config struct {
	url, world, server, apiKey string
	days                       int
	seed                       uint64
	live                       bool
	online                     int
}

func main() {
	var cfg config
	flag.StringVar(&cfg.url, "url", "http://127.0.0.1:8080/api/v1/events", "ingest endpoint")
	flag.StringVar(&cfg.world, "world", "", "world_id to seed into (required)")
	flag.StringVar(&cfg.server, "server", "", "that world's server_id (required; batches update it)")
	flag.StringVar(&cfg.apiKey, "api-key", os.Getenv("CIVSIM_API_KEY"), "bearer token, if the backend requires one")
	flag.IntVar(&cfg.days, "days", 21, "days of history to generate")
	flag.Uint64Var(&cfg.seed, "seed", 1, "random seed")
	flag.BoolVar(&cfg.live, "live", false, "after the history, keep some players online until interrupted")
	flag.IntVar(&cfg.online, "online", 6, "players online at a time in -live mode")
	flag.Parse()
	if cfg.world == "" || cfg.server == "" {
		flag.Usage()
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c := &client{cfg: cfg, http: &http.Client{Timeout: 30 * time.Second}}

	events := history(cfg, time.Now().UTC())
	log.Printf("posting %d history events for %d players", len(events), len(roster))
	if err := c.postAll(ctx, events); err != nil {
		log.Fatal(err)
	}
	if cfg.live {
		if err := runLive(ctx, c, cfg); err != nil {
			log.Fatal(err)
		}
	}
}

// --- History ---------------------------------------------------------------------------------

type gen struct {
	rng    *rand.Rand
	prefix string
	n      int
	out    []ingest.Event
}

func (g *gen) emit(typ string, at time.Time, p *fakePlayer, pos *ingest.Position, data any) {
	g.n++
	raw, _ := json.Marshal(data)
	e := ingest.Event{ID: fmt.Sprintf("%s-%07d", g.prefix, g.n), Type: typ, OccurredAt: at, Data: raw}
	if pos != nil {
		// Copy: callers move one Position through a session, and events are marshalled later.
		p := *pos
		e.Position = &p
	}
	if p != nil {
		e.Player = &ingest.Player{UID: p.uid(), Name: p.name}
	}
	g.out = append(g.out, e)
}

func history(cfg config, now time.Time) []ingest.Event {
	today := now.Truncate(24 * time.Hour)
	g := &gen{
		rng:    rand.New(rand.NewPCG(cfg.seed, uint64(today.Unix()))),
		prefix: fmt.Sprintf("devseed-%d-%s", cfg.seed, today.Format("20060102")),
	}
	cutoff := now.Add(-2 * time.Minute) // leave "now" to live mode
	for day := cfg.days; day >= 0; day-- {
		start := today.AddDate(0, 0, -day)
		for i := range roster {
			p := &roster[i]
			if g.rng.Float64() > p.activity {
				continue
			}
			sessions := 1
			if g.rng.Float64() < 0.3 {
				sessions = 2
			}
			for s := 0; s < sessions; s++ {
				from := start.Add(time.Duration(g.rng.IntN(24*60)) * time.Minute)
				length := time.Duration(20+g.rng.IntN(160)) * time.Minute
				if from.Add(length).After(cutoff) {
					continue
				}
				groups := p.groups
				if former, ok := formerGroups[p.name]; ok && day > cfg.days/2 {
					groups = former
				}
				g.session(p, groups, from, length)
			}
		}
	}
	sort.SliceStable(g.out, func(i, j int) bool { return g.out[i].OccurredAt.Before(g.out[j].OccurredAt) })
	return g.out
}

// session plays one sitting: a join, a snapshot per minute, activity, maybe a death, a leave.
func (g *gen) session(p *fakePlayer, groups []membership, from time.Time, length time.Duration) {
	pos := &ingest.Position{X: 512000 + float64(g.rng.IntN(4000)-2000), Y: 110, Z: 512000 + float64(g.rng.IntN(4000)-2000)}
	g.emit(ingest.TypePlayerJoin, from, p, pos, ingest.PlayerJoinData{Role: "suplayer"})
	v := vitals{health: 15, saturation: 1200 + float64(g.rng.IntN(300))}
	// Some sittings are spent underground or up in the mountains, heading towards a target height
	// (for Delver and Mountaineer).
	targetY := 110.0
	if g.rng.Float64() < 0.3 {
		targetY = float64(8 + g.rng.IntN(90))
	} else if g.rng.Float64() < 0.2 {
		targetY = float64(140 + g.rng.IntN(100))
	}
	for m := time.Duration(0); m < length; m += time.Minute {
		at := from.Add(m + time.Duration(g.rng.IntN(50))*time.Second)
		v.step(g.rng)
		pos.X += float64(g.rng.IntN(21) - 10)
		pos.Z += float64(g.rng.IntN(21) - 10)
		switch {
		case pos.Y > targetY:
			pos.Y = math.Max(targetY, pos.Y-float64(1+g.rng.IntN(6)))
		case pos.Y < targetY:
			pos.Y = math.Min(targetY, pos.Y+float64(1+g.rng.IntN(6)))
		}
		g.emit(ingest.TypePlayerSnapshot, at, p, pos, snapshotData(groups, v))
		for k := g.rng.IntN(6); k > 0; k-- {
			g.emit(ingest.TypeBlockBroken, at.Add(time.Duration(k)*time.Second), p, pos, ingest.BlockBrokenData{BlockCode: pick(g.rng, minedBlocks)})
		}
		for k := g.rng.IntN(4); k > 0; k-- {
			g.emit(ingest.TypeBlockPlaced, at.Add(time.Duration(10+k)*time.Second), p, pos, ingest.BlockPlacedData{BlockCode: pick(g.rng, placedBlocks)})
		}
		if g.rng.Float64() < 0.04 {
			g.emit(ingest.TypeCreatureKilled, at.Add(20*time.Second), p, pos, ingest.CreatureKilledData{EntityCode: pick(g.rng, creatures), DamageSource: "Player", DamageType: "SlashingAttack"})
		}
		if g.rng.Float64() < 0.03 {
			g.emit(ingest.TypeChatMessage, at.Add(25*time.Second), p, pos, ingest.ChatMessageData{Length: 5 + g.rng.IntN(60)})
		}
		if g.rng.Float64() < 0.004 {
			g.emit(ingest.TypePlayerDeath, at.Add(30*time.Second), p, pos, g.death(p))
			g.emit(ingest.TypePlayerRespawn, at.Add(40*time.Second), p, pos, nil)
			v.health = 15
		}
	}
	end := from.Add(length)
	g.emit(ingest.TypePlayerLeave, end, p, pos, ingest.PlayerLeaveData{Reason: "disconnect", SessionSeconds: ptr(length.Seconds())})
}

func (g *gen) death(p *fakePlayer) ingest.PlayerDeathData {
	switch r := g.rng.Float64(); {
	case r < 0.25:
		// PvP: slain by someone from another faction (or anyone, for wanderers).
		for range 10 {
			k := &roster[g.rng.IntN(len(roster))]
			if k.name != p.name && !sharesFaction(*k, *p) {
				return ingest.PlayerDeathData{DamageSource: "Player", DamageType: "PiercingAttack", PvP: true,
					KillerEntityCode: "game:player", KillerPlayer: &ingest.Player{UID: k.uid(), Name: k.name}}
			}
		}
		fallthrough
	case r < 0.75:
		return ingest.PlayerDeathData{DamageSource: "Entity", DamageType: "SlashingAttack", KillerEntityCode: pick(g.rng, creatures[2:])}
	default:
		return ingest.PlayerDeathData{DamageSource: "Fall", DamageType: "Gravity"}
	}
}

func sharesFaction(a, b fakePlayer) bool {
	for _, x := range a.groups {
		for _, y := range b.groups {
			if x.f.uid == y.f.uid {
				return true
			}
		}
	}
	return false
}

type vitals struct{ health, saturation float64 }

// step drifts health and satiety the way play does: knocks and recovery, hunger and meals.
func (v *vitals) step(rng *rand.Rand) {
	if rng.Float64() < 0.15 {
		v.health -= 1 + rng.Float64()*5
	} else {
		v.health += 0.5
	}
	v.health = math.Max(1, math.Min(15, v.health))
	v.saturation -= 8 + rng.Float64()*12
	if v.saturation < 400 || rng.Float64() < 0.03 {
		v.saturation += 400 + rng.Float64()*500
	}
	v.saturation = math.Max(0, math.Min(1500, v.saturation))
}

func snapshotData(memberships []membership, v vitals) ingest.PlayerSnapshotData {
	groups := []ingest.SnapshotGroup{}
	for _, m := range memberships {
		s := m.f.style
		groups = append(groups, ingest.SnapshotGroup{UID: m.f.uid, Name: m.f.name, Level: m.level,
			PrimaryColor: s.PrimaryColor, SecondaryColor: s.SecondaryColor, Crest: s.Crest, Motto: s.Motto})
	}
	return ingest.PlayerSnapshotData{
		GameMode: "Survival", Health: ptr(math.Round(v.health*10) / 10), MaxHealth: ptr(15.0),
		Saturation: ptr(math.Round(v.saturation)), Groups: &groups,
	}
}

// --- Live --------------------------------------------------------------------------------------

// runLive keeps cfg.online players connected, sending snapshots every 5s like the mod. Every so
// often one logs off and another logs on. On interrupt everyone leaves cleanly.
func runLive(ctx context.Context, c *client, cfg config) error {
	g := &gen{rng: rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), 7)), prefix: fmt.Sprintf("devseed-live-%d", time.Now().UnixNano())}
	type onlinePlayer struct {
		p      *fakePlayer
		v      vitals
		pos    ingest.Position
		joined time.Time
		// heading (radians) drifts a little each tick, so players walk in curves the map can trail.
		heading float64
	}
	online := map[string]*onlinePlayer{}
	join := func(now time.Time) {
		for range 50 {
			p := &roster[g.rng.IntN(len(roster))]
			if _, ok := online[p.name]; ok {
				continue
			}
			op := &onlinePlayer{p: p, v: vitals{health: 15, saturation: 1300}, joined: now, heading: g.rng.Float64() * 2 * math.Pi,
				pos: ingest.Position{X: 512000 + float64(g.rng.IntN(2000)), Y: 110, Z: 512000 + float64(g.rng.IntN(2000))}}
			online[p.name] = op
			g.emit(ingest.TypePlayerJoin, now, p, &op.pos, ingest.PlayerJoinData{Role: "suplayer"})
			log.Printf("%s joins", p.name)
			return
		}
	}
	leave := func(op *onlinePlayer, now time.Time) {
		g.emit(ingest.TypePlayerLeave, now, op.p, &op.pos, ingest.PlayerLeaveData{Reason: "disconnect", SessionSeconds: ptr(now.Sub(op.joined).Seconds())})
		delete(online, op.p.name)
		log.Printf("%s leaves", op.p.name)
	}

	now := time.Now().UTC()
	for len(online) < cfg.online && len(online) < len(roster) {
		join(now)
	}
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	log.Printf("live: %d players online; ctrl-c to stop", len(online))
	for {
		if err := c.post(ctx, g.out); err != nil {
			log.Printf("post failed (will keep going): %v", err)
		}
		g.out = nil
		select {
		case <-ctx.Done():
			now := time.Now().UTC()
			for _, op := range online {
				leave(op, now)
			}
			return c.post(context.Background(), g.out)
		case <-tick.C:
		}
		now := time.Now().UTC()
		for _, op := range online {
			op.v.step(g.rng)
			// Walk 10-25 blocks along a slowly turning heading; now and then stand still.
			op.heading += (g.rng.Float64() - 0.5) * 0.8
			if g.rng.Float64() > 0.1 {
				step := 10 + g.rng.Float64()*15
				op.pos.X += math.Round(step * math.Cos(op.heading))
				op.pos.Z += math.Round(step * math.Sin(op.heading))
			}
			g.emit(ingest.TypePlayerSnapshot, now, op.p, &op.pos, snapshotData(op.p.groups, op.v))
			if g.rng.Float64() < 0.5 {
				g.emit(ingest.TypeBlockBroken, now, op.p, &op.pos, ingest.BlockBrokenData{BlockCode: pick(g.rng, minedBlocks)})
			}
		}
		// About once a minute, someone logs off and someone else logs on.
		if g.rng.Float64() < 1.0/12 {
			for _, op := range online {
				leave(op, now)
				break
			}
			join(now)
		}
	}
}

// --- HTTP ------------------------------------------------------------------------------------

type client struct {
	cfg  config
	http *http.Client
}

func (c *client) postAll(ctx context.Context, events []ingest.Event) error {
	const batchSize = 500
	for i := 0; i < len(events); i += batchSize {
		if err := c.post(ctx, events[i:min(i+batchSize, len(events))]); err != nil {
			return err
		}
	}
	return nil
}

func (c *client) post(ctx context.Context, events []ingest.Event) error {
	if len(events) == 0 {
		return nil
	}
	body, err := json.Marshal(ingest.Batch{
		SchemaVersion: ingest.SchemaVersion, ServerID: c.cfg.server, WorldID: c.cfg.world,
		ModVersion: "devseed", SentAt: time.Now().UTC(), Events: events,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.cfg.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.cfg.apiKey)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("POST %s: %s", c.cfg.url, resp.Status)
	}
	return nil
}

func pick[T any](rng *rand.Rand, xs []T) T { return xs[rng.IntN(len(xs))] }

func ptr[T any](v T) *T { return &v }
