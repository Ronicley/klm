package main

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"
)

func interruptedDelegationFixture(t *testing.T, scenario string) (*app, context.Context, Session, DelegationBatchRecord, DelegationInvocationRecord) {
	t.Helper()
	store, ctx, project, parent := delegationStorageFixture(t)
	a := &app{ctx: ctx, store: store, runs: map[string]*turn{}, runtimes: map[string]*sessionRuntime{}}
	child, owned, batch, item := delegationStorageRecords(parent, project.Folder, "interrupted")
	batch.NativeCall.TurnID = ""
	item.DispatchAttempted, item.NativeAccepted, item.NativeSessionID = true, true, "native-child"
	finality := DelegationFinality{ProcessesDrained: true, ToolCallsSettled: true}
	outcome, message := DelegationFinalityUnconfirmed, "context canceled"
	switch scenario {
	case "engine restart", "Windows reboot", "pending MCP":
		outcome, message, finality = DelegationInterrupted, delegationRestartMessage, DelegationFinality{}
		item.StartedAt = now()
		if scenario != "engine restart" {
			item.StartedAt = delegationBootTime().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
		}
	case "process unknown":
		finality.ProcessesDrained = false
	case "tool unknown":
		finality.ToolCallsSettled = false
	case "remote call unknown":
		finality.UncertainToolCalls = []DelegationUncertainCall{{CallID: "remote", Tool: "write", Reason: "Unconfirmed remote tool"}}
	}
	_, err := store.sessionTransaction(ctx, func(st *sqliteSessionTx) error {
		meta, err := st.sessionMeta(parent.ID)
		if err != nil {
			return err
		}
		meta.Status = "error"
		if err := st.putSessionMeta(meta); err != nil {
			return err
		}
		if err := st.putRoot("native_sessions", parent.ID, nativeSession{ID: batch.NativeCall.SessionID}); err != nil {
			return err
		}
		if err := persistDelegationStorageFixture(st, project.Folder, child, owned, batch, item); err != nil {
			return err
		}
		nativeID := item.NativeSessionID
		if scenario == "native changed" {
			nativeID = "another-native-child"
		}
		if err := st.putRoot("native_sessions", child.ID, nativeSession{ID: nativeID}); err != nil {
			return err
		}
		if scenario == "pending MCP" {
			e := event("mcp", "Pending remote operation")
			e.Status = "running"
			if _, err := st.appendEvent(child.ID, e); err != nil {
				return err
			}
		}
		if err := st.finishDelegationItem(item.ID, outcome, finality, "Partial work, not confirmed complete", message, 0); err != nil {
			return err
		}
		if _, err := st.settleDelegation(batch.ID); err != nil {
			return err
		}
		batch, err = st.delegationBatch(batch.ID)
		if err != nil {
			return err
		}
		if err := st.setDelegationAliasDelivery(batch.ID, batch.NativeCall, DelegationDeliveryCancelled); err != nil {
			return err
		}
		batch.Delivery = DelegationDeliveryCancelled
		if err := st.putDelegationBatch(&batch); err != nil {
			return err
		}
		if scenario == "alias changed" {
			alias := batch.NativeCall
			alias.CallID, alias.SessionID, alias.Delivery = "other-call", "other-native", DelegationDeliveryPending
			return st.appendDelegationCall(batch.ID, alias)
		}
		return nil
	})
	if err != nil {
		t.Fatal("fixture", err)
	}
	return a, ctx, parent, batch, item
}

