package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

type DelegationRecoveryTarget struct {
	BatchID     string `json:"batchId"`
	Revision    string `json:"revision"`
	Interrupted bool   `json:"interrupted,omitempty"`
}

func (a *app) recoverDelegationDeliveryHTTP(w http.ResponseWriter, r *http.Request) {
	var args struct {
		Revision           string `json:"revision"`
		AcceptInterruption bool   `json:"acceptInterruption"`
	}
	if !decode(w, r, &args) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	a.mu.Lock()
	var err error
	if a.runs[r.PathValue("id")] != nil {
		err = controlError(409, "Stop the session before recovering subagent delivery.")
	} else {
		err = a.writeSQLLocked(ctx, func(st *sqliteSessionTx) error {
			if args.AcceptInterruption {
				return a.recoverDelegationInterruption(st, r.PathValue("id"), r.PathValue("batchId"), args.Revision)
			}
			return st.recoverDelegationDelivery(r.PathValue("id"), r.PathValue("batchId"), args.Revision)
		})
	}
	a.mu.Unlock()
	if err != nil {
		sqlHTTPError(w, err)
		return
	}
	a.respondSQLSession(w, r, r.PathValue("id"), http.StatusOK)
}

// Recovery acknowledges existing, correlated native bytes. It never submits a prompt or dispatches a child.
func (st *sqliteSessionTx) recoverDelegationDelivery(ownerID, batchID, revision string) error {
	owner, batch, err := st.delegationRecoveryState(ownerID, batchID)
	if err != nil {
		return err
	}
	if batch.Outcome == DelegationFinalityUnconfirmed {
		return controlError(409, "Recovery requires settled OpenCode children with confirmed execution finality.")
	}
	if batch.Delivery == DelegationDeliveryDelivered {
		var pending bool
		if err := st.tx.QueryRowContext(st.ctx, `SELECT EXISTS(SELECT 1 FROM data_delegation_calls WHERE owner_id=? AND x_delivery<>'delivered')`, batch.ID).Scan(&pending); err != nil {
			return err
		}
		if !pending {
			return nil
		}
	}
	if !delegationRevision(revision) || revision != batch.Revision {
		return controlError(409, "Subagent delivery changed. Refresh the session before recovering it.")
	}
	if batch.Delivery != DelegationDeliveryUncertain && batch.Delivery != DelegationDeliverySending && batch.Delivery != DelegationDeliveryDelivered {
		return controlError(409, "No previously sent subagent result is available for recovery.")
	}
	native, err := st.native(owner.ID)
	if err != nil {
		return err
	}
	members, err := st.delegationMembers(batch.ID)
	if err != nil {
		return err
	}
	result, err := buildDelegationResult(batch, members)
	if err != nil {
		return err
	}
	digest, err := delegationHash(result)
	if err != nil || !result.CanContinue || digest != batch.ResultDigest {
		return controlError(409, "Subagent execution or consolidated result remains unconfirmed.")
	}
	for _, member := range members {
		child, err := st.delegationChild(member.ChildSessionID)
		if err != nil {
			return err
		}
		meta, err := st.sessionMeta(child.ID)
		if err != nil {
			return err
		}
		if !member.Finality.Confirmed() || child.Quarantined || child.ActiveInvocationID != "" || meta.Status == "running" {
			return controlError(409, "A child execution remains active or unconfirmed. Delivery was not recovered.")
		}
	}
	proof := map[string]string{}
	err = st.eachMatching("delegation_calls", `owner_id=?`, []any{batch.ID}, func(key string) error {
		var call DelegationNativeCall
		if err := decodeSQLiteRecord(st.ctx, st.tx, "delegation_calls", key, 64<<10, &call); err != nil {
			return err
		}
		if call.Delivery == DelegationDeliveryDelivered {
			return nil
		}
		if call.SessionID != native.ID || call.TurnID != "" || (call.Delivery != DelegationDeliveryUncertain && call.Delivery != DelegationDeliverySending) {
			return controlError(409, "Native call identity or prior result delivery cannot be confirmed.")
		}
		evidence, err := st.delegationDeliveryEvidence(owner, call, batch.ResultDigest)
		if err == nil {
			proof[key] = evidence
		}
		return err
	})
	if err != nil {
		return err
	}
	if len(proof) == 0 {
		return controlError(409, "No unconfirmed native result is available for recovery.")
	}
	st.recoveredDelegationBatch = batch.ID
	defer func() { st.recoveredDelegationBatch = "" }()
	for key := range proof {
		var call DelegationNativeCall
		if err := decodeSQLiteRecord(st.ctx, st.tx, "delegation_calls", key, 64<<10, &call); err != nil {
			return err
		}
		call.Delivery = DelegationDeliveryDelivered
		if err := st.putExistingRecord("delegation_calls", key, call); err != nil {
			return err
		}
	}
	batch.Delivery, batch.UpdatedAt = DelegationDeliveryDelivered, now()
	if err := st.putDelegationBatch(&batch); err != nil {
		return err
	}
	if err := st.syncDelegationCards(batch, members); err != nil {
		return err
	}
	notice := event("status", "Subagent result delivery recovered. Send a message to continue.")
	notice.Title, notice.Status = "Session recovered", "completed"
	notice.Data = map[string]any{"batchId": batch.ID, "nativeResultEvents": proof}
	if _, err := st.appendEvent(owner.ID, notice); err != nil {
		return err
	}
	active, err := st.activeDelegation(owner.ID)
	if err != nil {
		return err
	}
	if active == nil {
		owner.Status = "idle"
	}
	owner.UpdatedAt = now()
	return st.putSessionMeta(owner)
}

