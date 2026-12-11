package chronicle

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v5"

	"github.com/jaksonkallio/realmkeeper/web/internal/ingest"
	"github.com/jaksonkallio/realmkeeper/web/internal/store"
)

func TestDeathEntry(t *testing.T) {
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	death := func(killerUID, killerCode, source, typ string) store.ChronicleDeath {
		return store.ChronicleDeath{
			ChronicleFact:   store.ChronicleFact{Key: "death:e1", At: at, PlayerUID: "alice"},
			KillerPlayerUID: killerUID, KillerEntityCode: killerCode, DamageSource: source, DamageType: typ,
		}
	}
	tests := []struct {
		name                         string
		in                           store.ChronicleDeath
		kind, detail, subject, other string
	}{
		{"pvp", death("bob", "game:player", "Player", "PiercingAttack"), KindSlain, "", "", "bob"},
		{"own arrow is not pvp", death("alice", "game:player", "Fall", "Gravity"), KindDied, DeathFall, "", ""},
		{"creature", death("", "game:wolf-male", "Entity", "SlashingAttack"), KindDied, DeathCreature, "game:wolf-male", ""},
		{"drown", death("", "", "Drown", "Suffocation"), KindDied, DeathDrown, "", ""},
		{"kill command", death("", "", "Suicide", "Injury"), KindDied, DeathOwnHand, "", ""},
		{"fire", death("", "", "Block", "Fire"), KindDied, DeathFire, "", ""},
		{"hunger", death("", "", "Internal", "Hunger"), KindDied, DeathHunger, "", ""},
		{"poison", death("", "", "Internal", "Poison"), KindDied, DeathPoison, "", ""},
		{"other", death("", "", "Explosion", "BluntAttack"), KindDied, DeathOther, "Explosion", ""},
	}
	for _, tt := range tests {
		e := deathEntry(tt.in)
		if e.Kind != tt.kind || e.Detail != tt.detail || e.Subject != tt.subject || e.OtherPlayerUID != tt.other {
			t.Errorf("%s: got kind %q detail %q subject %q other %q", tt.name, e.Kind, e.Detail, e.Subject, e.OtherPlayerUID)
		}
		if e.Key != "death:e1" || e.PlayerUID != "alice" || !e.At.Equal(at) {
			t.Errorf("%s: lost the fact's identity: %+v", tt.name, e)
		}
	}
}

// --- Integration: projecting a real database ------------------------------------------------

// Runs against a real Postgres when REALMKEEPER_TEST_DATABASE_URL is set, like the store tests.
func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	base := os.Getenv("REALMKEEPER_TEST_DATABASE_URL")
	if base == "" {
		// In CI (GitHub sets CI) a missing database is a broken setup, not a reason to skip.
		if os.Getenv("CI") != "" {
			t.Fatal("REALMKEEPER_TEST_DATABASE_URL must be set in CI")
		}
		t.Skip("REALMKEEPER_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	schema := fmt.Sprintf("realmkeeper_test_%d", time.Now().UnixNano())
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		admin.Close(context.Background())
	})
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	st, err := store.Open(ctx, base+sep+"search_path="+schema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return st
}

const world = "chronicle-world"

// testEvents builds events in the mod's wire shape.
type testEvents struct {
	list []string
	n    int // event ids must be unique across batches, or ingest drops repeats as retries
}

func (te *testEvents) add(typ string, at time.Time, player, data string) {
	te.n++
	n := te.n
	parts := []string{
		fmt.Sprintf(`"id":"ev%d"`, n), `"type":"` + typ + `"`, `"occurred_at":"` + at.UTC().Format(time.RFC3339) + `"`,
		`"position":{"x":512000,"y":120,"z":512000,"dimension":0}`, `"data":` + data,
	}
	if player != "" {
		parts = append(parts, `"player":{"uid":"`+player+`","name":"`+strings.ToUpper(player[:1])+player[1:]+`"}`)
	}
	te.list = append(te.list, "{"+strings.Join(parts, ",")+"}")
}

func (te *testEvents) post(t *testing.T, st *store.Store) {
	t.Helper()
	body := `{"schema_version":1,"server_id":"test","world_id":"` + world + `","mod_version":"0.1.0",` +
		`"sent_at":"2026-12-10T12:00:00Z","events":[` + strings.Join(te.list, ",") + `]}`
	e := echo.New()
	e.POST("/events", ingest.NewHandler(st, nil, nil, slog.New(slog.DiscardHandler)).PostEvents)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/events", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("posting events: %d %s", rec.Code, rec.Body.String())
	}
	te.list = nil
}

