package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
)

func withoutMentions(text string, value any) string {
	if value == nil {
		return text
	}
	// Persisted event data and freshly accepted messages have different Go types.
	var mentions []Mention
	data, _ := json.Marshal(value)
	if json.Unmarshal(data, &mentions) != nil {
		return text
	}
	units := utf16.Encode([]rune(text))
	for _, m := range mentions {
		if m.Start >= 0 && m.Start < m.End && m.End <= len(units) {
			clear(units[m.Start:m.End])
		}
	}
	return string(utf16.Decode(units))
}

var (
	searchBlockPrefix = regexp.MustCompile(`^ {0,3}(?:#{1,6}|>|[-+*]|\d+\.)[ \t]+`)
	searchInline      = regexp.MustCompile("`[^`]+`" + `|!?\[[^\]]*\]\([^)]*\)|<[/!a-zA-Z][^>]*>|\\[[:punct:]]|\*\*[^*]+\*\*|\*[^*]+\*|\b__[^_]+__\b|\b_[^_]+_\b|~~[^~]+~~|&[a-zA-Z0-9#]+;`)
)

// shortcut: project common Markdown for unloaded messages; rendered text is
// authoritative in the client. Use a full GFM parser if dialects expand.
func markdownSearchText(text string) string {
	lines := strings.Split(text, "\n")
	fence := ""
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
				lines[i], fence = "", ""
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fence = trimmed[:len(trimmed)-len(strings.TrimLeft(trimmed, trimmed[:1]))]
			lines[i] = ""
			continue
		}
		if !strings.ContainsAny(line, "#>`*~_[<&\\+-.") {
			continue
		}
		line = searchBlockPrefix.ReplaceAllString(line, "")
		lines[i] = searchInline.ReplaceAllStringFunc(line, func(token string) string {
			switch token[0] {
			case '[', '!':
				return token[strings.IndexByte(token, '[')+1 : strings.IndexByte(token, ']')]
			case '<':
				if strings.Contains(token, "://") || strings.Contains(token, "@") {
					return token[1 : len(token)-1]
				}
				return ""
			case '&':
				return html.UnescapeString(token)
			case '\\':
				return token[1:]
			default:
				return strings.Trim(token, token[:1])
			}
		})
	}
	return strings.Join(lines, "\n")
}

type conversationHit struct {
	ID    string `json:"id"`
	Index int64  `json:"index,string"`
	Count int    `json:"count"`
}

type conversationResults struct {
	SessionID string            `json:"sessionId"`
	Revision  string            `json:"revision"`
	Matches   []conversationHit `json:"matches"`
	Total     int               `json:"total"`
}

func (result *conversationResults) add(index int64, e Event, query string) {
	if e.Data["reverted"] == true {
		return
	}
	text := e.Text
	switch e.Type {
	case "assistant":
		text = markdownSearchText(text)
	case "user", "agent_prompt":
		text = withoutMentions(text, e.Data["mentions"])
	default:
		return
	}
	if count := strings.Count(strings.ToLower(text), query); count > 0 {
		result.Matches = append(result.Matches, conversationHit{e.ID, index, count})
		result.Total += count
	}
}

func (s *sqliteStore) searchConversation(ctx context.Context, id, query string) (conversationResults, error) {
	result := conversationResults{SessionID: id, Matches: []conversationHit{}}
	query = strings.ToLower(query)
	err := s.readSnapshot(ctx, func(tx *sql.Tx) error {
		var session Session
		if err := decodeSQLiteRecord(ctx, tx, "sessions", id, 1<<20, &session); err != nil {
			return err
		}
		if session.Role == sessionRoleSubagent || session.GraphRunID != "" {
			return sql.ErrNoRows
		}
		if err := tx.QueryRowContext(ctx, `SELECT value FROM store_meta WHERE key='revision'`).Scan(&result.Revision); err != nil {
			return err
		}
		// Incoming consultations are activity, outgoing continuations are visible.
		incoming := map[string]bool{}
		rows, err := tx.QueryContext(ctx, `SELECT id,position,kind FROM data_session_events
			WHERE owner_id=? AND kind IN ('consultation','assistant','user','agent_prompt')
			ORDER BY kind='consultation' DESC,position`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var key, kind string
			var index int64
			if err := rows.Scan(&key, &index, &kind); err != nil {
				return err
			}
			e, err := readSQLiteEventMetadata(ctx, tx, key)
			if err != nil {
				return err
			}
			if kind == "consultation" {
				if e.Data["to"] == id {
					incoming[str(e.Data, "requestId")] = true
				}
				continue
			}
			if e.ConsultationID != "" && incoming[e.ConsultationID] || e.Data["reverted"] == true {
				continue
			}
			reader, err := readSQLiteEventText(ctx, tx, key)
			if err != nil {
				return err
			}
			var text strings.Builder
			if _, err := io.Copy(&text, reader); err != nil {
				return err
			}
			e.Text = text.String()
			result.add(index, e, query)
		}
		return rows.Err()
	})
	return result, err
}

func (a *app) searchConversation(w http.ResponseWriter, r *http.Request) {
	query := strings.ToLower(r.URL.Query().Get("q"))
	if strings.TrimSpace(query) == "" || strings.ContainsRune(query, 0) {
		fail(w, 400, "Enter a search term.")
		return
	}
	id := r.PathValue("id")
	if a.store != nil {
		result, err := a.store.searchConversation(r.Context(), id, query)
		if err != nil {
			sqlHTTPError(w, err)
			return
		}
		respond(w, 200, result)
		return
	}
	a.mu.Lock()
	s := a.state.session(id)
	if s == nil || s.Role == sessionRoleSubagent || s.GraphRunID != "" {
		a.mu.Unlock()
		fail(w, 404, "Conversation not found.")
		return
	}
	events := append([]Event(nil), s.Events...)
	result := conversationResults{SessionID: id, Matches: []conversationHit{}, Revision: strconv.FormatUint(a.state.GraphRevision, 10)}
	a.mu.Unlock()
	incoming := map[string]bool{}
	for _, e := range events {
		if e.Type == "consultation" && e.Data["to"] == id {
			incoming[str(e.Data, "requestId")] = true
		}
	}
	for i, e := range events {
		if r.Context().Err() != nil {
			return
		}
		if e.ConsultationID == "" || !incoming[e.ConsultationID] {
			result.add(int64(i), e, query)
		}
	}
	respond(w, 200, result)
}
