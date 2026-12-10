package ingest

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/jaksonkallio/civilization-simulator/web/internal/wire"
)

var (
	alice = &wire.Player{UID: "uid-alice", Name: "Alice"}
	bob   = &wire.Player{UID: "uid-bob", Name: "Bob"}
	t0    = time.Date(2026, 12, 10, 14, 5, 0, 0, time.UTC)
)

func ev(id, typ string, at time.Time, player *wire.Player, data any) wire.Event {
	raw, _ := json.Marshal(data)
	return wire.Event{ID: id, Type: typ, OccurredAt: at, Player: player, Data: raw}
}

func TestBuildCountersBucketByMinuteAndSubject(t *testing.T) {
	p := Build([]wire.Event{
		ev("1", wire.TypeBlockBroken, t0, alice, wire.BlockBrokenData{BlockCode: "game:rock-granite"}),
		ev("2", wire.TypeBlockBroken, t0.Add(10*time.Second), alice, wire.BlockBrokenData{BlockCode: "game:rock-granite"}),
		ev("3", wire.TypeBlockBroken, t0.Add(20*time.Second), alice, wire.BlockBrokenData{BlockCode: "game:soil-low-normal"}),
		ev("4", wire.TypeBlockBroken, t0.Add(time.Minute), alice, wire.BlockBrokenData{BlockCode: "game:rock-granite"}),
		ev("5", wire.TypeBlockBroken, t0, bob, wire.BlockBrokenData{BlockCode: "game:rock-granite"}),
		ev("6", wire.TypeCreatureKilled, t0, alice, wire.CreatureKilledData{EntityCode: "game:wolf-male"}),
		ev("7", wire.TypeChatMessage, t0, alice, wire.ChatMessageData{Length: 5}),
	})

	minute := t0.Truncate(time.Minute)
	want := map[CounterKey]int64{
		{"uid-alice", ActionBlockBroken, "game:rock-granite", minute}:                  2,
		{"uid-alice", ActionBlockBroken, "game:soil-low-normal", minute}:               1,
		{"uid-alice", ActionBlockBroken, "game:rock-granite", minute.Add(time.Minute)}: 1,
		{"uid-bob", ActionBlockBroken, "game:rock-granite", minute}:                    1,
		{"uid-alice", ActionCreatureKilled, "game:wolf-male", minute}:                  1,
		{"uid-alice", ActionChatMessage, "", minute}:                                   1,
	}
	if len(p.Counters) != len(want) {
		t.Fatalf("got %d counter rows, want %d: %v", len(p.Counters), len(want), p.Counters)
	}
	for k, n := range want {
		if p.Counters[k] != n {
			t.Errorf("counter %+v = %d, want %d", k, p.Counters[k], n)
		}
	}
	if len(p.Skipped) != 0 {
		t.Errorf("unexpected skips: %v", p.Skipped)
	}
}

func TestBuildPvPDeathRecordsKiller(t *testing.T) {
	p := Build([]wire.Event{
		ev("1", wire.TypePlayerDeath, t0, alice, wire.PlayerDeathData{
			DamageSource: "Player", DamageType: "PiercingAttack", PvP: true,
			KillerEntityCode: "game:player", KillerPlayer: bob, SourceEntityCode: "game:arrow-flint",
		}),
	})
	if len(p.Deaths) != 1 {
		t.Fatalf("got %d deaths, want 1", len(p.Deaths))
	}
	d := p.Deaths[0]
	if d.PlayerUID != "uid-alice" || d.KillerPlayerUID != "uid-bob" || !d.PvP || d.SourceEntityCode != "game:arrow-flint" {
		t.Errorf("unexpected death row: %+v", d)
	}
	// The killer must be upserted too, or the foreign key fails.
	if _, ok := p.Players["uid-bob"]; !ok {
		t.Error("killer missing from Players")
	}
}

func TestBuildTracksPlayersAndFirstJoin(t *testing.T) {
	p := Build([]wire.Event{
		ev("1", wire.TypePlayerJoin, t0, &wire.Player{UID: "uid-alice", Name: "OldName"}, wire.PlayerJoinData{Role: "suplayer"}),
		ev("2", wire.TypePlayerFirstJoin, t0.Add(time.Second), alice, nil),
		ev("3", wire.TypePlayerLeave, t0.Add(time.Minute), alice, wire.PlayerLeaveData{Reason: "disconnect"}),
	})
	seen := p.Players["uid-alice"]
	if seen.Name != "Alice" {
		t.Errorf("name = %q, want the latest (Alice)", seen.Name)
	}
	if !seen.FirstSeen.Equal(t0) || !seen.LastSeen.Equal(t0.Add(time.Minute)) {
		t.Errorf("first/last seen = %v / %v", seen.FirstSeen, seen.LastSeen)
	}
	if seen.FirstJoinedAt == nil || !seen.FirstJoinedAt.Equal(t0.Add(time.Second)) {
		t.Errorf("FirstJoinedAt = %v", seen.FirstJoinedAt)
	}
	if len(p.Joins) != 1 || len(p.Leaves) != 1 {
		t.Errorf("joins=%d leaves=%d, want 1 and 1", len(p.Joins), len(p.Leaves))
	}
}

func TestBuildKeepsLatestSnapshotPerMinute(t *testing.T) {
	hp := func(v float64) wire.PlayerSnapshotData { return wire.PlayerSnapshotData{Health: &v} }
	minute := t0.Truncate(time.Minute)
	p := Build([]wire.Event{
		ev("1", wire.TypePlayerSnapshot, minute.Add(5*time.Second), alice, hp(15)),
		ev("2", wire.TypePlayerSnapshot, minute.Add(55*time.Second), alice, hp(9)),  // latest in the minute
		ev("3", wire.TypePlayerSnapshot, minute.Add(30*time.Second), alice, hp(12)), // out of order, older
		ev("4", wire.TypePlayerSnapshot, minute.Add(65*time.Second), alice, hp(8)),  // next minute
		ev("5", wire.TypePlayerSnapshot, minute.Add(5*time.Second), bob, hp(20)),
	})
	if len(p.Snapshots) != 3 {
		t.Fatalf("got %d snapshots, want 3 (alice x2 minutes, bob x1): %+v", len(p.Snapshots), p.Snapshots)
	}
	for _, s := range p.Snapshots {
		if s.PlayerUID == "uid-alice" && s.Bucket.Equal(minute) && (s.EventID != "2" || *s.Health != 9) {
			t.Errorf("alice's first minute kept event %s (health %v), want event 2 (health 9)", s.EventID, *s.Health)
		}
	}
	// Collapsed samples were still used, not skipped.
	if got := p.Stored(5); got != 5 {
		t.Errorf("stored = %d, want 5", got)
	}
}

func TestBuildSkipsUnusableEvents(t *testing.T) {
	events := []wire.Event{
		ev("1", "some_future_event", t0, alice, nil),
		ev("2", wire.TypeBlockBroken, t0, nil, wire.BlockBrokenData{BlockCode: "game:rock-granite"}),
		{ID: "3", Type: wire.TypeBlockPlaced, OccurredAt: t0, Player: alice, Data: json.RawMessage(`{"block_code": 5}`)},
		ev("4", wire.TypeBlockPlaced, t0, alice, wire.BlockPlacedData{BlockCode: "game:planks-oak"}),
	}
	p := Build(events)
	if got := p.Stored(len(events)); got != 1 {
		t.Errorf("stored = %d, want 1 (skipped: %v)", got, p.Skipped)
	}
	if len(p.Skipped) != 3 {
		t.Errorf("want 3 distinct skip reasons, got %v", p.Skipped)
	}
}
