package mattermost

import (
	"encoding/json"
	"testing"
)

func TestParsePostedEvent_DM(t *testing.T) {
	// The "post" field is itself a JSON-encoded string, as Mattermost sends it.
	inner := `{"id":"p1","channel_id":"c1","root_id":"","user_id":"u1","message":"find bugs"}`
	raw := `{"event":"posted","data":{"post":` + jsonString(inner) + `,"channel_type":"D"}}`

	var ev wsEvent
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		t.Fatal(err)
	}
	if ev.Event != "posted" || ev.Data.ChannelType != "D" {
		t.Fatalf("envelope wrong: %+v", ev)
	}
	var ap apiPost
	if err := json.Unmarshal([]byte(ev.Data.Post), &ap); err != nil {
		t.Fatal(err)
	}
	p := ap.toPost(ev.Data.ChannelType)
	if p.ID != "p1" || p.ChannelID != "c1" || p.UserID != "u1" || p.Message != "find bugs" || p.ChannelType != "D" {
		t.Fatalf("post mapping wrong: %+v", p)
	}
}

func TestThreadID(t *testing.T) {
	root := Post{ID: "p1", RootID: ""}
	if root.ThreadID() != "p1" {
		t.Errorf("root post should thread under its own id, got %q", root.ThreadID())
	}
	reply := Post{ID: "p2", RootID: "p1"}
	if reply.ThreadID() != "p1" {
		t.Errorf("reply should thread under root, got %q", reply.ThreadID())
	}
}

func TestWSScheme(t *testing.T) {
	cases := map[string]string{
		"https://mm.example.com": "wss://mm.example.com",
		"http://localhost:8065":  "ws://localhost:8065",
	}
	for in, want := range cases {
		if got := wsScheme(in); got != want {
			t.Errorf("wsScheme(%q) = %q, want %q", in, got, want)
		}
	}
}

// jsonString returns s encoded as a JSON string literal (with quotes/escaping).
func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
