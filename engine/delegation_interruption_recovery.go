package main

// Explicit interruption recovery releases only the parent, never the original child lease or its outcome.
// Caller holds app.mu; the SQL transaction owns the complete durable recovery receipt.
func (a *app) recoverDelegationInterruption(st *sqliteSessionTx, ownerID, batchID, revision string) error {
	owner, batch, err := st.delegationRecoveryState(ownerID, batchID)
	if err != nil {
		return err
	}
	if batch.Delivery == DelegationDeliveryInterrupted {
		return nil
	}
	if !delegationRevision(revision) || revision != batch.Revision {
		return controlError(409, "Subagent execution changed. Refresh the session before recovering it.")
	}
	if batch.Outcome != DelegationFinalityUnconfirmed || batch.Delivery == DelegationDeliveryDelivered {
		return controlError(409, "This batch does not require interruption recovery.")
	}
	if a.runs[owner.ID] != nil || a.runtimes[owner.ID] != nil {
		return controlError(409, "Stop the session runtime before recovering an interruption.")
	}
	native, err := st.native(owner.ID)
	if err != nil {
		return err
	}
	if native.ID != batch.NativeCall.SessionID {
		return controlError(409, "The parent native history changed. Interruption was not recovered.")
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
	if err != nil || digest != batch.ResultDigest {
		return controlError(409, "The interrupted result no longer matches its receipt.")
	}
	for _, item := range members {
		meta, err := st.sessionMeta(item.ChildSessionID)
		if err != nil {
			return err
		}
		if meta.Status == "running" || a.runs[meta.ID] != nil || a.runtimes[meta.ID] != nil || !item.Finality.ProcessesDrained || !item.Finality.ToolCallsSettled || len(item.Finality.UncertainToolCalls) != 0 || !item.Finality.NativeSettled && item.Capture.Config.Harness != "opencode" {
			return controlError(409, "A child process or tool remains active or unconfirmed. The session stays blocked.")
		}
		childNative, err := st.native(meta.ID)
		if err != nil {
			return err
		}
		if item.NativeAccepted && (item.NativeSessionID == "" || item.NativeSessionID != childNative.ID) || !item.NativeAccepted && item.DispatchAttempted && !item.Finality.NativeSettled {
			return controlError(409, "The child native execution identity cannot be confirmed.")
		}
	}
	// Retain the immutable original result and finality evidence in the recovery event.
	notice := event("status", "Subagent execution was interrupted, not confirmed complete. Review existing changes before continuing; no work was replayed.")
	notice.Title, notice.Status = "Session recovered after interruption", "completed"
	notice.Data = map[string]any{"batchId": batch.ID, "batchRevision": batch.Revision, "resultDigest": batch.ResultDigest, "outcome": DelegationInterrupted, "originalResult": result}
	if _, err := st.appendEvent(owner.ID, notice); err != nil {
		return err
	}
	st.interruptedDelegationBatch = batch.ID
	defer func() { st.interruptedDelegationBatch = "" }()
	if err := st.eachMatching("delegation_calls", `owner_id=? AND x_delivery IN ('pending','sending','uncertain')`, []any{batch.ID}, func(key string) error {
		var call DelegationNativeCall
		if err := decodeSQLiteRecord(st.ctx, st.tx, "delegation_calls", key, 64<<10, &call); err != nil {
			return err
		}
		if call.SessionID != native.ID || call.TurnID != "" {
			return controlError(409, "Native delivery identity changed. Interruption was not recovered.")
		}
		call.Delivery = DelegationDeliveryCancelled
		return st.putExistingRecord("delegation_calls", key, call)
	}); err != nil {
		return err
	}
	batch.Delivery, batch.CancellationRequested, batch.UpdatedAt = DelegationDeliveryInterrupted, true, now()
	if err := st.putDelegationBatch(&batch); err != nil {
		return err
	}
	if err := st.syncDelegationCards(batch, members); err != nil {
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
