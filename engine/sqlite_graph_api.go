package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
)

func (st *sqliteSessionTx) graphHTTPMain(id string) (Session, error) {
	s, err := st.sessionMeta(id)
	if err != nil {
		return s, err
	}
	if s.Role != "" || s.ParentID != "" || s.GraphRunID != "" {
		return s, sql.ErrNoRows
	}
	available, err := st.projectAvailable(s.ProjectID)
	if err != nil {
		return s, err
	}
	if !available {
		return s, sql.ErrNoRows
	}
	return s, nil
}
func (st *sqliteSessionTx) resultNotification(run GraphRun) (RunNotification, error) {
	var n RunNotification
	var key string
	err := st.tx.QueryRowContext(st.ctx, `SELECT id FROM data_graph_notifications WHERE x_runId=? AND x_conversationId=? AND x_kind<>'activity_error'`, run.ID, run.ConversationID).Scan(&key)
	if err != nil {
		return n, err
	}
	err = decodeSQLiteRecord(st.ctx, st.tx, "graph_notifications", key, 1<<20, &n)
	return n, err
}

// Human takeover is a local receipt, never a prompt, graph retry or objective assessment.
func (a *app) reviewGraphResult(w http.ResponseWriter, req *http.Request) {
	if a.store == nil {
		fail(w, 503, "Graph review requires SQLite storage.")
		return
	}
	id := req.PathValue("id")
	a.mu.Lock()
	err := a.writeSQLLocked(req.Context(), func(st *sqliteSessionTx) error {
		s, err := st.graphHTTPMain(id)
		if err != nil {
			return err
		}
		run, err := st.graphRun(id, req.PathValue("runId"))
		if err != nil {
			return err
		}
		if graphRunActive(run.Status) || run.Result == nil {
			return controlError(409, "This run has no settled result.")
		}
		n, err := st.resultNotification(run)
		if err != nil || n.Status == "manual" {
			return err
		}
		if n.Status != "blocked" {
			return controlError(409, "Processing is not blocked for this result.")
		}
		archived, err := st.effectivelyArchived(s)
		if err != nil {
			return err
		}
		if archived || a.runs[id] != nil {
			return controlError(409, "Manual review requires an idle, unarchived chat.")
		}
		n.Status, n.ReviewedAt = "manual", now()
		if err := st.putRoot("graph_notifications", n.ID, n); err != nil {
			return err
		}
		entry := event("status", "Manual review started for "+run.GraphID+" · "+run.ID+". Automatic delivery remains off.")
		entry.Status = "warning"
		entry.Data = map[string]any{"reviewedRunId": run.ID, "conversationId": id}
		if _, err := st.appendEvent(id, entry); err != nil {
			return err
		}
		s.UpdatedAt = entry.CreatedAt
		return st.putSessionMeta(s)
	})
	a.mu.Unlock()
	if err != nil {
		sqlHTTPError(w, err)
		return
	}
	a.getSQLConversationGraph(w, req)
}

