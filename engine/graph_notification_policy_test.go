package main

import (
	"errors"
	"testing"
)

func TestGraphNotificationPolicy(t *testing.T) {
	a, s, run := sqliteRunningGraph(t, "completed")
	run.Result = &GraphRunResult{Kind: "completed", Choice: &ChoiceIdentity{Origin: "graph", ID: "trabalho-nao-resolvido"}, Output: map[string]string{"report": "saved"}}
	n := RunNotification{ID: "graph-result:" + run.ID, RunID: run.ID, ConversationID: s.ID, Status: "delivering", TurnID: "turn", Attempts: 1, CreatedAt: now()}
	_, err := a.store.sessionTransaction(a.ctx, func(st *sqliteSessionTx) error {
		if err := st.putRoot("graph_runs", run.ID, run); err != nil {
			return err
		}
		return st.putRoot("graph_notifications", n.ID, n)
	})
	if err != nil {
		t.Fatal(err)
	}
	p := adapter{app: a, id: s.ID, turn: &turn{graphNotificationID: n.ID}}
	info := compactOpenCodeInfo(openCodeV2Info(s.ID, map[string]any{"type": "assistant", "error": map[string]any{"type": "provider.invalid-request", "code": "cyber_policy"}}))
	if err := p.openCodeStepError(info, false); !errors.Is(err, errGraphNotificationPolicy) {
		t.Fatalf("policy step did not stop delivery: %v", err)
	}
	var saved RunNotification
	if err := decodeSQLiteRecord(a.ctx, a.store.readers, "graph_notifications", n.ID, 1<<20, &saved); err != nil || !saved.validStatus() || saved.Status != "blocked" || saved.settle(GraphAdapterResult{Outcome: "failed"}) {
		t.Fatalf("notice requeued or invalid: %+v %v", saved, err)
	}
	var result GraphRun
	if err := decodeSQLiteRecord(a.ctx, a.store.readers, "graph_runs", run.ID, 4<<20, &result); err != nil || result.Status != "completed" || result.Result.Choice.ID != run.Result.Choice.ID || result.Result.Output["report"] != "saved" {
		t.Fatalf("lost graph result: %+v %v", result.Result, err)
	}
	if !openCodeCyberPolicy(openCodeV2Error(map[string]any{"type": "provider.transport", "message": "cyber_policy: This content was flagged for possible cybersecurity risk."})) {
		t.Fatal("transport wrapper lost policy denial")
	}
	for _, text := range []string{"connection reset", "rate limit exceeded", "context length exceeded"} {
		if openCodeCyberPolicy(map[string]any{"type": "provider.transport", "message": text}) {
			t.Fatalf("false policy match: %s", text)
		}
	}
	n.settle(GraphAdapterResult{Outcome: "failed", Error: errors.New("connection reset")})
	if n.Status != "pending" || n.RetryAfter == "" {
		t.Fatal("lost transient retry")
	}
}
