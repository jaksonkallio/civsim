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
	"strings"
	"syscall"
	"time"

	"github.com/jaksonkallio/realmkeeper/web/internal/ingest"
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
	gildedOak  = faction{1002, "Order of the Gilded Oak", ingest.GroupStyle{PrimaryColor: "vert", SecondaryColor: "or", Motto: "Rooted, we endure"}}
	saltmarsh  = faction{1003, "Saltmarsh Traders", ingest.GroupStyle{PrimaryColor: "azure", SecondaryColor: "argent", Crest: "anchor", Motto: "Every tide, a trade"}}
	ashenWards = faction{1004, "Ashen Vale Wardens", ingest.GroupStyle{PrimaryColor: "slate", SecondaryColor: "argent", Crest: "snowflake", Motto: "We hold the cold"}}
)

type membership struct {
	f     faction
	level string
}

type fakePlayer struct {
	name     string
	activity float64 // chance of playing on a given day
	groups   []membership
	// knack is what they spend their time on, so titles spread across the realm as on a real server:
	// "build", "mine", "farm", "hunt", "slay" (monsters), "fight" (other players), "travel", "climb",
	// "delve" or "chat". Empty: a bit of everything.
	knack string
}

func (p fakePlayer) uid() string { return "devseed-" + p.name }

// formerGroups are memberships held for the first half of the history, before the player settled
// into their current faction: material for the Fickle accolade.
var formerGroups = map[string][]membership{
	"Perrin_Wade": {{gildedOak, "member"}, {ashenWards, "member"}},
}

var roster = []fakePlayer{
	{"Aldric_Stone", 0.85, []membership{{ironPact, "owner"}}, "build"},
	{"Brynja", 0.7, []membership{{ironPact, "op"}}, "climb"},
	{"Halvard", 0.5, []membership{{ironPact, "member"}}, "mine"},
	{"Jorund", 0.6, []membership{{ironPact, "member"}, {saltmarsh, "member"}}, "chat"}, // in two factions
	{"Osric", 0.3, []membership{{ironPact, "member"}}, ""},
	{"Gwendolyn", 0.8, []membership{{gildedOak, "owner"}}, ""},
	{"Leofric", 0.55, []membership{{gildedOak, "op"}}, "slay"},
	{"Rowena", 0.45, []membership{{gildedOak, "member"}}, "farm"},
	{"Cedric_of_Vale", 0.35, []membership{{gildedOak, "member"}}, "delve"},
	{"Maelis", 0.75, []membership{{saltmarsh, "owner"}}, "hunt"},
	{"Perrin_Wade", 0.5, []membership{{saltmarsh, "member"}}, ""},
	{"Fennick", 0.4, []membership{{saltmarsh, "member"}}, "fight"},
	{"Isolde_Ash", 0.65, []membership{{ashenWards, "owner"}}, ""},
	{"Kestrel", 0.5, []membership{{ashenWards, "member"}}, "travel"},
	{"Nyx_Thorn", 0.4, nil, "fight"},
	{"Dagny", 0.25, nil, ""},
	{"Eldra", 0.15, nil, ""},
}

var (
	minedBlocks  = []string{"game:crop-carrot-7", "game:crop-flax-9", "game:crop-turnip-5", "game:rock-granite", "game:rock-andesite", "game:soil-medium-normal", "game:log-grown-oak-ud", "game:gravel-granite", "game:ore-poor-nativecopper-granite", "game:tallgrass-tall-free", "game:clay-blue-none"}
	placedBlocks = []string{"game:planks-oak-ud", "game:cobblestone-granite", "game:soil-medium-none", "game:torch-basic-lit-up", "game:claybricks-fire", "game:chest-east"}
	creatures    = []string{"game:chicken-rooster", "game:hare-male-ashgrey", "game:wolf-male", "game:drifter-normal", "game:fox-red-adult-female", "game:pig-wild-male", "game:bear-brown-male"}
	// For players with a knack for them.
	crops    = []string{"game:crop-carrot-7", "game:crop-flax-9", "game:crop-turnip-5", "game:crop-spelt-9", "game:crop-cabbage-7"}
	ores     = []string{"game:ore-poor-nativecopper-granite", "game:ore-medium-cassiterite-andesite", "game:ore-rich-nativecopper-granite", "game:ore-poor-limonite-granite", "game:rock-granite"}
	animals  = []string{"game:hare-male-ashgrey", "game:fox-red-adult-female", "game:pig-wild-male", "game:deer-male-adult", "game:chicken-rooster"}
	monsters = []string{"game:drifter-normal", "game:drifter-deep", "game:locust-bronze"}
)