func (a *app) getSQLGraphRun(w http.ResponseWriter, r *http.Request) {
	var result map[string]any
	err := a.store.readSnapshot(r.Context(), func(tx *sql.Tx) error {
		st := &sqliteSessionTx{ctx: r.Context(), tx: tx}
		run, err := st.graphRunRecord(r.PathValue("runID"))
		if err != nil {
			return err
		}
		if _, err := st.graphHTTPMain(run.ConversationID); err != nil {
			return err
		}
		result = map[string]any{"id": run.ID, "activityId": run.ActivityID, "conversationId": run.ConversationID, "graphId": run.GraphID, "status": graphRunStatus(run), "active": graphRunActive(run.Status), "revision": sqliteRevision(run.Revision), "result": run.Result, "createdAt": run.CreatedAt, "endedAt": run.EndedAt}
		if graphRunActive(run.Status) {
			return nil
		}
		n, err := st.resultNotification(run)
		if err != nil {
			return err
		}
		result["processing"] = map[string]string{"status": n.Status, "code": n.BlockCode, "blockedAt": n.BlockedAt, "reviewedAt": n.ReviewedAt, "attempts": strconv.FormatUint(n.Attempts, 10)}
		// Output mappings may omit evidence present in the accepted submission.
		if run.Result != nil && run.Result.Choice != nil {
			choice := run.Result.Choice
			var key string
			err := tx.QueryRowContext(st.ctx, `SELECT id FROM data_graph_activations WHERE x_runId=? AND status='completed' AND x_submission_choice_origin=? AND x_submission_choice_id=? AND x_submission_acceptedAt<>'' ORDER BY position DESC LIMIT 1`, run.ID, choice.Origin, choice.ID).Scan(&key)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			x, err := st.graphActivation(key)
			if err != nil {
				return err
			}
			if x.Submission != nil {
				result["submission"] = map[string]any{"nodeId": x.NodeID, "activationId": x.ID, "acceptedAt": x.Submission.AcceptedAt, "payload": x.Submission.Payload}
			}
		}
		return nil
	})
	if err != nil {
		sqlHTTPError(w, err)
		return
	}
	respond(w, 200, result)
}
func (a *app) getSQLConversationGraph(w http.ResponseWriter, r *http.Request) {
	limit, err := sqlPageLimit(r, 50)
	if err != nil {
		sqlHTTPError(w, err)
		return
	}
	offset, err := sqlOffset(r)
	if err != nil {
		sqlHTTPError(w, err)
		return
	}
	result := map[string]any{"sessionId": r.PathValue("id"), "requests": []GraphRequestProjection{}, "run": nil, "lastRun": nil, "requestsHasMore": false, "requestsNextOffset": offset}
	err = a.store.readSnapshot(r.Context(), func(tx *sql.Tx) error {
		st := &sqliteSessionTx{ctx: r.Context(), tx: tx}
		s, err := st.graphHTTPMain(r.PathValue("id"))
		if err != nil {
			return err
		}
		result["selectedGraphId"] = s.SelectedGraphID
		var revision string
		if err := tx.QueryRowContext(st.ctx, `SELECT value FROM store_meta WHERE key='revision'`).Scan(&revision); err != nil {
			return err
		}
		result["revision"] = revision
		var blockedID, blockedGraph, blockedStatus string
		err = tx.QueryRowContext(st.ctx, `SELECT r.id,r.x_graphId,r.status FROM data_graph_notifications n JOIN data_graph_runs r ON r.id=n.x_runId WHERE n.x_conversationId=? AND r.x_conversationId=? AND n.status='blocked' ORDER BY n.position LIMIT 1`, s.ID, s.ID).Scan(&blockedID, &blockedGraph, &blockedStatus)
		if err == nil {
			result["blockedResult"] = map[string]string{"runId": blockedID, "graphId": blockedGraph, "status": blockedStatus}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var id string
		err = tx.QueryRowContext(st.ctx, `SELECT id FROM data_graph_runs WHERE x_conversationId=? ORDER BY (status IN ('starting','running','ending')) DESC,position DESC LIMIT 1`, s.ID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		run, err := st.graphRun(s.ID, id)
		if err != nil {
			return err
		}
		var snapshot GraphSnapshot
		if err := decodeSQLiteRecord(st.ctx, tx, "graph_snapshots", sqliteOwnedKey(id, ""), maxStreamRecordBytes, &snapshot); err != nil {
			return err
		}
		active, err := sqliteQueryIDs(st.ctx, tx, `SELECT DISTINCT x_nodeId FROM data_graph_activations WHERE x_runId=? AND status IN ('reserved','running','waiting_user','sealing') AND (NOT ? OR status<>'reserved') ORDER BY x_nodeId`, id, run.PauseRequested)
		if err != nil {
			return err
		}
		completed, err := sqliteQueryIDs(st.ctx, tx, `SELECT DISTINCT a.x_nodeId FROM data_graph_activations a WHERE a.x_runId=? AND a.status='completed' AND NOT EXISTS(SELECT 1 FROM data_graph_activations b WHERE b.x_runId=a.x_runId AND b.x_nodeId=a.x_nodeId AND b.status IN ('reserved','running','waiting_user','sealing') AND (NOT ? OR b.status<>'reserved')) AND NOT EXISTS(SELECT 1 FROM data_graph_join_rounds j WHERE j.x_runId=a.x_runId AND j.x_nodeId=a.x_nodeId AND j.status='collecting') ORDER BY a.x_nodeId`, id, run.PauseRequested)
		if err != nil {
			return err
		}
		choices, err := sqliteQueryIDs(st.ctx, tx, `SELECT DISTINCT x_submission_choice_id FROM data_graph_activations WHERE x_runId=? AND status='completed' AND x_submission_choice_origin='graph' AND x_submission_acceptedAt<>'' ORDER BY x_submission_choice_id`, id)
		if err != nil {
			return err
		}
		collecting, err := sqliteQueryIDs(st.ctx, tx, `SELECT DISTINCT x_nodeId FROM data_graph_join_rounds WHERE x_runId=? AND status='collecting' ORDER BY x_nodeId`, id)
		if err != nil {
			return err
		}
		graphID := run.GraphID
		if run.CatalogGraphID != nil {
			graphID = *run.CatalogGraphID
		}
		projection := map[string]any{"id": id, "graphId": graphID, "active": graphRunActive(run.Status), "status": graphRunStatus(run), "revision": revision, "snapshot": snapshot.Graph, "activeNodeIds": active, "completedNodeIds": completed, "completedChoiceIds": choices, "collectingJoinIds": collecting}
		if !graphRunActive(run.Status) {
			result["lastRun"] = projection
			return nil
		}
		result["run"] = projection
		rows, err := tx.QueryContext(st.ctx, `SELECT kind,id,activation,node,session FROM (
		 SELECT 'permission' AS kind,p.id,a.id AS activation,a.x_nodeId AS node,a.session_id AS session,p.position FROM data_pending_permissions p JOIN data_graph_activations a ON a.session_id=p.owner_id WHERE a.x_runId=? AND a.status IN ('reserved','running','waiting_user','sealing')
		 UNION ALL SELECT 'question',p.id,a.id,a.x_nodeId,a.session_id,p.position FROM data_pending_questions p JOIN data_graph_activations a ON a.session_id=p.owner_id WHERE a.x_runId=? AND a.status IN ('reserved','running','waiting_user','sealing')
		 ) ORDER BY activation,kind,position,id LIMIT ? OFFSET ?`, id, id, limit+1, offset)
		if err != nil {
			return err
		}
		type ref struct{ kind, key, activation, node, session string }
		refs := []ref{}
		for rows.Next() {
			var ref ref
			if err := rows.Scan(&ref.kind, &ref.key, &ref.activation, &ref.node, &ref.session); err != nil {
				rows.Close()
				return err
			}
			refs = append(refs, ref)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		more := len(refs) > limit
		if more {
			refs = refs[:limit]
		}
		items := []GraphRequestProjection{}
		bytes := 0
		for _, ref := range refs {
			item := GraphRequestProjection{RunID: id, GraphID: run.GraphID, NodeID: ref.node, NodeName: snapshot.Graph.Definition.Nodes[ref.node].Name, ActivationID: ref.activation, SessionID: ref.session, Kind: ref.kind}
			if item.NodeName == "" {
				item.NodeName = item.NodeID
			}
			if ref.kind == "permission" {
				var permission Permission
				if err := decodeSQLiteRecord(st.ctx, tx, "pending_permissions", ref.key, 2<<20, &permission); err != nil {
					return err
				}
				item.Permission, item.RequestID = &permission, permission.ID
			} else {
				var question QuestionRequest
				if err := decodeSQLiteRecord(st.ctx, tx, "pending_questions", ref.key, 2<<20, &question); err != nil {
					return err
				}
				item.Question, item.RequestID = &question, question.ID
			}
			encoded, _ := json.Marshal(item)
			if bytes+len(encoded) > 2<<20 && len(items) > 0 {
				more = true
				break
			}
			items = append(items, item)
			bytes += len(encoded)
		}
		result["requests"], result["requestsHasMore"], result["requestsNextOffset"] = items, more, offset+len(items)
		return nil
	})
	if err != nil {
		sqlHTTPError(w, err)
		return
	}
	respond(w, 200, result)
}
func (a *app) sqlGraphContentHTTP(w http.ResponseWriter, r *http.Request) {
	args := map[string]string{"domain": r.URL.Query().Get("domain"), "key": r.URL.Query().Get("key"), "digest": r.URL.Query().Get("digest"), "offset": r.URL.Query().Get("offset")}
	raw, _ := json.Marshal(args)
	value, err := a.readSQLGraphTool(r.Context(), r.PathValue("id"), "graph_record_content", raw)
	if errors.Is(err, errSQLiteContentChanged) {
		fail(w, 409, err.Error())
		return
	}
	if err != nil {
		sqlHTTPError(w, err)
		return
	}
	respond(w, 200, value)
}
func (a *app) getSQLGraphNodeActivity(w http.ResponseWriter, r *http.Request) {
	limit, err := sqlPageLimit(r, 50)
	if err != nil {
		sqlHTTPError(w, err)
		return
	}
	eventLimit := 50
	if raw := r.URL.Query().Get("eventLimit"); raw != "" {
		eventLimit, err = strconv.Atoi(raw)
		if err != nil || eventLimit < 1 || eventLimit > 50 {
			fail(w, 400, "Invalid event limit.")
			return
		}
	}
	offset, err := sqlOffset(r)
	if err != nil {
		sqlHTTPError(w, err)
		return
	}
	eventOffset := 0
	if raw := r.URL.Query().Get("eventOffset"); raw != "" {
		eventOffset, err = strconv.Atoi(raw)
		if err != nil || eventOffset < 0 {
			fail(w, 400, "Invalid event offset.")
			return
		}
	}
	result := map[string]any{}
	err = a.store.readSnapshot(r.Context(), func(tx *sql.Tx) error {
		st := &sqliteSessionTx{ctx: r.Context(), tx: tx}
		s, err := st.graphHTTPMain(r.PathValue("id"))
		if err != nil {
			return err
		}
		run, err := st.graphRun(s.ID, r.PathValue("runId"))
		if err != nil {
			return err
		}
		var snapshot GraphSnapshot
		if err := decodeSQLiteRecord(st.ctx, tx, "graph_snapshots", sqliteOwnedKey(run.ID, ""), maxStreamRecordBytes, &snapshot); err != nil {
			return err
		}
		nodeID := r.PathValue("nodeId")
		node, ok := snapshot.Graph.Definition.Nodes[nodeID]
		if !ok || node.Type == "" {
			return sql.ErrNoRows
		}
		rows, err := tx.QueryContext(st.ctx, `SELECT id,x_occurrence,status FROM data_graph_activations WHERE x_runId=? AND x_nodeId=? ORDER BY length(x_occurrence),x_occurrence LIMIT ? OFFSET ?`, run.ID, nodeID, limit+1, offset)
		if err != nil {
			return err
		}
		items := []map[string]string{}
		more := false
		for rows.Next() {
			var id, occurrence, status string
			if err := rows.Scan(&id, &occurrence, &status); err != nil {
				rows.Close()
				return err
			}
			if len(items) == limit {
				more = true
				break
			}
			items = append(items, map[string]string{"id": id, "occurrence": occurrence, "status": status})
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, item := range items {
			x, err := st.graphActivation(item["id"])
			if err != nil {
				return err
			}
			reason, err := st.graphRetryReason(run, x)
			if err != nil {
				return err
			}
			if reason != "" {
				item["retryReason"] = reason
			}
		}
		result = map[string]any{"runActive": graphRunActive(run.Status), "activations": items, "activation": nil, "hasMore": more, "nextOffset": offset + len(items), "capabilities": snapshot.Capabilities[nodeID]}
		id := r.URL.Query().Get("activationId")
		if id == "" {
			err = tx.QueryRowContext(st.ctx, `SELECT id FROM data_graph_activations WHERE x_runId=? AND x_nodeId=? ORDER BY length(x_occurrence) DESC,x_occurrence DESC LIMIT 1`, run.ID, nodeID).Scan(&id)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
		}
		x, err := st.graphActivation(id)
		if err != nil {
			return err
		}
		if x.RunID != run.ID || x.NodeID != nodeID {
			return sql.ErrNoRows
		}
		evidence, err := st.graphEvidenceActivation(x)
		if err != nil {
			return err
		}
		eventCount, err := st.graphEvidenceCount(evidence.ID)
		if err != nil {
			return err
		}
		if r.URL.Query().Get("eventOffset") == "" {
			eventOffset = max(0, eventCount-eventLimit)
		}
		refs, eventMore, err := st.graphEvidenceRefs([]string{evidence.ID}, eventOffset, eventLimit, false)
		if err != nil {
			return err
		}
		events := []any{}
		budget := int64(2 << 20)
		for _, ref := range refs {
			value, used, err := st.graphPageRecord(ref.domain, ref.key, budget)
			if err != nil {
				return err
			}
			events = append(events, value)
			budget -= used
		}
		reason, err := st.graphRetryReason(run, x)
		if err != nil {
			return err
		}
		result["activation"] = map[string]any{"id": x.ID, "occurrence": sqliteRevision(x.Occurrence), "status": x.Status, "input": x.Input, "output": x.Output, "submission": x.Submission, "events": events, "error": x.Error, "retryReason": reason, "reusedFromActivationId": x.ReusedFromActivationID, "commandExitCode": x.CommandExitCode, "commandResult": x.CommandResult, "commandTruncated": x.CommandTruncated, "createdAt": x.CreatedAt, "updatedAt": x.UpdatedAt, "hasMore": eventMore, "offset": eventOffset, "nextOffset": eventOffset + len(events), "hasEarlier": eventOffset > 0, "previousOffset": max(0, eventOffset-eventLimit), "total": eventCount}
		previous, err := st.graphPreviousAttempt(run, x)
		if err != nil {
			return err
		}
		if previous != nil {
			result["previousAttempt"] = map[string]string{"runId": previous.RunID, "activationId": previous.ID}
		}
		return nil
	})
	if err != nil {
		sqlHTTPError(w, err)
		return
	}
	respond(w, 200, result)
}
