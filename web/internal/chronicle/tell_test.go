package chronicle

import (
	"fmt"
	"testing"

	"github.com/jaksonkallio/civilization-simulator/web/internal/store"
)

func TestProse(t *testing.T) {
	parts := map[string]Part{"P": {Text: "Alice", Path: "/a"}, "O": {Text: "Bob"}}
	got := expandProse("{P} slew {O}.", parts)
	want := []Part{{Text: "Alice", Path: "/a"}, {Text: " slew "}, {Text: "Bob"}, {Text: "."}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("expandProse: got %v", got)
	}
	for code, want := range map[string]string{
		"game:wolf-male":        "a wolf",
		"game:eidolon-immobile": "an eidolon",
		"drifter-deep":          "a drifter",
		"":                      "something",
	} {
		if got := creatureName(code); got != want {
			t.Errorf("creatureName(%q) = %q, want %q", code, got, want)
		}
	}
	v := []string{"a", "b", "c"}
	if pickVariant(v, "death:e1") != pickVariant(v, "death:e1") {
		t.Error("pickVariant isn't stable")
	}
}

func TestTell(t *testing.T) {
	world := store.World{WorldID: "w1", WorldName: "Test", SpawnZ: ptr(512000.0)}
	group := 7
	for _, tc := range []struct {
		r          store.ChronicleRecord
		text, note string
		emoji      string
	}{
		{store.ChronicleRecord{Key: "k", Kind: KindSlain, PlayerName: "Bob", OtherName: "Alice"}, "", "", "⚔️"},
		{store.ChronicleRecord{Key: "k", Kind: KindAccoladeClaimed, PlayerName: "Alice", Subject: "northerner", Value: ptr(511690.0)},
			"", "Farthest north reached: 310 blocks north", "🏆"},
		{store.ChronicleRecord{Key: "k", Kind: KindFactionJoined, PlayerName: "Bob", GroupUID: &group, GroupName: "Wayseekers"}, "", "", "🤝"},
		{store.ChronicleRecord{Key: "k", Kind: KindWorldBegun}, "Here begins the Chronicle of Test.", "", "📜"},
	} {
		st, ok := Tell(tc.r, world)
		if !ok {
			t.Errorf("%s: not told", tc.r.Kind)
			continue
		}
		if tc.text != "" && st.Text() != tc.text {
			t.Errorf("%s: text %q, want %q", tc.r.Kind, st.Text(), tc.text)
		}
		if st.Note != tc.note || st.Emoji != tc.emoji || st.Icon == "" {
			t.Errorf("%s: note %q emoji %q icon %q", tc.r.Kind, st.Note, st.Emoji, st.Icon)
		}
		for _, p := range st.Parts {
			if p.Text == "Wayseekers" && (p.Path != "/worlds/w1/players#faction-7" || !p.Faction) {
				t.Errorf("faction part: %+v", p)
			}
			if p.Text == "Bob" && p.Path != "/worlds/w1/players/Bob" {
				t.Errorf("player part: %+v", p)
			}
		}
	}
	if _, ok := Tell(store.ChronicleRecord{Kind: KindAccoladeClaimed, Subject: "retired"}, world); ok {
		t.Error("an unknown accolade was told")
	}
}

func ptr[T any](v T) *T { return &v }
