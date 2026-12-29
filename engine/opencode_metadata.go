package main

import (
	"errors"
	"strings"
)

// Only inspect native error fields. Transport and invalid-request alone also
// cover transient failures and context limits.
func openCodeCyberPolicy(value any) bool {
	m := object(value)
	for _, field := range []map[string]any{m, object(m["data"]), object(m["error"]), object(m["metadata"])} {
		if strings.EqualFold(str(field, "code"), "cyber_policy") {
			return true
		}
	}
	text := strings.ToLower(strings.TrimSpace(humanError(value)))
	return text == "cyber_policy" || strings.Contains(text, "cyber_policy:") || strings.Contains(text, "this content was flagged for possible cybersecurity risk")
}

func (p *adapter) stopBlockedGraphNotification(value any) error {
	if p.subagent || p.turn == nil || p.turn.graphNotificationID == "" || !openCodeCyberPolicy(value) {
		return nil
	}
	// Persist before native shutdown: restart recovery requeues delivering notices.
	p.app.mu.Lock()
	defer p.app.mu.Unlock()
	err := p.app.settleGraphNotificationLocked(p.turn.graphNotificationID, GraphAdapterResult{Outcome: "failed", Error: errGraphNotificationPolicy})
	return errors.Join(errGraphNotificationPolicy, err)
}

func compactOpenCodeTokens(value any) map[string]any {
	tokens := object(value)
	cache := object(tokens["cache"])
	return map[string]any{"input": tokens["input"], "output": tokens["output"], "reasoning": tokens["reasoning"], "cache": map[string]any{"read": cache["read"], "write": cache["write"]}}
}

func compactOpenCodeInfo(info map[string]any) map[string]any {
	result := map[string]any{}
	for _, key := range []string{"id", "sessionID", "parentID", "role", "providerID", "modelID", "variant", "finish"} {
		result[key] = info[key]
	}
	times := object(info["time"])
	result["time"] = map[string]any{"created": times["created"], "completed": times["completed"]}
	result["tokens"] = compactOpenCodeTokens(info["tokens"])
	result["summary"] = truth(info, "summary")
	if info["error"] != nil {
		failure := map[string]any{"name": str(object(info["error"]), "name"), "message": humanError(info["error"])}
		if openCodeCyberPolicy(info["error"]) {
			failure["code"] = "cyber_policy"
		}
		result["error"] = failure
	}
	return result
}
