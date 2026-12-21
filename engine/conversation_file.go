package main

import (
	"bytes"
	"database/sql"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxViewerFileBytes = 1 << 20

func (a *app) conversationFile(w http.ResponseWriter, r *http.Request) {
	var root string
	if a.store != nil {
		_, directory, err := a.readSQLConversation(r.Context(), r.PathValue("id"))
		if err != nil {
			sqlHTTPError(w, err)
			return
		}
		root = directory
	} else {
		a.mu.Lock()
		root, _ = a.state.conversationDirectory(a.state.session(r.PathValue("id")))
		a.mu.Unlock()
	}
	if root == "" {
		fail(w, 404, "Conversation directory unavailable.")
		return
	}
	path := r.URL.Query().Get("path")
	if filepath.IsAbs(path) {
		if rel, err := filepath.Rel(root, path); err == nil && filepath.IsLocal(rel) {
			path = filepath.ToSlash(rel)
		} else if a.linkedOpenCodePlan(r, path) {
			root, path = filepath.Join(os.TempDir(), "opencode"), filepath.Base(path)
		} else {
			fail(w, 403, "This file is outside the conversation directory.")
			return
		}
	}
	text, err := readViewerFile(root, path)
	if err != nil {
		sqlHTTPError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respond(w, 200, map[string]string{"text": text})
}

// Only an explicit link in this conversation may open a temporary OpenCode plan.
func (a *app) linkedOpenCodePlan(r *http.Request, path string) bool {
	owner, id := r.PathValue("id"), r.URL.Query().Get("eventId")
	dir := filepath.Join(os.TempDir(), "opencode")
	name, err := filepath.Rel(dir, path)
	if id == "" || err != nil || filepath.ToSlash(filepath.Clean(path)) != path || name != filepath.Base(name) || !validRelativePath(name) || !strings.EqualFold(filepath.Ext(name), ".md") {
		return false
	}
	var e Event
	if a.store != nil {
		err = a.store.readSnapshot(r.Context(), func(tx *sql.Tx) error {
			st := &sqliteSessionTx{ctx: r.Context(), tx: tx}
			e, _, err = st.eventByID(owner, id)
			return err
		})
		if err != nil {
			return false
		}
	} else {
		a.mu.Lock()
		if s := a.state.session(owner); s != nil {
			for _, candidate := range s.Events {
				if candidate.ID == id {
					e = candidate
					break
				}
			}
		}
		a.mu.Unlock()
	}
	if e.Type != "assistant" || e.Data["harness"] != "opencode" {
		return false
	}
	text := strings.ReplaceAll(filepath.ToSlash(e.Text), "](file:///", "](")
	if !strings.Contains(text, "]("+path+")") && !strings.Contains(text, "]("+(&url.URL{Path: path}).EscapedPath()+")") {
		return false
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	info, err = os.Lstat(filepath.Join(dir, name))
	return err == nil && info.Mode().IsRegular()
}

func readViewerFile(root, path string) (string, error) {
	if !validRelativePath(path) {
		return "", controlError(400, "Use a relative file path inside the conversation directory.")
	}
	fs, err := os.OpenRoot(root)
	if err != nil {
		return "", controlError(404, "Conversation directory unavailable.")
	}
	defer fs.Close()
	name := filepath.FromSlash(path)
	info, err := fs.Stat(name)
	if err != nil {
		return "", controlError(404, "File not found inside the conversation directory.")
	}
	if !info.Mode().IsRegular() {
		return "", controlError(400, "Choose a regular text file.")
	}
	f, err := fs.Open(name)
	if err != nil {
		return "", controlError(404, "File cannot be opened inside the conversation directory.")
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", controlError(400, "Choose a regular text file.")
	}
	if info.Size() > maxViewerFileBytes {
		return "", controlError(413, "File exceeds the reader's 1 MiB limit.")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxViewerFileBytes+1))
	if err != nil {
		return "", controlError(400, "Could not read file. Click the link to retry.")
	}
	if len(data) > maxViewerFileBytes {
		return "", controlError(413, "File exceeds the reader's 1 MiB limit.")
	}
	if !utf8.Valid(data) || bytes.IndexFunc(data, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' && r != '\f' }) >= 0 {
		return "", controlError(415, "The reader supports UTF-8 text files only.")
	}
	return string(data), nil
}