func (te *testEvents) snapshot(at time.Time, player, groups string) {
	te.add("player_snapshot", at, player, `{"game_mode":"Survival","health":15,"max_health":15,"saturation":1200,"groups":`+groups+`}`)
}

func (te *testEvents) place(at time.Time, player string, n int) {
	for i := 0; i < n; i++ {
		te.add("block_placed", at, player, `{"block_code":"game:cobblestone-granite"}`)
	}
}

type entry struct {
	Key, Kind, Player, Other, Subject, Detail string
}

func chronicleOf(t *testing.T, st *store.Store) []entry {
	t.Helper()
	records, err := st.ListChronicle(context.Background(), world, nil, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var out []entry
	for i := len(records) - 1; i >= 0; i-- { // oldest first reads like the story
		r := records[i]
		out = append(out, entry{r.Key, r.Kind, r.PlayerName, r.OtherName, r.Subject, r.Detail})
	}
	return out
}

func TestProjectionTellsTheStoryAndRebuildsIdentically(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	base := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return base.Add(time.Duration(m) * time.Minute) }
	const wayseekers = `[{"uid":7,"name":"Wayseekers","level":"owner","primary_color":"","secondary_color":"","crest":"","motto":""}]`
	const joinedWayseekers = `[{"uid":7,"name":"Wayseekers","level":"member","primary_color":"","secondary_color":"","crest":"","motto":""}]`

	var ev testEvents
	ev.add("server_start", at(0), "", `{"game_version":"1.22.7","world_name":"Test","default_spawn":{"x":512000,"y":120,"z":512000,"dimension":0}}`)
	// Alice arrives, founds the Wayseekers and is the first Builder.
	ev.add("player_first_join", at(1), "alice", `{}`)
	ev.snapshot(at(2), "alice", wayseekers)
	ev.place(at(3), "alice", 5)
	ev.post(t, st)
	// Bob arrives, joins, out-builds Alice, and is killed by a wolf and then by Alice.
	ev.add("player_first_join", at(21), "bob", `{}`)
	ev.snapshot(at(22), "bob", joinedWayseekers)
	ev.place(at(23), "bob", 10)
	ev.add("player_death", at(24), "bob", `{"damage_source":"Entity","damage_type":"SlashingAttack","pvp":false,"killer_entity_code":"game:wolf-male"}`)
	ev.add("player_death", at(25), "bob", `{"damage_source":"Player","damage_type":"SlashingAttack","pvp":true,"killer_entity_code":"game:player","killer_player":{"uid":"alice","name":"Alice"}}`)
	ev.post(t, st)
	// Alice takes Builder back within RivalryQuiet: the rivalry has been told, so it isn't again.
	ev.snapshot(at(41), "alice", wayseekers)
	ev.place(at(42), "alice", 20)
	ev.post(t, st)

	p := NewProjector(st, nil, nil, slog.New(slog.DiscardHandler))
	p.now = func() time.Time { return at(120) }
	if _, _, err := p.project(ctx, world); err != nil {
		t.Fatal(err)
	}
	got := chronicleOf(t, st)

	cp := func(m int) string { return fmt.Sprint(at(m).Unix()) }
	// Several entries can share a moment, so check the story by key rather than by position.
	byKey := map[string]entry{}
	for _, e := range got {
		byKey[e.Key] = e
	}
	for _, w := range []entry{
		{Key: "world:begun", Kind: KindWorldBegun},
		{Key: "arrived:alice", Kind: KindArrived, Player: "Alice"},
		{Key: "arrived:bob", Kind: KindArrived, Player: "Bob"},
		{Key: "founded:7", Kind: KindFactionFounded, Player: "Alice"},
		{Key: "joined:7:bob", Kind: KindFactionJoined, Player: "Bob"},
		{Key: "accolade:builder:" + cp(10), Kind: KindAccoladeClaimed, Player: "Alice", Subject: "builder"},
		{Key: "accolade:builder:" + cp(30), Kind: KindAccoladeClaimed, Player: "Bob", Other: "Alice", Subject: "builder"},
		{Key: "accolade:ruthless:" + cp(30), Kind: KindAccoladeClaimed, Player: "Alice", Subject: "ruthless"},
	} {
		if g, ok := byKey[w.Key]; !ok {
			t.Errorf("missing %s; got %v", w.Key, got)
		} else if g != w {
			t.Errorf("%s: got %+v, want %+v", w.Key, g, w)
		}
	}
	if _, ok := byKey["accolade:builder:"+cp(50)]; ok {
		t.Errorf("Alice retaking Builder from Bob within RivalryQuiet was chronicled")
	}
	var deaths []entry
	for _, e := range got {
		if e.Kind == KindDied || e.Kind == KindSlain {
			deaths = append(deaths, entry{Kind: e.Kind, Player: e.Player, Other: e.Other, Subject: e.Subject, Detail: e.Detail})
		}
	}
	wantDeaths := []entry{
		{Kind: KindDied, Player: "Bob", Subject: "game:wolf-male", Detail: DeathCreature},
		{Kind: KindSlain, Player: "Bob", Other: "Alice"},
	}
	if !reflect.DeepEqual(deaths, wantDeaths) {
		t.Errorf("deaths: got %+v, want %+v", deaths, wantDeaths)
	}

	// Projecting again finds nothing new.
	if n, _, err := p.project(ctx, world); err != nil || len(n) != 0 {
		t.Errorf("second projection added %v (err %v), want none", n, err)
	}

	// The Chronicle is a projection: wiped and replayed from history by a fresh projector (as
	// after a restart), it comes out the same.
	if err := st.ResetChronicle(ctx, world, Version); err != nil {
		t.Fatal(err)
	}
	fresh := NewProjector(st, nil, nil, slog.New(slog.DiscardHandler))
	fresh.now = p.now
	if _, _, err := fresh.project(ctx, world); err != nil {
		t.Fatal(err)
	}
	if rebuilt := chronicleOf(t, st); !reflect.DeepEqual(rebuilt, got) {
		t.Errorf("rebuilt Chronicle differs:\n got %v\nwant %v", rebuilt, got)
	}
}