func TestDelegationInterruptionRecovery(t *testing.T) {
	scenarios := []string{"stopped", "active parent", "active child", "retained runtime", "process unknown", "tool unknown", "remote call unknown", "native changed", "alias changed", "stale revision", "foreign owner", "engine restart"}
	if !delegationBootTime().IsZero() {
		scenarios = append(scenarios, "Windows reboot", "pending MCP")
	}
	for _, scenario := range scenarios {
		t.Run(scenario, func(t *testing.T) {
			a, ctx, parent, batch, item := interruptedDelegationFixture(t, scenario)
			owner, revision := parent.ID, batch.Revision
			switch scenario {
			case "active parent":
				a.runs[parent.ID] = &turn{}
			case "active child":
				a.runs[item.ChildSessionID] = &turn{}
			case "retained runtime":
				a.runtimes[item.ChildSessionID] = &sessionRuntime{}
			case "stale revision":
				revision = "0"
			case "foreign owner":
				owner = item.ChildSessionID
			}
			var original string
			if err := a.store.readers.QueryRowContext(ctx, `SELECT digest FROM data_delegation_invocations WHERE id=?`, item.ID).Scan(&original); err != nil {
				t.Fatal(err)
			}
			if _, err := a.store.sessionTransaction(ctx, func(st *sqliteSessionTx) error {
				unproven := batch
				unproven.Delivery = DelegationDeliveryInterrupted
				return st.putDelegationBatch(&unproven)
			}); err == nil {
				t.Fatal("ordinary writer bypassed interruption recovery proof")
			}
			if _, err := a.store.sessionTransaction(ctx, func(st *sqliteSessionTx) error {
				return st.recoverDelegationDelivery(parent.ID, batch.ID, revision)
			}); err == nil {
				t.Fatal("delivery recovery silently accepted interruption")
			}
			_, err := a.store.sessionTransaction(ctx, func(st *sqliteSessionTx) error {
				return a.recoverDelegationInterruption(st, owner, batch.ID, revision)
			})
			success := scenario == "stopped" || scenario == "Windows reboot"
			if (err == nil) != success {
				t.Fatalf("success=%v err=%v", success, err)
			}
			err = a.store.readSnapshot(ctx, func(tx *sql.Tx) error {
				st := &sqliteSessionTx{ctx: ctx, tx: tx}
				current, err := st.delegationBatch(batch.ID)
				if err != nil {
					return err
				}
				want := DelegationDeliveryCancelled
				if success {
					want = DelegationDeliveryInterrupted
				}
				if current.Delivery != want || current.Outcome != DelegationFinalityUnconfirmed || current.ResultDigest != batch.ResultDigest {
					t.Fatal("original interrupted outcome was overwritten", current.Delivery, current.Outcome)
				}
				var digest string
				if err := tx.QueryRowContext(ctx, `SELECT digest FROM data_delegation_invocations WHERE id=?`, item.ID).Scan(&digest); err != nil || digest != original {
					t.Fatal("immutable invocation changed", err)
				}
				child, err := st.delegationChild(item.ChildSessionID)
				if err != nil {
					return err
				}
				if !child.Quarantined || child.ActiveInvocationID != item.ID || child.Reusable() {
					t.Fatal("interruption recovery made the uncertain native child reusable")
				}
				active, err := st.activeDelegation(parent.ID)
				if err != nil {
					return err
				}
				if (active == nil) != success {
					t.Fatal("parent gate disagrees with recovery proof")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if !success {
				var receipts int
				if err := a.store.readers.QueryRowContext(ctx, `SELECT count(*) FROM data_session_events WHERE owner_id=? AND kind='status'`, parent.ID).Scan(&receipts); err != nil || receipts != 0 {
					t.Fatal("failed recovery published a partial receipt", receipts, err)
				}
				return
			}
			// Retrying an uncertain HTTP reply must not create another recovery event or start work.
			if _, err := a.store.sessionTransaction(ctx, func(st *sqliteSessionTx) error {
				return a.recoverDelegationInterruption(st, parent.ID, batch.ID, revision)
			}); err != nil {
				t.Fatal("idempotent recovery", err)
			}
			var count int
			if err := a.store.readers.QueryRowContext(ctx, `SELECT count(*) FROM data_session_events WHERE owner_id=? AND kind='status'`, parent.ID).Scan(&count); err != nil || count != 1 {
				t.Fatal("duplicate recovery receipt", count, err)
			}
			meta, err := a.store.readSessionMeta(ctx, parent.ID)
			if err != nil || meta.Status != "idle" {
				t.Fatal("parent did not return to idle", err)
			}
			// The partial unique index must allow a new batch while retaining the old immutable result.
			if _, err := a.store.sessionTransaction(ctx, func(st *sqliteSessionTx) error {
				var project Project
				if err := decodeSQLiteRecord(ctx, st.tx, "projects", parent.ProjectID, 1<<20, &project); err != nil {
					return err
				}
				child, owned, next, member := delegationStorageRecords(parent, project.Folder, "next")
				return persistDelegationStorageFixture(st, project.Folder, child, owned, next, member)
			}); err != nil {
				t.Fatal("recovered parent could not admit another batch", err)
			}
		})
	}
}

func TestSQLiteDelegationInterruptionUpgrade(t *testing.T) {
	a, ctx, _, batch, _ := interruptedDelegationFixture(t, "stopped")
	var before, after string
	if err := a.store.writer.QueryRowContext(ctx, `SELECT digest FROM data_delegation_batches WHERE id=?`, batch.ID).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if _, err := a.store.writer.ExecContext(ctx, `DROP INDEX data_delegation_batches_active_parent;
CREATE UNIQUE INDEX data_delegation_batches_active_parent ON data_delegation_batches(x_parentSessionId) WHERE x_state<>'settled' OR x_delivery IN ('pending','sending','uncertain') OR x_outcome='finality_unconfirmed'; PRAGMA user_version=6`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := a.store.upgradeDelegationInterruptionSchema(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.store.validatePublicationSchemaLayout(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.store.writer.QueryRowContext(ctx, `SELECT digest FROM data_delegation_batches WHERE id=?`, batch.ID).Scan(&after); err != nil || before != after {
		t.Fatal("migration rewrote the admitted receipt", err)
	}
	var ddl string
	if err := a.store.writer.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE name='data_delegation_batches_active_parent'`).Scan(&ddl); err != nil || !strings.Contains(ddl, "x_delivery<>'interrupted'") {
		t.Fatal("recovery index was not upgraded", err)
	}
}