// spawn is the world's default spawn, which the in-game HUD (and the site) measures from.
var spawn = ingest.Position{X: 512000, Y: 110, Z: 512000}

// homes are where each faction has settled, relative to spawn: players spend their time near their
// faction's, so the map shows territories rather than a scatter.
var homes = map[int][2]float64{
	ironPact.uid:   {-900, -600},
	gildedOak.uid:  {750, -800},
	saltmarsh.uid:  {-350, 950},
	ashenWards.uid: {1200, 450},
}

// home is where a player tends to be: their first faction's home, or somewhere of their own for a
// wanderer.
func home(rng *rand.Rand, p *fakePlayer) ingest.Position {
	h := [2]float64{float64(rng.IntN(2400) - 1200), float64(rng.IntN(2400) - 1200)}
	if len(p.groups) > 0 {
		h = homes[p.groups[0].f.uid]
	}
	return ingest.Position{X: spawn.X + h[0] + float64(rng.IntN(700)-350), Y: spawn.Y, Z: spawn.Z + h[1] + float64(rng.IntN(700)-350)}
}

// schedule is the sessions the realm keeps (with -realm): weekday evenings, and all day on Fridays
// and Saturdays, in the realm's time zone.
var schedule = []struct {
	days     []time.Weekday
	hour     int
	duration time.Duration
}{
	{[]time.Weekday{time.Monday, time.Wednesday}, 19, 4 * time.Hour},
	{[]time.Weekday{time.Friday, time.Saturday}, 8, 14 * time.Hour},
}

type window struct{ start, end time.Time }

// windows lists the sessions overlapping [from, to), earliest first.
func windows(loc *time.Location, from, to time.Time) []window {
	var out []window
	for d := from.In(loc).AddDate(0, 0, -1); d.Before(to); d = d.AddDate(0, 0, 1) {
		for _, s := range schedule {
			for _, wd := range s.days {
				if d.Weekday() != wd {
					continue
				}
				start := time.Date(d.Year(), d.Month(), d.Day(), s.hour, 0, 0, 0, loc)
				if end := start.Add(s.duration); end.After(from) && start.Before(to) {
					out = append(out, window{start.UTC(), end.UTC()})
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].start.Before(out[j].start) })
	return out
}

type config struct {
	url, world, server, apiKey string
	days, ago                  int
	seed                       uint64
	live                       bool
	online                     int
	players                    []string // in -live mode, exactly these stay online
	worldName, realm           string
	loc                        *time.Location
}

func main() {
	var cfg config
	var tz string
	flag.StringVar(&cfg.url, "url", "http://127.0.0.1:8080/api/v1/events", "ingest endpoint")
	flag.StringVar(&cfg.world, "world", "", "world_id to seed into (required)")
	flag.StringVar(&cfg.server, "server", "", "that world's server_id (required; batches update it)")
	flag.StringVar(&cfg.apiKey, "api-key", os.Getenv("REALMKEEPER_API_KEY"), "bearer token, if the backend requires one")
	flag.IntVar(&cfg.days, "days", 21, "days of history to generate")
	flag.IntVar(&cfg.ago, "ago", 0, "end the history this many days ago, for a realm that's over")
	flag.Uint64Var(&cfg.seed, "seed", 1, "random seed")
	flag.BoolVar(&cfg.live, "live", false, "after the history, keep some players online until interrupted")
	flag.IntVar(&cfg.online, "online", 6, "players online at a time in -live mode")
	var players string
	flag.StringVar(&players, "players", "", "in -live mode, keep exactly these players online (comma-separated), instead of a changing few")
	flag.StringVar(&cfg.worldName, "world-name", "", "send a server_start naming the world, with its spawn")
	flag.StringVar(&cfg.realm, "realm", "", "report a schedule for a realm of this name, and play only during its sessions")
	flag.StringVar(&tz, "tz", "UTC", "the realm's time zone, for its schedule")
	flag.Parse()
	if cfg.world == "" || cfg.server == "" {
		flag.Usage()
		os.Exit(2)
	}
	if players != "" {
		cfg.players = strings.Split(players, ",")
	}
	var err error
	if cfg.loc, err = time.LoadLocation(tz); err != nil {
		log.Fatal(err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c := &client{cfg: cfg, http: &http.Client{Timeout: 30 * time.Second}}

	events := history(cfg, time.Now().UTC().AddDate(0, 0, -cfg.ago))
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
	begin := today.AddDate(0, 0, -cfg.days)
	if cfg.worldName != "" {
		g.emit(ingest.TypeServerStart, begin, nil, nil, ingest.ServerStartData{
			GameVersion: "1.22.7", WorldName: cfg.worldName, DefaultSpawn: &spawn,
		})
	}
	arrived := map[string]bool{}
	play := func(p *fakePlayer, from time.Time, length time.Duration) {
		if from.Add(length).After(cutoff) {
			return
		}
		groups := p.groups
		if former, ok := formerGroups[p.name]; ok && from.Before(begin.Add(now.Sub(begin)/2)) {
			groups = former
		}
		if !arrived[p.name] {
			arrived[p.name] = true
			g.emit(ingest.TypePlayerFirstJoin, from.Add(-time.Second), p, nil, nil)
		}
		g.session(p, groups, from, length)
	}

	if cfg.realm != "" {
		// Everyone plays during sessions: some for most of one, some for a stretch of it.
		for _, w := range windows(cfg.loc, begin, now) {
			span := w.end.Sub(w.start)
			for i := range roster {
				p := &roster[i]
				if g.rng.Float64() > p.activity {
					continue
				}
				from := w.start.Add(time.Duration(g.rng.Int64N(int64(span / 2))))
				length := time.Duration(40+g.rng.IntN(int(w.end.Sub(from).Minutes())-30)) * time.Minute
				play(p, from, length)
			}
		}
		g.realmSchedule(cfg, begin, now)
	} else {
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
					play(p, start.Add(time.Duration(g.rng.IntN(24*60))*time.Minute), time.Duration(20+g.rng.IntN(160))*time.Minute)
				}
			}
		}
	}
	sort.SliceStable(g.out, func(i, j int) bool { return g.out[i].OccurredAt.Before(g.out[j].OccurredAt) })
	return g.out
}