func TestProjectionCatchesUpIncrementallyAfterRestart(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	base := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return base.Add(time.Duration(m) * time.Minute) }

	var ev testEvents
	ev.add("player_first_join", at(1), "alice", `{}`)
	ev.snapshot(at(2), "alice", `[]`)
	ev.place(at(3), "alice", 5)
	ev.post(t, st)

	p := NewProjector(st, nil, nil, slog.New(slog.DiscardHandler))
	p.now = func() time.Time { return at(15) } // the 10:10 checkpoint has settled
	if _, _, err := p.project(ctx, world); err != nil {
		t.Fatal(err)
	}

	ev.add("player_first_join", at(21), "bob", `{}`)
	ev.snapshot(at(22), "bob", `[]`)
	ev.place(at(23), "bob", 10)
	ev.post(t, st)

	// A new projector has no memory of who held what; it must recover it from the last checkpoint
	// to see that Bob took Builder from Alice (rather than became the first Builder).
	restarted := NewProjector(st, nil, nil, slog.New(slog.DiscardHandler))
	restarted.now = func() time.Time { return at(60) }
	if _, _, err := restarted.project(ctx, world); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, e := range chronicleOf(t, st) {
		if e.Kind == KindAccoladeClaimed && e.Subject == "builder" && e.Player == "Bob" {
			found = true
			if e.Other != "Alice" {
				t.Errorf("Bob's Builder claim names previous holder %q, want Alice", e.Other)
			}
		}
	}
	if !found {
		t.Error("Bob's Builder claim wasn't chronicled after the restart")
	}
}

type recordingMirror struct{ keys []string }

func (m *recordingMirror) ChronicleAdded(_ string, keys []string) { m.keys = append(m.keys, keys...) }

// The mirror (webhooks) hears about new entries, but never about history: not a world's first
// projection, and not a rebuild.
func TestMirrorGetsOnlyNews(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	base := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return base.Add(time.Duration(m) * time.Minute) }

	var ev testEvents
	ev.add("player_first_join", at(1), "alice", `{}`)
	ev.post(t, st)

	mirror := &recordingMirror{}
	p := NewProjector(st, nil, mirror, slog.New(slog.DiscardHandler))
	p.now = func() time.Time { return at(5) }
	p.projectWorld(ctx, world)
	if len(mirror.keys) != 0 {
		t.Errorf("the first projection is history, but the mirror got %v", mirror.keys)
	}

	ev.add("player_death", at(6), "alice", `{"damage_source":"Fall","damage_type":"Gravity","pvp":false}`)
	ev.post(t, st)
	p.projectWorld(ctx, world)
	if len(mirror.keys) != 1 || !strings.HasPrefix(mirror.keys[0], "death:") {
		t.Errorf("the mirror should get the new death alone, got %v", mirror.keys)
	}

	mirror.keys = nil
	if err := st.ResetChronicle(ctx, world, Version-1); err != nil { // as if built by an older version
		t.Fatal(err)
	}
	p.projectWorld(ctx, world)
	if len(mirror.keys) != 0 {
		t.Errorf("a rebuild is history, but the mirror got %v", mirror.keys)
	}
}
