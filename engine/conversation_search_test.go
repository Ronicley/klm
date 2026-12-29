package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestSQLiteConversationSearch(t *testing.T) {
	ctx := t.Context()
	state := sqliteLegacyFixture()
	state.Sessions[0].Events = []Event{
		{Type: "user", ID: "first", Text: "A.b a.b axb @a.b", Data: map[string]any{"mentions": []Mention{{Start: 12, End: 16}}}},
		{Type: "reasoning", ID: "think", Text: "a.b"},
		{Type: "assistant", ID: "answer", Text: "a.b", ConsultationID: "hidden"},
		{Type: "consultation", ID: "call", Data: map[string]any{"to": "a", "requestId": "hidden"}},
		{Type: "user", ID: "removed", Text: "a.b", Data: map[string]any{"reverted": true}},
		{Type: "assistant", ID: "last", Text: strings.Repeat("x", 70000) + "\n[link](https://a.b)\n```go\na.b\n```"},
	}
	state.Sessions[1].Events[0].Text = "a.b"
	store, path := sqliteTestStore(t)
	body, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := stageLegacyCheckpoint(ctx, store, bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	if err := importStagedDomains(ctx, store); err != nil {
		t.Fatal(err)
	}
	if err := store.openReaders(ctx, path); err != nil {
		t.Fatal(err)
	}
	result, err := store.searchConversation(ctx, "a", "A.B")
	if err != nil {
		t.Fatal(err)
	}
	hits := result.Matches
	if result.Total != 3 || len(hits) != 2 || hits[0] != (conversationHit{"first", 0, 2}) || hits[1] != (conversationHit{"last", 5, 1}) {
		t.Fatalf("unexpected matches: %+v", result)
	}
}
