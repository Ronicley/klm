package main

import (
	"database/sql"
	"encoding/json"
	"testing"
)

func TestDelegationDeliveryRecovery(t *testing.T) {
	for _, scenario := range []string{"execute", "subagent_run", "missing result", "wrong call", "changed result", "unconfirmed finality", "active parent", "stale revision", "foreign owner", "missing alias result"} {
		t.Run(scenario, func(t *testing.T) {
			store, ctx, project, parent := delegationStorageFixture(t)
			child, owned, batch, item := delegationStorageRecords(parent, project.Folder, "recovery")
			batch.NativeCall.TurnID = ""
			item.DispatchAttempted, item.NativeAccepted, item.NativeSessionID = true, true, "native-child"
			parent.Status = "error"
			outcome := DelegationCompleted
			finality := DelegationFinality{NativeSettled: true, ProcessesDrained: true, ToolCallsSettled: true}
			if scenario == "unconfirmed finality" {
				finality.ProcessesDrained = false
				outcome = DelegationFinalityUnconfirmed
			}
			_, err := store.sessionTransaction(ctx, func(st *sqliteSessionTx) error {
				if scenario == "active parent" {
					parent.Status = "running"
				}
				meta, err := st.sessionMeta(parent.ID)
				if err != nil {
					return err
				}
				meta.Status = parent.Status
				if err := st.putSessionMeta(meta); err != nil {
					return err
				}
				if err := st.putRoot("native_sessions", parent.ID, nativeSession{ID: batch.NativeCall.SessionID}); err != nil {
					return err
				}
				if err := persistDelegationStorageFixture(st, project.Folder, child, owned, batch, item); err != nil {
					return err
				}
				if err := st.finishDelegationItem(item.ID, outcome, finality, "Saved child result", "", 0); err != nil {
					return err
				}
				result, err := st.settleDelegation(batch.ID)
				if err != nil {
					return err
				}
				batch, err = st.delegationBatch(batch.ID)
				if err != nil {
					return err
				}
				if err := st.setDelegationAliasDelivery(batch.ID, batch.NativeCall, DelegationDeliverySending); err != nil {
					return err
				}
				batch.Delivery = DelegationDeliverySending
				if err := st.putDelegationBatch(&batch); err != nil {
					return err
				}
				if err := st.setDelegationAliasDelivery(batch.ID, batch.NativeCall, DelegationDeliveryUncertain); err != nil {
					return err
				}
				batch.Delivery = DelegationDeliveryUncertain
				if err := st.putDelegationBatch(&batch); err != nil {
					return err
				}
				if scenario == "missing alias result" {
					alias := batch.NativeCall
					alias.CallID, alias.Delivery = "another-call", DelegationDeliverySending
					if err := st.appendDelegationCall(batch.ID, alias); err != nil {
						return err
					}
				}
				if scenario == "missing result" {
					return nil
				}
				if scenario == "changed result" {
					result.Children[0].Result = "Not the consolidated result"
				}
				raw, err := json.Marshal(result)
				if err != nil {
					return err
				}
				callID, tool := batch.NativeCall.CallID, "execute"
				if scenario == "wrong call" {
					callID = "unrelated-call"
				}
				if scenario == "subagent_run" {
					tool = delegationToolName
				}
				e := event("tool", string(raw))
				e.Title, e.Status = tool, "completed"
				e.Data = map[string]any{"harness": "opencode", "type": "tool", "tool": tool, "callID": callID}
				_, err = st.appendEvent(parent.ID, e)
				return err
			})
			if err != nil {
				t.Fatal("fixture", err)
			}
			// Ordinary writers cannot convert uncertain delivery into success.
			if _, err := store.sessionTransaction(ctx, func(st *sqliteSessionTx) error {
				return st.setDelegationAliasDelivery(batch.ID, batch.NativeCall, DelegationDeliveryDelivered)
			}); err == nil {
				t.Fatal("ordinary alias write bypassed recovery proof")
			}
			revision, owner := batch.Revision, parent.ID
			if scenario == "stale revision" {
				revision = "0"
			}
			if scenario == "foreign owner" {
				owner = child.ID
			}
			_, err = store.sessionTransaction(ctx, func(st *sqliteSessionTx) error {
				return st.recoverDelegationDelivery(owner, batch.ID, revision)
			})
			success := scenario == "execute" || scenario == "subagent_run"
			if (err == nil) != success {
				t.Fatalf("recovery success=%v: %v", success, err)
			}
			err = store.readSnapshot(ctx, func(tx *sql.Tx) error {
				st := &sqliteSessionTx{ctx: ctx, tx: tx}
				current, err := st.delegationBatch(batch.ID)
				if err != nil {
					return err
				}
				if current.ResultDigest != batch.ResultDigest || current.ParentTurnID != batch.ParentTurnID || current.NativeCall != batch.NativeCall {
					t.Fatal("recovery changed result or native identity")
				}
				want := DelegationDeliveryUncertain
				if success {
					want = DelegationDeliveryDelivered
				}
				if current.Delivery != want {
					t.Fatalf("delivery=%s want=%s", current.Delivery, want)
				}
				active, err := st.activeDelegation(parent.ID)
				if err != nil {
					return err
				}
				if (active == nil) != success {
					t.Fatal("parent recovery gate disagrees with proven delivery")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if success {
				var before, after int
				if err := store.readers.QueryRowContext(ctx, `SELECT count(*) FROM data_session_events WHERE owner_id=?`, parent.ID).Scan(&before); err != nil {
					t.Fatal(err)
				}
				if _, err := store.sessionTransaction(ctx, func(st *sqliteSessionTx) error {
					return st.recoverDelegationDelivery(parent.ID, batch.ID, revision)
				}); err != nil {
					t.Fatal("idempotent recovery", err)
				}
				if err := store.readers.QueryRowContext(ctx, `SELECT count(*) FROM data_session_events WHERE owner_id=?`, parent.ID).Scan(&after); err != nil || before != after {
					t.Fatal("recovery replayed history", before, after, err)
				}
				meta, err := store.readSessionMeta(ctx, parent.ID)
				if err != nil || meta.Status != "idle" {
					t.Fatal("parent did not return to idle", meta.Status, err)
				}
			}
		})
	}
}