// realmSchedule reports the schedule as the mod would: the realm's name, its time zone and bounds,
// and its sessions, here the past ones too, so the Sessions page has a history.
func (g *gen) realmSchedule(cfg config, begin, now time.Time) {
	d := ingest.RealmScheduleData{
		Realm: cfg.realm, Enforced: true, TimeZone: cfg.loc.String(), StartsAt: &begin,
		Schedules: []ingest.ScheduleEntryData{
			{DaysOfWeek: []string{"MON", "WED"}, DaysOfMonth: []int{}, At: "19:00", DurationMinutes: 240, Description: "Mondays and Wednesdays at 7:00 PM"},
			{DaysOfWeek: []string{"FRI", "SAT"}, DaysOfMonth: []int{}, At: "08:00", DurationMinutes: 840, Description: "Fridays and Saturdays at 8:00 AM"},
		},
	}
	for _, w := range windows(cfg.loc, begin, now.AddDate(0, 0, 42)) {
		d.Sessions = append(d.Sessions, ingest.SessionData{StartsAt: &w.start, EndsAt: &w.end})
	}
	g.emit(ingest.TypeRealmSchedule, now.Add(-time.Minute), nil, nil, d)
}

// session plays one sitting: a join, a snapshot per minute, activity, maybe a death, a leave.
func (g *gen) session(p *fakePlayer, groups []membership, from time.Time, length time.Duration) {
	h := home(g.rng, p)
	pos := &h
	g.emit(ingest.TypePlayerJoin, from, p, pos, ingest.PlayerJoinData{Role: "suplayer"})
	v := vitals{health: 15, saturation: 1200 + float64(g.rng.IntN(300))}
	// Some sittings are spent underground or up in the mountains, heading towards a target height
	// (for Delver and Mountaineer).
	targetY := 110.0
	switch {
	case p.knack == "delve" && g.rng.Float64() < 0.7:
		targetY = float64(4 + g.rng.IntN(20))
	case p.knack == "climb" && g.rng.Float64() < 0.7:
		targetY = float64(200 + g.rng.IntN(60))
	case p.knack == "mine" && g.rng.Float64() < 0.6:
		targetY = float64(25 + g.rng.IntN(50))
	case g.rng.Float64() < 0.3:
		targetY = float64(8 + g.rng.IntN(90))
	case g.rng.Float64() < 0.2:
		targetY = float64(140 + g.rng.IntN(100))
	}
	// Travellers range far; everyone else keeps nearer home.
	stride := 10
	if p.knack == "travel" {
		stride = 45
	}
	for m := time.Duration(0); m < length; m += time.Minute {
		at := from.Add(m + time.Duration(g.rng.IntN(50))*time.Second)
		v.step(g.rng)
		pos.X += float64(g.rng.IntN(2*stride+1) - stride)
		pos.Z += float64(g.rng.IntN(2*stride+1) - stride)
		switch {
		case pos.Y > targetY:
			pos.Y = math.Max(targetY, pos.Y-float64(1+g.rng.IntN(6)))
		case pos.Y < targetY:
			pos.Y = math.Min(targetY, pos.Y+float64(1+g.rng.IntN(6)))
		}
		g.emit(ingest.TypePlayerSnapshot, at, p, pos, snapshotData(groups, v))
		for k := g.rng.IntN(6); k > 0; k-- {
			block := pick(g.rng, minedBlocks)
			switch {
			case p.knack == "mine" && g.rng.Float64() < 0.6:
				block = pick(g.rng, ores)
			case p.knack == "farm" && g.rng.Float64() < 0.7:
				block = pick(g.rng, crops)
			}
			g.emit(ingest.TypeBlockBroken, at.Add(time.Duration(k)*time.Second), p, pos, ingest.BlockBrokenData{BlockCode: block})
		}
		placed := g.rng.IntN(4)
		if p.knack == "build" {
			placed = 3 + g.rng.IntN(8)
		}
		for k := placed; k > 0; k-- {
			g.emit(ingest.TypeBlockPlaced, at.Add(time.Duration(10+k)*time.Second), p, pos, ingest.BlockPlacedData{BlockCode: pick(g.rng, placedBlocks)})
		}
		var prey string
		switch {
		case p.knack == "hunt" && g.rng.Float64() < 0.15:
			prey = pick(g.rng, animals)
		case p.knack == "slay" && g.rng.Float64() < 0.12:
			prey = pick(g.rng, monsters)
		case g.rng.Float64() < 0.04:
			prey = pick(g.rng, creatures)
		}
		if prey != "" {
			g.emit(ingest.TypeCreatureKilled, at.Add(20*time.Second), p, pos, ingest.CreatureKilledData{EntityCode: prey, DamageSource: "Player", DamageType: "SlashingAttack"})
		}
		chat := 0.03
		if p.knack == "chat" {
			chat = 0.15
		}
		if g.rng.Float64() < chat {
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
			// Fighters do most of the killing.
			if k.knack != "fight" && g.rng.Float64() < 0.6 {
				continue
			}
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
		home   ingest.Position // where they started; they wander, but come back
		// heading (radians) drifts a little each tick, so players walk in curves the map can trail.
		heading float64
	}
	online := map[string]*onlinePlayer{}
	join := func(now time.Time) {
		for range 50 {
			p := &roster[g.rng.IntN(len(roster))]
			if len(cfg.players) > 0 {
				p = byName(cfg.players[g.rng.IntN(len(cfg.players))])
			}
			if _, ok := online[p.name]; ok {
				continue
			}
			h := home(g.rng, p)
			op := &onlinePlayer{p: p, v: vitals{health: 15, saturation: 1300}, joined: now, heading: g.rng.Float64() * 2 * math.Pi, pos: h, home: h}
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
	want := cfg.online
	if len(cfg.players) > 0 {
		want = len(cfg.players)
	}
	for len(online) < want && len(online) < len(roster) {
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
			// Strayed far from home: turn back towards it.
			if dx, dz := op.home.X-op.pos.X, op.home.Z-op.pos.Z; math.Hypot(dx, dz) > 300 {
				op.heading = math.Atan2(dz, dx) + (g.rng.Float64()-0.5)*0.6
			}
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
		// About once a minute, someone logs off and someone else logs on (unless the line-up is fixed).
		if len(cfg.players) == 0 && g.rng.Float64() < 1.0/12 {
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

// byName finds a player in the roster; an unknown name is fatal, since it's a typo in -players.
func byName(name string) *fakePlayer {
	for i := range roster {
		if roster[i].name == name {
			return &roster[i]
		}
	}
	log.Fatalf("no player named %q in the roster", name)
	return nil
}
