package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
)

func TestDelegationTransportFailurePreserved(t *testing.T) {
	a, ctx, parent, batch, _ := interruptedDelegationFixture(t, "stopped")
	turnCtx, stop := context.WithCancel(ctx)
	defer stop()
	root := &turn{ctx: turnCtx, cancel: stop}
	a.runs[parent.ID] = root
	p := &adapter{app: a, id: parent.ID, harness: "opencode", turn: root, bridge: &linkedBridge{token: "fixture-bridge-secret", libraryToken: "fixture-library-secret", url: "http://127.0.0.1:1234/private"}}
	c, err := newDelegationExecution(p, func(context.Context, DelegationInvocationRecord) delegationChildOutcome {
		return delegationChildOutcome{}
	})
	if err != nil {
		t.Fatal(err)
	}
	c.parentTurnID = batch.ParentTurnID
	failure := DelegationTransportFailure{BatchID: batch.ID, NativeCallID: "wrong-call", Phase: "klm/delegation/wait", Name: "TimeoutError", Message: "Original polling timeout: " + p.bridge.token + " " + p.bridge.libraryToken + " " + p.bridge.url}
	if err := c.recordTransportFailure(failure); err == nil {
		t.Fatal("foreign native call supplied diagnostics")
	}
	failure.NativeCallID = batch.NativeCall.CallID
	if err := c.recordTransportFailure(failure); err != nil {
		t.Fatal(err)
	}
	failure.Message = "Later generic aborted result"
	if err := c.recordTransportFailure(failure); err != nil {
		t.Fatal(err)
	}
	stop()
	if err := c.close(); err == nil || !strings.Contains(err.Error(), "Original polling timeout") || strings.Contains(err.Error(), "fixture-bridge-secret") {
		t.Fatal("native cancellation masked the original sanitized failure", err)
	}
	err = a.store.readSnapshot(ctx, func(tx *sql.Tx) error {
		keys, err := sqliteQueryIDs(ctx, tx, `SELECT id FROM data_session_events WHERE owner_id=? AND kind='error'`, parent.ID)
		if err != nil {
			return err
		}
		if len(keys) != 1 {
			t.Fatalf("diagnostics repeated: %d", len(keys))
		}
		var e Event
		if err := decodeSQLiteRecord(ctx, tx, "session_events", keys[0], 32<<10, &e); err != nil {
			return err
		}
		raw, err := json.Marshal(e)
		if err != nil {
			return err
		}
		for _, secret := range []string{p.bridge.token, p.bridge.libraryToken, p.bridge.url, failure.Message} {
			if strings.Contains(string(raw), secret) {
				t.Fatal("diagnostic lost the original cause or exposed private transport data")
			}
		}
		if !strings.Contains(e.Text, "TimeoutError") || !strings.Contains(e.Text, "Original polling timeout") {
			t.Fatal("original timeout was not durably retained", e.Text)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