func (st *sqliteSessionTx) delegationRecoveryState(ownerID, batchID string) (Session, DelegationBatchRecord, error) {
	owner, err := st.delegationReadOwner(ownerID)
	if err != nil {
		return owner, DelegationBatchRecord{}, err
	}
	batch, err := st.delegationBatch(batchID)
	if err != nil {
		return owner, batch, err
	}
	if batch.ParentSessionID != ownerID || batch.Graph != nil || !delegationParentRole(owner.Role) || owner.Role == "graph_node" {
		return owner, batch, sql.ErrNoRows
	}
	if owner.Status == "running" {
		return owner, batch, controlError(409, "Stop the session before recovering subagent delivery.")
	}
	archived, err := st.effectivelyArchived(owner)
	if err != nil {
		return owner, batch, err
	}
	if archived {
		return owner, batch, controlError(409, "Restore the session and its topic before recovering delivery.")
	}
	automation, err := st.activeAutomation(ownerID)
	if err != nil {
		return owner, batch, err
	}
	if automation != nil {
		return owner, batch, controlError(409, "Wait for the automation run to end before recovering delivery.")
	}
	if owner.Harness != "opencode" || batch.State != DelegationSettled {
		return owner, batch, controlError(409, "Recovery requires settled OpenCode children.")
	}
	return owner, batch, nil
}

func (st *sqliteSessionTx) delegationDeliveryEvidence(owner Session, call DelegationNativeCall, digest string) (string, error) {
	after := ""
	for {
		ids, err := sqliteQueryIDs(st.ctx, st.tx, `SELECT id FROM data_session_events WHERE owner_id=? AND kind='tool' AND status IN ('completed','error') AND id>? ORDER BY id LIMIT 100`, owner.ID, after)
		if err != nil {
			return "", err
		}
		if len(ids) == 0 {
			return "", controlError(409, "No matching native result was found. The session remains blocked; subagents were not rerun.")
		}
		for _, id := range ids {
			e, err := readSQLiteEventMetadata(st.ctx, st.tx, id)
			if err != nil {
				return "", err
			}
			if str(e.Data, "harness") != "opencode" || str(e.Data, "type") != "tool" || str(e.Data, "callID") != call.CallID || (str(e.Data, "tool") != delegationToolName && str(e.Data, "tool") != "execute") || truth(e.Data, "reverted") {
				continue
			}
			text, err := readSQLiteEventText(st.ctx, st.tx, id)
			if err != nil {
				return "", err
			}
			raw, err := io.ReadAll(io.LimitReader(text, delegationNativeResultLimit+1))
			if err != nil {
				return "", err
			}
			if len(raw) > delegationNativeResultLimit {
				continue
			}
			var actual DelegationBatchResult
			if _, _, err := projectProtocolJSON(st.ctx, strings.NewReader(string(raw)), nil, delegationNativeResultLimit, errProtocolMetadata, false); err != nil || json.Unmarshal(raw, &actual) != nil || actual.Validate() != nil || !actual.CanContinue {
				continue
			}
			actualDigest, err := delegationHash(actual)
			if err == nil && actualDigest == digest && (e.Status == "completed" || e.Status == "error" && actual.IsError) {
				return id, nil
			}
		}
		after = ids[len(ids)-1]
	}
}
