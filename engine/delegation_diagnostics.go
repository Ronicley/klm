package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
)

type DelegationTransportFailure struct {
	BatchID      string `json:"batchId,omitempty"`
	NativeCallID string `json:"nativeCallId,omitempty"`
	Phase        string `json:"phase"`
	Name         string `json:"name"`
	Message      string `json:"message"`
}

// Preserve the first failure before native interruption replaces it with a generic aborted tool result.
func (c *delegationExecution) recordTransportFailure(failure DelegationTransportFailure) error {
	switch failure.Phase {
	case "klm/delegation/ready", "klm/delegation/gate", "klm/delegation/admit", "klm/delegation/prepared", "klm/delegation/wait", "execute", "handshake", "gate":
	default:
		return errors.New("Invalid delegation failure phase.")
	}
	if !delegationText(failure.Message, 2048) || !delegationText(failure.Name, 80) {
		return errors.New("Invalid delegation failure description.")
	}
	switch failure.Name {
	case "Error", "TimeoutError", "AbortError", "TypeError":
	default:
		failure.Name = "Error"
	}
	a, p := c.parent.app, c.parent
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.runs[p.id] != p.turn || c.closed {
		return errors.New("Delegation failure owner is inactive.")
	}
	if c.transportFailure != nil {
		return nil
	}
	if failure.BatchID != "" {
		var owned bool
		err := a.store.readSnapshot(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM data_delegation_calls c JOIN data_delegation_batches b ON b.id=c.owner_id WHERE b.id=? AND b.x_parentSessionId=? AND c.x_parentTurnId=? AND c.x_callId=?)`, failure.BatchID, p.id, c.parentTurnID, failure.NativeCallID).Scan(&owned)
		})
		if err != nil {
			return err
		}
		if !owned {
			return errors.New("Delegation failure does not match an admitted native call.")
		}
	}
	if p.bridge != nil {
		for _, secret := range []string{p.bridge.token, p.bridge.libraryToken, p.bridge.url, p.bridge.libraryURL} {
			if secret != "" {
				failure.Message = strings.ReplaceAll(failure.Message, secret, "[redacted]")
			}
		}
	}
	c.transportFailure = fmt.Errorf("Native delegation %s failed (%s): %s", failure.Phase, failure.Name, failure.Message)
	log.Printf("session=%s batch=%s: %v", p.id, failure.BatchID, c.transportFailure)
	return a.persistSQLLocked(ctx, func(st *sqliteSessionTx) error {
		e := event("error", c.transportFailure.Error())
		e.Title, e.Status = "Subagent delegation failed", "error"
		e.Data = map[string]any{"harness": p.harness, "delegationFailure": failure, "parentTurnId": c.parentTurnID}
		_, err := st.appendEvent(p.id, e)
		return err
	})
}
