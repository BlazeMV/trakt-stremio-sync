package bitfield

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func ids(prefix string, from, to int) []string {
	var out []string
	for i := from; i <= to; i++ {
		out = append(out, fmt.Sprintf("%s:%d", prefix, i))
	}
	return out
}

func TestParseAndModify(t *testing.T) {
	videos := ids("tt9000009:1", 1, 8)
	f, err := Parse("tt9000009:1:5:5:eJyTZwAAAEAAIA==")
	if err != nil {
		t.Fatal(err)
	}
	w := FromField(f, videos)
	if !w.Get("tt9000009:1:5") {
		t.Error("1:5 should be ticked")
	}
	if w.Get("tt9000009:1:6") {
		t.Error("1:6 should not be ticked")
	}
	w.Set("tt9000009:1:6", true)
	if !w.Get("tt9000009:1:6") {
		t.Error("1:6 should be ticked after Set")
	}

	again, err := Parse(f.String())
	if err != nil {
		t.Fatal(err)
	}
	if again.AnchorVideo != f.AnchorVideo || again.AnchorLength != f.AnchorLength || !bytes.Equal(again.Values, f.Values) {
		t.Errorf("round trip: got %+v, want %+v", again, f)
	}
}

func TestAnchorWithColons(t *testing.T) {
	f, err := Parse("tt9000012:2:6:14:eJz7bw8AAj8BPw==")
	if err != nil {
		t.Fatal(err)
	}
	if f.AnchorVideo != "tt9000012:2:6" {
		t.Errorf("anchor = %q", f.AnchorVideo)
	}
	if f.AnchorLength != 14 {
		t.Errorf("length = %d", f.AnchorLength)
	}
}

func TestEmptyField(t *testing.T) {
	f := New(nil).Field()
	if f.AnchorVideo != "undefined" || f.AnchorLength != 1 {
		t.Errorf("got %+v", f)
	}
	if _, err := Parse(f.String()); err != nil {
		t.Errorf("empty field does not parse back: %v", err)
	}
}

func TestAnchorShift(t *testing.T) {
	videos := ids("tt0:1", 1, 20)
	w := New(videos)
	w.Set("tt0:1:16", true)
	s := w.Field().String()
	if !strings.HasPrefix(s, "tt0:1:16:16:") {
		t.Fatalf("serialized = %q", s)
	}

	f, err := Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	shifted := FromField(f, append([]string{"tt0:0:1", "tt0:0:2"}, videos...))
	got := shifted.Ticked()
	if len(got) != 1 || got[0] != "tt0:1:16" {
		t.Errorf("ticked after shift = %v", got)
	}
}

func TestMissingAnchorBlank(t *testing.T) {
	f, err := Parse("tt9000009:1:5:5:eJyTZwAAAEAAIA==")
	if err != nil {
		t.Fatal(err)
	}
	w := FromField(f, ids("tt9999999:1", 1, 8))
	if got := w.Ticked(); len(got) != 0 {
		t.Errorf("ticked = %v, want none", got)
	}
}
