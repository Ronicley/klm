package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/png"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func respond(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(value)
}

func fail(w http.ResponseWriter, code int, text string) {
	respond(w, code, map[string]string{"error": text})
}

func decode(w http.ResponseWriter, r *http.Request, value any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 512<<10)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(value); err != nil {
		fail(w, http.StatusBadRequest, "Invalid JSON request body or body too large.")
		return false
	}
	if err := d.Decode(&struct{}{}); err != io.EOF {
		fail(w, http.StatusBadRequest, "Expected one JSON object.")
		return false
	}
	return true
}

func loopbackHost(hostport string) bool {
	host := hostport
	if strings.HasPrefix(hostport, "[") && strings.HasSuffix(hostport, "]") {
		host = hostport[1 : len(hostport)-1]
	} else if strings.Contains(hostport, ":") {
		var err error
		host, _, err = net.SplitHostPort(hostport)
		if err != nil {
			return false
		}
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (a *app) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/auth/pair", a.redeemClient)
	mux.HandleFunc("GET /api/auth/session", func(w http.ResponseWriter, r *http.Request) {
		respond(w, 200, map[string]string{"clientId": clientIdentity(r)})
	})
	mux.HandleFunc("GET /api/auth/devices", a.connectedClients)
	mux.HandleFunc("DELETE /api/auth/devices/{clientId}", a.revokeClient)
	mux.HandleFunc("DELETE /api/auth/devices", a.revokeClient)
	mux.HandleFunc("GET /api/settings/access", a.getEngineAccessSettings)
	mux.HandleFunc("PATCH /api/settings/access", a.updateEngineAccessSettings)
	mux.HandleFunc("POST /api/engine/restart", a.restartEngineHTTP)
	a.harnessRoutes(mux)
	a.libraryRoutes(mux)
	a.automationRoutes(mux)
	a.activityBoardRoutes(mux)
	mux.HandleFunc("GET /api/health", a.health)
	mux.HandleFunc("GET /api/version", a.getVersion)
	mux.HandleFunc("GET /api/state", a.getState)
	mux.HandleFunc("GET /api/metrics/sessions", a.sessionMetrics)
	mux.HandleFunc("GET /api/metrics/sessions/{id}/executions", a.sessionExecutions)
	mux.HandleFunc("GET /api/opencode/settings", a.getOpenCodeSettings)
	mux.HandleFunc("PATCH /api/opencode/settings", a.updateOpenCodeSettings)
	if a.store != nil {
		mux.HandleFunc("POST /api/sessions/{id}/content-downloads", a.createContentDownload)
		mux.HandleFunc("POST /api/sessions/{id}/export-downloads", a.createSessionExportDownload)
		mux.HandleFunc("GET /api/content-downloads/{ticket}", a.consumeContentDownload)
		mux.HandleFunc("GET /api/activity/sessions", a.sqlSessionActivity)
		mux.HandleFunc("GET /api/activity/requests", a.sqlRequestAlerts)
		mux.HandleFunc("GET /api/projects/{id}/sessions", a.projectSQLSessions)
		mux.HandleFunc("GET /api/projects/{id}/topics", a.projectSQLTopics)
		mux.HandleFunc("GET /api/projects/{id}/topics/{topicId}", a.getSQLTopic)
		mux.HandleFunc("GET /api/sessions/{id}", a.chatSessionHandler(a.getSQLSession))
		mux.HandleFunc("GET /api/sessions/{id}/content", a.chatSessionHandler(a.sqlEventContent))
		mux.HandleFunc("GET /api/sessions/{id}/pending", a.chatSessionHandler(a.sqlPendingPage))
		mux.HandleFunc("GET /api/sessions/{id}/graph/content", a.sqlGraphContentHTTP)
	}
	mux.HandleFunc("GET /api/analytics", a.getAnalytics)
	mux.HandleFunc("GET /api/transcription/settings", a.getTranscriptionSettings)
	mux.HandleFunc("PATCH /api/transcription/settings", a.updateTranscriptionSettings)
	mux.HandleFunc("POST /api/transcriptions", a.transcribe)
	mux.HandleFunc("GET /api/speech/settings", a.getSpeechSettings)
	mux.HandleFunc("PATCH /api/speech/settings", a.updateSpeechSettings)
	mux.HandleFunc("POST /api/speech", a.synthesizeSpeech)
	mux.HandleFunc("POST /api/projects", a.createProject)
	mux.HandleFunc("PATCH /api/projects/{id}", a.updateProject)
	mux.HandleFunc("DELETE /api/projects/{id}", a.removeProject)
	mux.HandleFunc("GET /api/projects/{id}/webhooks", a.listWebhooks)
	mux.HandleFunc("POST /api/projects/{id}/webhooks", a.createWebhook)
	mux.HandleFunc("PATCH /api/projects/{id}/webhooks/{webhookId}", a.patchWebhook)
	mux.HandleFunc("DELETE /api/projects/{id}/webhooks/{webhookId}", a.deleteWebhook)
	mux.HandleFunc("GET /api/projects/{id}/webhooks/{webhookId}/events", a.listWebhookEvents)
	mux.HandleFunc("GET /api/projects/{id}/webhooks/{webhookId}/events/{eventId}", a.getWebhookEvent)
	mux.HandleFunc("GET /api/projects/{id}/webhook-events", a.listWebhookReleases)
	mux.HandleFunc("POST /api/webhooks/github/{webhookId}", a.receiveGithubWebhook)
	mux.HandleFunc("GET /api/activity/github", a.listGithubActivity)
	mux.HandleFunc("GET /api/activity/github/catalog", a.getGithubActivityCatalog)
	mux.HandleFunc("GET /api/activity/github/bookmarks", a.getGithubActivityBookmarks)
	mux.HandleFunc("GET /api/activity/github/{eventId}", a.getGithubActivity)
	mux.HandleFunc("POST /api/projects/{id}/folders", a.createFolder)
	mux.HandleFunc("PATCH /api/projects/{id}/folders", a.patchFolder)
	mux.HandleFunc("PATCH /api/projects/{id}/topics/{topicId}", a.patchTopic)
	mux.HandleFunc("POST /api/projects/{id}/topics", a.createTopic)
	mux.HandleFunc("GET /api/projects/{id}/paths", a.projectPaths)
	mux.HandleFunc("GET /api/projects/{id}/authoring", a.authoring)
	a.registerAgentRoutes(mux)
	a.delegationRoutes(mux)
	mux.HandleFunc("GET /api/projects/{id}/models/{harness}", a.projectModels)
	mux.HandleFunc("POST /api/projects/{id}/agents", a.saveAgent)
	mux.HandleFunc("PATCH /api/projects/{id}/agents/{item}", a.saveAgent)
	mux.HandleFunc("DELETE /api/projects/{id}/agents/{item}", a.deleteAgent)
	mux.HandleFunc("POST /api/projects/{id}/graph-drafts", a.createGraphDraft)
	mux.HandleFunc("POST /api/projects/{id}/graph-imports/preview", a.previewGraphImport)
	mux.HandleFunc("POST /api/projects/{id}/graph-imports", a.importGraph)
	mux.HandleFunc("POST /api/projects/{id}/graphs/{item}", a.saveGraph)
	mux.HandleFunc("PATCH /api/projects/{id}/graphs/{item}", a.patchGraph)
	mux.HandleFunc("DELETE /api/projects/{id}/graphs/{item}", a.deleteGraph)
	mux.HandleFunc("POST /api/projects/{id}/graphs/{item}/layout", a.saveGraphLayout)
	mux.HandleFunc("POST /api/sessions", a.createSession)
	mux.HandleFunc("POST /api/general-session", a.generalConversation)
	mux.HandleFunc("GET /api/sessions/{id}/graph", a.getConversationGraph)
	mux.HandleFunc("POST /api/sessions/{id}/graph/runs/{runId}/{control}", a.controlGraphRun)
	mux.HandleFunc("GET /api/sessions/{id}/graph/runs/{runId}/nodes/{nodeId}/activity", a.getGraphNodeActivity)
	mux.HandleFunc("POST /api/sessions/{id}/graph/runs/{runId}/nodes/{nodeId}/retry", a.retryGraphNode)
	mux.HandleFunc("PATCH /api/sessions/{id}/graph", a.selectConversationGraph)
	mux.HandleFunc("GET /api/sessions/{id}/files/{fileID}", a.chatSessionHandler(a.chatFileContent))
	mux.HandleFunc("GET /api/sessions/{id}/file", a.chatSessionHandler(a.conversationFile))
	mux.HandleFunc("GET /api/images/{imageID}", a.getStoredImage)
	mux.HandleFunc("GET /api/graph-runs/{runID}", a.getGraphRun)
	mux.HandleFunc("POST /api/sessions/{id}/graph/runs/{runId}/review", a.reviewGraphResult)
	mux.HandleFunc("POST /api/sessions/{id}/side", a.chatSessionHandler(a.sideConversation))
	mux.HandleFunc("PATCH /api/sessions/{id}/harness", a.chatSessionHandler(a.sideHarness))
	mux.HandleFunc("POST /api/sessions/{id}/consultations/{requestID}/cancel", a.chatSessionHandler(a.cancelConsultation))
	mux.HandleFunc("PATCH /api/sessions/{id}", a.chatSessionHandler(a.patchSession))
	mux.HandleFunc("DELETE /api/sessions/{id}", a.deleteSession)
	mux.HandleFunc("GET /api/sessions/{id}/models", a.getModels)
	mux.HandleFunc("GET /api/sessions/{id}/metadata", a.chatSessionHandler(a.getSessionMetadata))
	mux.HandleFunc("PATCH /api/sessions/{id}/settings", a.chatSessionHandler(a.updateModelSettings))
	mux.HandleFunc("GET /api/sessions/{id}/quota", a.getQuota)
	mux.HandleFunc("POST /api/sessions/{id}/messages", a.chatSessionHandler(a.message))
	mux.HandleFunc("POST /api/sessions/{id}/queue/{messageID}/send", a.chatSessionHandler(a.changeQueuedMessage))
	mux.HandleFunc("DELETE /api/sessions/{id}/queue/{messageID}", a.chatSessionHandler(a.changeQueuedMessage))
	mux.HandleFunc("GET /api/sessions/{id}/history", a.chatSessionHandler(a.history))
	mux.HandleFunc("GET /api/sessions/{id}/search", a.chatSessionHandler(a.searchConversation))
	mux.HandleFunc("GET /api/sessions/{id}/export", a.chatSessionHandler(a.exportSession))
	mux.HandleFunc("GET /api/sessions/{id}/events", a.chatSessionHandler(a.events))
	mux.HandleFunc("GET /api/updates", a.updates)
	mux.HandleFunc("PATCH /api/sessions/{id}/events/{eventID}", a.chatSessionHandler(a.patchEvent))
	mux.HandleFunc("POST /api/sessions/{id}/events/{eventID}/revert", a.chatSessionHandler(a.revertEvent))
	mux.HandleFunc("POST /api/sessions/{id}/stop", a.chatSessionHandler(a.stop))
	mux.HandleFunc("POST /api/sessions/{id}/permissions/{permissionID}", a.permissionDecision)
	mux.HandleFunc("PATCH /api/sessions/{id}/permissions", a.chatSessionHandler(a.updatePermissionSettings))
	mux.HandleFunc("GET /api/permission-rules", a.permissionRules)
	mux.HandleFunc("DELETE /api/permission-rules/{ruleID}", a.deletePermissionRule)
	mux.HandleFunc("POST /api/sessions/{id}/questions/{questionID}/reply", a.answerQuestion)
	mux.HandleFunc("POST /api/dialogs/directory", a.directory)
	mux.HandleFunc("GET /api/filesystem/roots", a.filesystemRoots)
	mux.HandleFunc("GET /api/filesystem/directories", a.filesystemDirectories)
	mux.HandleFunc("POST /api/filesystem/directories", a.createFilesystemDirectory)
	mux.HandleFunc("PATCH /api/filesystem/directories", a.renameFilesystemDirectory)
	mux.HandleFunc("DELETE /api/filesystem/directories", a.deleteFilesystemDirectory)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { fail(w, 404, "Endpoint not found.") })
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if a.store != nil {
			_, pattern := mux.Handler(r)
			if identity := r.Header.Get("X-KLM-Engine-ID"); identity != "" && r.URL.Path != "/api/state" && r.URL.Path != "/api/health" && r.URL.Path != "/api/version" && !strings.HasPrefix(r.URL.Path, "/api/auth/") && pattern != "POST /api/webhooks/github/{webhookId}" && pattern != "GET /api/library/mcp/oauth/callback" {
				var current string
				if err := a.store.readers.QueryRowContext(r.Context(), `SELECT value FROM store_meta WHERE key='database_id'`).Scan(&current); err != nil {
					sqlHTTPError(w, err)
					return
				}
				if current != identity {
					fail(w, 409, "Engine identity changed. Reload the workspace before continuing.")
					return
				}
			}
			if pattern != "POST /api/webhooks/github/{webhookId}" && !strings.HasPrefix(r.URL.Path, "/api/auth/") && r.URL.Path != "/api/health" && r.URL.Path != "/api/version" && r.URL.Path != "/api/library/mcp/oauth/callback" && r.Header.Get("X-KLM-Read-Contract") != sqliteReadContract && r.URL.Query().Get("contract") != sqliteReadContract {
				fail(w, 426, "Update the client to use this engine's storage contract.")
				return
			}
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			_, pattern := mux.Handler(r)
			// Signed ingress owns its raw-body/media/admission validation.
			if pattern == "POST /api/webhooks/github/{webhookId}" {
				mux.ServeHTTP(w, r)
				return
			}
			webhookDelete := pattern == "DELETE /api/projects/{id}/webhooks/{webhookId}"
			transcriptionUpload := r.Method == http.MethodPost && r.URL.Path == "/api/transcriptions"
			messageUpload := r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/sessions/") && strings.HasSuffix(r.URL.Path, "/messages")
			kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if (!transcriptionUpload && !webhookDelete && (err != nil || (kind != "application/json" && !(messageUpload && kind == "multipart/form-data")))) ||
				(transcriptionUpload && (err != nil || kind != "multipart/form-data")) {
				if transcriptionUpload {
					fail(w, 415, "Transcriptions require multipart/form-data.")
				} else {
					fail(w, 415, "Mutations require Content-Type: application/json.")
				}
				return
			}
			a.mu.Lock()
			blocked := a.closing || a.storageErr != nil
			a.mu.Unlock()
			if blocked {
				fail(w, 503, "Engine is shutting down or state persistence has failed.")
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
	if a.clientAuth == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fail(w, 503, "Client authentication is unavailable.") })
	}
	return a.clientAuth.protect(mux, handler)
}

func (a *app) health(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	if a.storageErr != nil {
		err := a.storageErr
		a.mu.Unlock()
		fail(w, 503, err.Error())
		return
	}
	activeGraphs := 0
	if a.store != nil {
		running := len(a.runs)
		a.mu.Unlock()
		count, err := a.sqlHealth(r.Context())
		if err != nil {
			sqlHTTPError(w, err)
			return
		}
		respond(w, 200, map[string]any{"status": "ok", "version": 2, "contract": sqliteReadContract, "runningSessions": running, "activeGraphRuns": count})
		return
	}
	for _, run := range a.state.GraphRuns {
		if graphRunActive(run.Status) {
			activeGraphs++
		}
	}
	response := map[string]any{"status": "ok", "version": 2, "runningSessions": len(a.runs), "activeGraphRuns": activeGraphs}
	a.mu.Unlock()
	respond(w, 200, response)
}

func (a *app) getState(w http.ResponseWriter, r *http.Request) {
	if a.store != nil {
		a.getSQLState(w, r)
		return
	}
	a.mu.Lock()
	projects := []Project{}
	sessions := []SessionSummary{}
	visible := map[string]bool{}
	for _, project := range a.state.Projects {
		if !project.Removed {
			projects = append(projects, project)
			visible[project.ID] = true
		}
	}
	for _, session := range a.state.Sessions {
		if visible[session.ProjectID] && session.GraphRunID == "" {
			sessions = append(sessions, *a.sessionSummaryLocked(session.ID))
		}
	}
	state := struct {
		Projects          []Project        `json:"projects"`
		Sessions          []SessionSummary `json:"sessions"`
		Harnesses         []Harness        `json:"harnesses"`
		Revision          uint64           `json:"revision"`
		DeletedSessionIDs []string         `json:"deletedSessionIds"`
	}{projects, sessions, a.harnesses, a.state.GraphRevision, a.state.deletedSessionIDs()}
	a.mu.Unlock()
	respond(w, 200, state)
}

func cleanLabel(value string, max int) (string, bool) {
	value = strings.TrimSpace(value)
	return value, value != "" && utf8.ValidString(value) && utf8.RuneCountInString(value) <= max &&
		strings.IndexFunc(value, unicode.IsControl) == -1
}

func existingDirectory(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("Folder must be an absolute existing directory.")
	}
	path = filepath.Clean(path)
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return "", errors.New("Folder must be an absolute existing directory.")
	}
	return path, nil
}

func validIcon(icon string) bool {
	if icon == "" {
		return true
	}
	const prefix = "data:image/png;base64,"
	if len(icon) > 128<<10 || !strings.HasPrefix(icon, prefix) {
		return false
	}
	b, err := base64.StdEncoding.Strict().DecodeString(strings.TrimPrefix(icon, prefix))
	if err != nil {
		return false
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width > 1024 || cfg.Height > 1024 {
		return false
	}
	_, err = png.Decode(bytes.NewReader(b))
	return err == nil
}

type listPosition struct {
	BeforeID string `json:"beforeId"`
}

func moveProjectBefore(projects []Project, id, beforeID string) []Project {
	index := -1
	for i := range projects {
		if projects[i].ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return projects
	}
	moved := projects[index]
	projects = append(projects[:index], projects[index+1:]...)
	insert := len(projects)
	if beforeID != "" {
		for i := range projects {
			if projects[i].ID == beforeID {
				insert = i
				break
			}
		}
	}
	projects = append(projects, Project{})
	copy(projects[insert+1:], projects[insert:])
	projects[insert] = moved
	return projects
}

func moveStringBefore(values []string, value, before string) []string {
	index := -1
	for i := range values {
		if values[i] == value {
			index = i
			break
		}
	}
	if index < 0 {
		return values
	}
	moved := values[index]
	values = append(values[:index], values[index+1:]...)
	insert := len(values)
	if before != "" {
		for i := range values {
			if values[i] == before {
				insert = i
				break
			}
		}
	}
	values = append(values, "")
	copy(values[insert+1:], values[insert:])
	values[insert] = moved
	return values
}

func moveSessionBefore(sessions []Session, id, beforeID string) []Session {
	index := -1
	for i := range sessions {
		if sessions[i].ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return sessions
	}
	moved := sessions[index]
	sessions = append(sessions[:index], sessions[index+1:]...)
	insert := len(sessions)
	if beforeID != "" {
		for i := range sessions {
			if sessions[i].ID == beforeID {
				insert = i
				break
			}
		}
	}
	sessions = append(sessions, Session{})
	copy(sessions[insert+1:], sessions[insert:])
	sessions[insert] = moved
	return sessions
}

func (a *app) createProject(w http.ResponseWriter, r *http.Request) {
	var body struct{ Name, Folder, Icon string }
	if !decode(w, r, &body) {
		return
	}
	p, err := prepareProject(body.Name, body.Folder, body.Icon)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	if a.store != nil {
		a.mu.Lock()
		registered, _, err := a.registerSQLProjectLocked(r.Context(), p, false, "")
		a.mu.Unlock()
		if err != nil {
			sqlHTTPError(w, err)
			return
		}
		respond(w, 201, projectSQLView(registered))
		return
	}
	a.mu.Lock()
	var previous *Project
	for i := range a.state.Projects {
		candidate := &a.state.Projects[i]
		if candidate.Removed && sameProjectFolder(candidate.Folder, p.Folder) {
			previous = candidate
			break
		}
	}
	p, err = a.registerProjectLocked(p, previous)
	a.mu.Unlock()
	if err != nil {
		fail(w, 503, err.Error())
		return
	}
	respond(w, 201, p)
}

func (a *app) updateProject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name     *string       `json:"name"`
		Icon     *string       `json:"icon"`
		Position *listPosition `json:"position"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Name == nil && body.Icon == nil && body.Position == nil {
		fail(w, 400, "Provide a project name, icon, or position to update.")
		return
	}
	if body.Name != nil {
		name, ok := cleanLabel(*body.Name, 60)
		if !ok {
			fail(w, 400, "Project name must contain 1 to 60 characters.")
			return
		}
		body.Name = &name
	}
	if body.Icon != nil && !validIcon(*body.Icon) {
		fail(w, 400, "Icon must be a PNG data URL, at most 128 KiB and 1024 by 1024 pixels.")
		return
	}
	if a.store != nil {
		var before *string
		if body.Position != nil {
			before = &body.Position.BeforeID
		}
		var p Project
		a.mu.Lock()
		err := a.writeSQLLocked(r.Context(), func(st *sqliteSessionTx) error {
			var err error
			p, err = st.patchProject(r.PathValue("id"), body.Name, body.Icon, before)
			return err
		})
		a.mu.Unlock()
		if err != nil {
			sqlHTTPError(w, err)
			return
		}
		respond(w, 200, projectSQLView(p))
		return
	}
	a.mu.Lock()
	id := r.PathValue("id")
	if p := a.state.project(id); p == nil || p.Removed {
		a.mu.Unlock()
		fail(w, 404, "Project not found.")
		return
	}
	if body.Position != nil && body.Position.BeforeID != "" {
		before := a.state.project(body.Position.BeforeID)
		if before == nil || before.Removed {
			a.mu.Unlock()
			fail(w, 400, "Position target must be an existing project.")
			return
		}
	}
	if err := a.commitLocked(func(d *diskState) {
		p := d.project(id)
		if body.Name != nil {
			p.Name = *body.Name
		}
		if body.Icon != nil {
			p.Icon = *body.Icon
		}
		if body.Position != nil && body.Position.BeforeID != id {
			d.Projects = moveProjectBefore(d.Projects, id, body.Position.BeforeID)
		}
	}); err != nil {
		a.mu.Unlock()
		fail(w, 503, err.Error())
		return
	}
	response := *a.state.project(id)
	a.mu.Unlock()
	respond(w, 200, response)
}

func (a *app) removeProject(w http.ResponseWriter, r *http.Request) {
	if a.store != nil {
		a.mu.Lock()
		err := a.removeSQLProjectLocked(r.Context(), r.PathValue("id"))
		a.mu.Unlock()
		if err != nil {
			sqlHTTPError(w, err)
			return
		}
		respond(w, 200, map[string]bool{"removed": true})
		return
	}
	a.mu.Lock()
	id := r.PathValue("id")
	p := a.state.project(id)
	if p == nil {
		a.mu.Unlock()
		fail(w, 404, "Project not found.")
		return
	}
	for _, session := range a.state.Sessions {
		if session.ProjectID == id && a.runs[session.ID] != nil {
			a.mu.Unlock()
			fail(w, 409, "Stop running sessions before removing this project.")
			return
		}
	}
	for _, run := range a.state.GraphRuns {
		if run.ProjectID == id && graphRunActive(run.Status) {
			a.mu.Unlock()
			fail(w, 409, "Project has an active graph run.")
			return
		}
	}
	if !p.Removed {
		if err := a.commitLocked(func(d *diskState) {
			d.project(id).Removed = true
			for connectionID, c := range d.ActivityBoardConnections {
				if c.ProjectID == id {
					s := d.ActivityBoardSync[connectionID]
					s.Stale = true
					d.ActivityBoardSync[connectionID] = s
				}
			}
			d.ActivityBoardConfig.Projection++
		}); err != nil {
			a.mu.Unlock()
			fail(w, 503, err.Error())
			return
		}
	}
	a.mu.Unlock()
	respond(w, 200, map[string]bool{"removed": true})
}

func (a *app) createFolder(w http.ResponseWriter, r *http.Request) {
	fail(w, 410, "Visual folders were replaced by topics assigned during a conversation.")
	return
}

func (a *app) patchFolder(w http.ResponseWriter, r *http.Request) {
	fail(w, 410, "Visual folders were replaced by topics. Use the topic controls.")
	return
}

func folderArchived(p *Project, name string) bool {
	if p == nil {
		return false
	}
	for _, folder := range p.ArchivedFolders {
		if folder == name {
			return true
		}
	}
	return false
}

func workspace(p *Project, name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" || name == "Ungrouped" {
		return "Ungrouped", true
	}
	for _, f := range p.Folders {
		if f == name && !folderArchived(p, f) {
			return f, true
		}
	}
	return "", false
}

func (a *app) createSession(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ProjectID      string                `json:"projectId"`
		TopicID        string                `json:"topicId"`
		Title          string                `json:"title"`
		Workspace      string                `json:"workspace"`
		Harness        string                `json:"harness"`
		Model          string                `json:"model"`
		Effort         string                `json:"effort"`
		Agent          string                `json:"agent"`
		AgentSourceUID string                `json:"agentSourceUid"`
		AgentRevision  string                `json:"agentRevision"`
		AgentOverrides *AgentConfigOverrides `json:"agentOverrides"`
	}
	if !decode(w, r, &body) {
		return
	}
	title, ok := cleanLabel(body.Title, 200)
	if !ok {
		fail(w, 400, "Session title must contain 1 to 200 characters.")
		return
	}
	model := strings.TrimSpace(body.Model)
	if body.Agent != "" {
		if body.Workspace != "" && body.Workspace != "Ungrouped" {
			fail(w, 400, "Omit workspace. Use topicId.")
			return
		}
		id, err := a.createManualAgentSession(r.Context(), body.ProjectID, title, body.TopicID, body.Harness, body.Model, body.Effort, body.Agent, body.AgentSourceUID, body.AgentRevision, body.AgentOverrides)
		if err != nil {
			agentHTTPError(w, err)
			return
		}
		a.respondSQLSession(w, r, id, 201)
		return
	}
	if model != "" {
		if _, ok := cleanLabel(model, 200); !ok || strings.HasPrefix(model, "-") {
			fail(w, 400, "Invalid model identifier.")
			return
		}
	}
	if a.store != nil {
		if body.Workspace != "" && body.Workspace != "Ungrouped" {
			fail(w, 400, "Omit workspace. Use topicId to choose an existing topic.")
			return
		}
		a.mu.Lock()
		if _, ok := a.binaries[body.Harness]; !ok {
			a.mu.Unlock()
			fail(w, 400, "Harness is unknown or not installed.")
			return
		}
		s := newTopLevelSession(body.ProjectID, title, "Ungrouped", body.Harness, model, body.Effort)
		s.TopicID = body.TopicID
		err := a.writeSQLLocked(r.Context(), func(st *sqliteSessionTx) error { return st.createSession(s, a.dir) })
		a.mu.Unlock()
		if err != nil {
			sqlHTTPError(w, err)
			return
		}
		a.respondSQLSession(w, r, s.ID, 201)
		return
	}
	a.mu.Lock()
	p := a.state.project(body.ProjectID)
	if p == nil || p.Removed {
		a.mu.Unlock()
		fail(w, 404, "Project not found.")
		return
	}
	group := "Ungrouped"
	if body.Workspace != "" && body.Workspace != "Ungrouped" {
		a.mu.Unlock()
		fail(w, 400, "Omit workspace. Use topicId to choose an existing topic.")
		return
	}
	if body.TopicID != "" {
		if topic := p.topic(body.TopicID); topic == nil || topic.Archived {
			a.mu.Unlock()
			fail(w, 400, "Choose an existing active topic in the same project.")
			return
		}
	}
	if _, ok := a.binaries[body.Harness]; !ok {
		a.mu.Unlock()
		fail(w, 400, "Harness is unknown or not installed.")
		return
	}
	s := newTopLevelSession(p.ID, title, group, body.Harness, model, "")
	s.TopicID = body.TopicID
	if err := a.commitLocked(func(d *diskState) {
		a.appendTopLevelSession(d, s)
	}); err != nil {
		a.mu.Unlock()
		fail(w, 503, err.Error())
		return
	}
	response := a.currentSessionUpdateLocked(s.ID)
	a.mu.Unlock()
	respond(w, 201, response)
}

func (a *app) patchSession(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title     *string `json:"title"`
		TopicID   *string `json:"topicId"`
		Workspace *string `json:"workspace"`
		Archived  *bool   `json:"archived"`
		Position  *struct {
			Workspace string `json:"workspace"`
			BeforeID  string `json:"beforeId"`
		} `json:"position"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Workspace != nil || body.Position != nil {
		fail(w, 400, "Legacy folder and session-order overrides are not supported. Use topicId to change topic.")
		return
	}
	if body.Title == nil && body.Archived == nil && body.TopicID == nil {
		fail(w, 400, "Provide title, archived or topicId.")
		return
	}
	if a.store != nil {
		a.mu.Lock()
		err := a.writeSQLLocked(r.Context(), func(st *sqliteSessionTx) error {
			return st.patchSessionLabels(r.PathValue("id"), body.Title, body.TopicID, body.Archived, nil)
		})
		a.mu.Unlock()
		if err != nil {
			sqlHTTPError(w, err)
			return
		}
		a.respondSQLSession(w, r, r.PathValue("id"), 200)
		return
	}
	a.mu.Lock()
	s := a.state.session(r.PathValue("id"))
	if s == nil {
		a.mu.Unlock()
		fail(w, 404, "Session not found.")
		return
	}
	if body.TopicID != nil {
		if body.Archived != nil {
			a.mu.Unlock()
			fail(w, 400, "Move and archive/restore the session in separate requests.")
			return
		}
		if err := validateSessionTopicMove(&a.state, s, *body.TopicID); err != nil {
			a.mu.Unlock()
			failSessionControl(w, err)
			return
		}
	}
	if err := sessionArchiveLabels(&a.state, s, body.Archived, nil); err != nil {
		a.mu.Unlock()
		failSessionControl(w, err)
		return
	}
	if s.Role == sessionRoleGeneralAgent {
		a.mu.Unlock()
		fail(w, 400, "The general conversation cannot be renamed, moved, reordered or archived.")
		return
	}
	title, group, err := sessionLabels(&a.state, s, body.Title, nil)
	if err != nil {
		a.mu.Unlock()
		failSessionControl(w, err)
		return
	}
	id := s.ID
	if err := a.commitLocked(func(d *diskState) {
		applySessionLabels(d, id, title, group, body.Archived, nil)
		if body.TopicID != nil {
			d.session(id).TopicID = *body.TopicID
		}
	}); err != nil {
		a.mu.Unlock()
		fail(w, 503, err.Error())
		return
	}
	response := a.currentSessionUpdateLocked(id)
	a.mu.Unlock()
	respond(w, 200, response)
}

func (a *app) patchEvent(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Favorite *bool `json:"favorite"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Favorite == nil {
		fail(w, 400, "Provide favorite to update the message.")
		return
	}
	if a.store != nil {
		a.patchSQLFavorite(w, r, *body.Favorite)
		return
	}
	a.mu.Lock()
	s := a.state.session(r.PathValue("id"))
	if s == nil {
		a.mu.Unlock()
		fail(w, 404, "Session not found.")
		return
	}
	eventID := r.PathValue("eventID")
	index := -1
	for i := range s.Events {
		if s.Events[i].ID == eventID {
			index = i
			break
		}
	}
	if index < 0 || s.Events[index].Type != "assistant" {
		a.mu.Unlock()
		fail(w, 404, "Assistant message not found.")
		return
	}
	if status := s.Events[index].Status; status != "" && status != "completed" {
		a.mu.Unlock()
		fail(w, 409, "Only completed responses can be favorited.")
		return
	}
	id := s.ID
	if err := a.commitLocked(func(d *diskState) {
		session := d.session(id)
		e := session.Events[index]
		e.Favorite = *body.Favorite
		d.setEvent(session, index, e)
		session.UpdatedAt = now()
	}); err != nil {
		a.mu.Unlock()
		fail(w, 503, err.Error())
		return
	}
	response := a.state.session(id).Events[index]
	a.mu.Unlock()
	respond(w, 200, response)
}

func (a *app) revertEvent(w http.ResponseWriter, r *http.Request) {
	if a.store != nil {
		a.revertSQLEvent(w, r)
		return
	}
	var body struct {
		Text *string `json:"text"`
	}
	if !decode(w, r, &body) {
		return
	}
	a.mu.Lock()
	id, eventID := r.PathValue("id"), r.PathValue("eventID")
	s := a.state.session(id)
	if s == nil {
		a.mu.Unlock()
		fail(w, 404, "Session not found.")
		return
	}
	if a.runs[id] != nil || s.Status == "running" {
		a.mu.Unlock()
		fail(w, 409, "Stop the current turn before reverting a message.")
		return
	}
	index := -1
	for i := range s.Events {
		if s.Events[i].ID == eventID {
			index = i
			break
		}
	}
	if index < 0 {
		a.mu.Unlock()
		fail(w, 404, "Message not found.")
		return
	}
	if s.Events[index].Data != nil && s.Events[index].Data["reverted"] == true {
		a.mu.Unlock()
		fail(w, 409, "Message is already reverted.")
		return
	}
	edited := body.Text != nil
	if edited {
		if s.Events[index].Type != "user" && s.Events[index].Type != "agent_prompt" {
			a.mu.Unlock()
			fail(w, 400, "Only user messages can be edited before continuing.")
			return
		}
		if strings.TrimSpace(*body.Text) == "" || len(*body.Text) > 128<<10 || !utf8.ValidString(*body.Text) || strings.ContainsRune(*body.Text, 0) {
			a.mu.Unlock()
			fail(w, 400, "Edited text must be UTF-8, at most 128 KiB, without NUL characters.")
			return
		}
	}
	folder, available := a.state.conversationDirectory(s)
	if !available {
		a.mu.Unlock()
		fail(w, 404, "Project not found.")
		return
	}
	messageID := newID()
	var editedQueue QueuedMessage
	var editedPayload submission
	if edited {
		var err error
		editedQueue, err = editedMessageMetadata(s.Events[index], *body.Text)
		if err != nil {
			a.mu.Unlock()
			fail(w, 400, err.Error())
			return
		}
		editedQueue.ID = messageID
		imageIDs := []string{}
		for _, image := range editedQueue.Images {
			imageIDs = append(imageIDs, image.ID)
		}
		images, _, err := a.prepareStoredImagesLocked(id, imageIDs, editedQueue.Files)
		if err != nil {
			a.mu.Unlock()
			fail(w, 400, err.Error())
			return
		}
		harness, stamp := s.Harness, s.UpdatedAt
		a.mu.Unlock()
		editedPayload, err = a.prepareEditedMessage(r.Context(), id, folder, harness, editedQueue)
		a.mu.Lock()
		s = a.state.session(id)
		if err != nil {
			a.mu.Unlock()
			fail(w, 400, err.Error())
			return
		}
		if s == nil || s.UpdatedAt != stamp || a.runs[id] != nil || s.Harness != harness || r.Context().Err() != nil {
			a.mu.Unlock()
			fail(w, 409, "Conversation changed while preparing the edit. Retry.")
			return
		}
		editedPayload.Images = append(editedPayload.Images, images...)
		editedPayload.Text, err = a.focusedPrompt(s, *body.Text, editedQueue.Sources)
		if err == nil {
			err = validateSubmissionSize(editedPayload, harness)
		}
		if err != nil {
			a.mu.Unlock()
			fail(w, 400, err.Error())
			return
		}
	}
	nativePath := filepath.Join(a.dir, "sessions", id+".jsonl")
	if s.Harness == "pi" {
		nativePath = filepath.Join(a.dir, "sessions", id+"-"+newID()+".jsonl")
	}
	if err := a.commitLocked(func(d *diskState) {
		next := d.session(id)
		for _, q := range next.Queue {
			delete(d.QueuePayloads, q.ID)
			delete(d.AcceptedMessages, id+"/"+q.ID)
		}
		next.Queue = nil
		for i := index; i < len(next.Events); i++ {
			e := next.Events[i]
			data := map[string]any{}
			for key, value := range e.Data {
				data[key] = value
			}
			data["reverted"] = true
			e.Data = data
			d.setEvent(next, i, e)
		}
		delete(d.Native, id)
		d.Native[id] = nativeSession{Path: nativePath}
		next.ResolvedModel, next.ResolvedEffort, next.Usage = "", "", nil
		if edited {
			next.Queue = append(next.Queue, editedQueue)
			if d.QueuePayloads == nil {
				d.QueuePayloads = map[string]queuedPayload{}
			}
			d.QueuePayloads[messageID] = queuedPayload{Submission: editedPayload, Harness: next.Harness, Directory: folder}
		}
		next.Status, next.Permissions, next.Questions, next.UpdatedAt = "idle", nil, nil, now()
	}); err != nil {
		a.mu.Unlock()
		fail(w, 503, err.Error())
		return
	}
	a.scheduleMessagesLocked()
	response := a.currentSessionUpdateLocked(id)
	a.mu.Unlock()
	respond(w, 200, response)
}

func (a *app) message(w http.ResponseWriter, r *http.Request) {
	var submissionStopVersion uint64
	if a.store == nil {
		a.mu.Lock()
		initial := a.state.session(r.PathValue("id"))
		if initial == nil {
			a.mu.Unlock()
			fail(w, 404, "Session not found.")
			return
		}
		submissionStopVersion = a.stopVersions[initial.ID]
		a.mu.Unlock()
	}
	var body messageBody
	files, uploadDir, decoded := a.decodeMessage(w, r, &body)
	if !decoded {
		return
	}
	retainFiles := false
	defer func() {
		if !retainFiles && uploadDir != "" {
			_ = os.RemoveAll(uploadDir)
		}
	}()
	if body.Mode == "" {
		body.Mode = "steer"
	}
	if body.Mode != "queue" && body.Mode != "steer" && body.Mode != "interrupt" {
		fail(w, 400, "Message mode must be queue, steer or interrupt.")
		return
	}
	if body.ClientID != "" && (len(body.ClientID) > 128 || strings.IndexFunc(body.ClientID, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-')
	}) != -1) {
		fail(w, 400, "Invalid message identity.")
		return
	}
	if (strings.TrimSpace(body.Text) == "" && len(files) == 0 && len(body.Images) == 0) || len(body.Text) > 128<<10 || !utf8.ValidString(body.Text) || strings.ContainsRune(body.Text, 0) {
		fail(w, 400, "Provide text or files; text must be UTF-8, at most 128 KiB, without NUL characters.")
		return
	}
	if a.store != nil {
		identity := body.ClientID
		if identity == "" {
			identity = newID()
		}
		if len(body.Images) > 0 {
			fail(w, 409, "Reselect image attachments before sending this message.")
			return
		}
		retained, err := a.admitSQLMessage(r, r.PathValue("id"), identity, body.Text, body.Mode, body.Sources, body.Mentions, files)
		retainFiles = retained
		if err != nil {
			sqlHTTPError(w, err)
			return
		}
		a.respondSQLSession(w, r, r.PathValue("id"), 202)
		return
	}
	a.mu.Lock()
	s := a.state.session(r.PathValue("id"))
	if s == nil {
		a.mu.Unlock()
		fail(w, 404, "Session not found.")
		return
	}
	// The fingerprint covers user intent (including uploaded bytes), not mutable
	// project reference contents or generated upload paths.
	// This check precedes expensive preparation and repeats under the accept lock.
	identity := body.ClientID
	if identity == "" {
		identity = newID()
	}
	fingerprint := chatFileFingerprint(messageFingerprint(body.Text, body.Mode, body.Sources, body.Mentions, body.Images...), files)
	if previous, ok := a.state.AcceptedMessages[s.ID+"/"+identity]; ok {
		if previous != fingerprint {
			a.mu.Unlock()
			fail(w, 409, "Message identity already belongs to different content.")
			return
		}
		response := a.currentSessionUpdateLocked(s.ID)
		a.mu.Unlock()
		respond(w, 202, response)
		return
	}
	if body.ClientID != "" && a.messageIdentityInUseLocked(identity) {
		a.mu.Unlock()
		fail(w, 409, "Message identity is already in use.")
		return
	}
	if _, available := a.state.conversationDirectory(s); !available {
		a.mu.Unlock()
		fail(w, 404, "Project not found.")
		return
	}
	if a.state.conversationArchived(s) {
		a.mu.Unlock()
		fail(w, 409, "Restore the conversation and its topic before sending messages.")
		return
	}
	if a.closing {
		a.mu.Unlock()
		fail(w, 503, "Engine is shutting down.")
		return
	}

	_, ok := a.binaries[s.Harness]
	if !ok {
		a.mu.Unlock()
		fail(w, 400, "Harness is not installed.")
		return
	}
	id, projectID, harness := s.ID, s.ProjectID, s.Harness
	stopVersion := submissionStopVersion
	folder, _ := a.state.conversationDirectory(s)
	if s.Role == sessionRoleGeneralAgent && len(body.Mentions) > 0 {
		a.mu.Unlock()
		fail(w, 400, "Project file references are unavailable in the general conversation.")
		return
	}
	a.mu.Unlock()
	// Filesystem I/O never holds the application mutex. Recheck ownership and
	// turn state after preparation, before accepting a durable user message.
	cwd, err := existingDirectory(folder)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	payload, err := prepareMentions(r.Context(), cwd, harness, body.Text, body.Mentions)
	if err == nil {
		err = prepareChatFiles(&payload, files)
	}
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	a.mu.Lock()
	s = a.state.session(id)
	if previous, ok := a.state.AcceptedMessages[id+"/"+identity]; ok {
		if previous != fingerprint {
			a.mu.Unlock()
			fail(w, 409, "Message identity already belongs to different content.")
			return
		}
		response := a.currentSessionUpdateLocked(id)
		a.mu.Unlock()
		respond(w, 202, response)
		return
	}
	if body.ClientID != "" && a.messageIdentityInUseLocked(identity) {
		a.mu.Unlock()
		fail(w, 409, "Message identity is already in use.")
		return
	}
	if t := a.runs[id]; t != nil && t.ctx.Err() != nil {
		a.mu.Unlock()
		fail(w, 409, "Execution is still stopping. Retry the message when ready.")
		return
	}
	if a.stopVersions[id] != stopVersion {
		a.mu.Unlock()
		fail(w, 409, "Message preparation interrupted by Stop. Send it again when ready.")
		return
	}
	currentFolder, available := a.state.conversationDirectory(s)
	if a.state.conversationArchived(s) {
		a.mu.Unlock()
		fail(w, 409, "Restore the conversation and its topic before sending messages.")
		return
	}
	if s == nil || !available || s.ProjectID != projectID || currentFolder != folder || s.Harness != harness {
		a.mu.Unlock()
		fail(w, 409, "Conversation or project changed. Retry the message.")
		return
	}
	if a.closing || a.storageErr != nil || r.Context().Err() != nil {
		a.mu.Unlock()
		fail(w, 503, "Submission interrupted or engine unavailable. Retry the message.")
		return
	}
	legacyImages, imageMetadata, err := a.prepareStoredImagesLocked(id, body.Images, files)
	if err != nil {
		a.mu.Unlock()
		fail(w, 400, err.Error())
		return
	}
	payload.Images = append(payload.Images, legacyImages...)

	prompt, err := a.focusedPrompt(s, body.Text, body.Sources)
	if err != nil {
		a.mu.Unlock()
		fail(w, 400, err.Error())
		return
	}
	if strings.TrimSpace(prompt) == "" && (len(files) > 0 || len(body.Images) > 0) {
		prompt = "User attached files."
	}
	guidance, err := conversationGuidance(s)
	// Queue payloads may wait behind another turn that assigns a topic. Keep
	// their saved guidance static; execute injects current topic metadata.
	if s.Role != sessionRoleGeneralAgent {
		guidance, err = sessionCollaborationPrompt()
	}
	if err != nil {
		a.mu.Unlock()
		fail(w, 503, err.Error())
		return
	}
	payload.Text = guidance + "\n\n" + prompt
	if err := validateSubmissionSize(payload, harness); err != nil {
		a.mu.Unlock()
		fail(w, 400, err.Error())
		return
	}
	payload.Text = prompt
	if len(s.Queue) >= 32 {
		a.mu.Unlock()
		fail(w, 409, "Message queue is full. Remove a pending message first.")
		return
	}
	mode, status := body.Mode, "queued"
	if a.state.activeAutomation(id) != nil {
		if mode != "steer" {
			a.mu.Unlock()
			fail(w, 409, "Only steering is available during an automation run.")
			return
		}
	}
	if mode == "steer" {
		status = "steering"
	}
	q := QueuedMessage{ID: identity, Text: body.Text, Mode: mode, Status: status, Sources: body.Sources, Mentions: body.Mentions, Files: files, Images: imageMetadata}
	if mode == "steer" {
		inputs := []submission{}
		for _, pending := range steeringMessages(s) {
			inputs = append(inputs, a.state.QueuePayloads[pending.ID].Submission)
		}
		inputs = append(inputs, payload)
		batch := combineSubmissions(inputs)
		batch.Text = guidance + "\n\n" + batch.Text
		if err := validateSubmissionSize(batch, harness); err != nil {
			a.mu.Unlock()
			fail(w, 400, "Pending steering messages exceed the batch transport limit. Reduce the message or attachments.")
			return
		}
	}
	if err := a.commitLocked(func(d *diskState) {
		for _, image := range imageMetadata {
			stored := d.Images[image.ID]
			stored.Accepted = true
			d.Images[image.ID] = stored
		}
		if d.AcceptedMessages == nil {
			d.AcceptedMessages = map[string]string{}
		}
		d.AcceptedMessages[id+"/"+identity] = fingerprint
		next := d.session(id)
		if next.Role == sessionRoleGeneralAgent {
			next.HarnessLocked = true
		}
		next.Queue = append(next.Queue, q)
		next.UpdatedAt = now()
		if d.QueuePayloads == nil {
			d.QueuePayloads = map[string]queuedPayload{}
		}
		d.QueuePayloads[q.ID] = queuedPayload{Submission: payload, Harness: harness, Directory: folder}
		if mode == "interrupt" {
			prepareMessageInterrupt(d, id, q.ID, a.runs[id] != nil)
		}
	}); err != nil {
		// A journal sync failure can still leave a recoverable accepted frame.
		// Keep its files rather than destroy data referenced after restart.
		retainFiles = a.storageErr != nil
		a.mu.Unlock()
		fail(w, 503, err.Error())
		return
	}
	retainFiles = true
	if mode == "interrupt" {
		a.interruptForMessageLocked(id, q.ID)
	}
	a.wakeSteeringLocked(id)
	a.scheduleMessagesLocked()
	response := a.currentSessionUpdateLocked(id)
	a.mu.Unlock()
	respond(w, 202, response)
}

func (a *app) stop(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		AutomationRunID string `json:"automationRunId"`
	}
	if !decode(w, r, &body) {
		return
	}
	if a.store != nil {
		a.mu.Lock()
		err := a.confirmSQLAutomationStopLocked(r.Context(), id, body.AutomationRunID)
		var t *turn
		if err == nil {
			t, err = a.stopSQLSessionLocked(id, nil)
		}
		a.mu.Unlock()
		if err == nil {
			err = waitSessionStop(r.Context(), t)
		}
		if err != nil {
			sqlHTTPError(w, err)
			return
		}
		a.respondSQLSession(w, r, id, 200)
		return
	}
	a.mu.Lock()
	if run := a.state.activeAutomation(id); run != nil {
		if body.AutomationRunID != run.ID {
			a.mu.Unlock()
			fail(w, 409, "Confirm stopping this automation run first.")
			return
		}
		if err := a.commitLocked(func(d *diskState) { d.automationRun(run.ID).StopRequested = true }); err != nil {
			a.mu.Unlock()
			fail(w, 503, err.Error())
			return
		}
	} else if body.AutomationRunID != "" {
		a.mu.Unlock()
		fail(w, 409, "This automation run has already ended. Refresh the conversation before stopping it.")
		return
	}
	t, err := a.stopSessionLocked(id, nil)
	a.mu.Unlock()
	if err == nil {
		err = waitSessionStop(r.Context(), t)
	}
	if err != nil {
		failSessionControl(w, err)
		return
	}
	a.mu.Lock()
	s := a.currentSessionUpdateLocked(id)
	err = a.storageErr
	a.mu.Unlock()
	if err != nil {
		failSessionControl(w, err)
		return
	}
	respond(w, 200, s)
}

// Caller holds app.mu. Cancellation precedes persistence, even on write failure.
func (a *app) stopSessionLocked(id string, origin *SpawnOrigin) (*turn, error) {
	if a.store != nil {
		return a.stopSQLSessionLocked(id, origin)
	}
	if r := a.state.activeAutomation(id); r != nil && !r.StopRequested {
		return nil, controlError(409, "Confirm stopping the automation run in its conversation first.")
	}
	if a.state.session(id) == nil {
		return nil, controlError(404, "Session not found.")
	}
	if a.stopVersions == nil {
		a.stopVersions = map[string]uint64{}
	}
	a.stopVersions[id]++
	t := a.runs[id]
	// Cancellation must not depend on a successful history/queue write.
	if t != nil {
		t.restartMessageID = "" // Explicit Stop cancels a pending Send now continuation.
		t.metricsStopReason = "stop"
		t.cancel()
	}
	if err := a.commitLocked(func(d *diskState) {
		s := d.session(id)
		for i := range s.Queue {
			if s.Queue[i].Status == "queued" || s.Queue[i].Status == "steering" || s.Queue[i].Status == "interrupting" {
				s.Queue[i].Status, s.Queue[i].Error = "paused", "Execution stopped. Send queued messages when ready."
			}
		}
		appendSessionControl(s, "Session stop requested", origin, nil)
	}); err != nil {
		return t, err
	}
	if err := a.cancelLinkedLocked(id); err != nil {
		return t, err
	}
	if t == nil && a.state.activeAutomation(id) != nil {
		ctx, cancel := context.WithCancel(a.ctx)
		cancel()
		t = &turn{ctx: ctx, cancel: cancel, done: make(chan struct{})}
		a.runs[id] = t
		runtime := a.runtimes[id]
		runID := a.state.activeAutomation(id).ID
		a.wg.Add(1)
		go func(t *turn) {
			defer a.wg.Done()
			if runtime != nil {
				t.stopErr = runtime.shutdown()
			}
			a.mu.Lock()
			defer a.mu.Unlock()
			if t.stopErr == nil {
				_ = a.commitLocked(func(d *diskState) {
					finishAutomation(d, d.automationRun(runID), "interrupted_by_user", "Stopped by user.")
				})
			}
			delete(a.runs, id)
			close(t.done)
			a.scheduleLinkedLocked()
		}(t)
	}
	return t, nil
}

func waitSessionStop(ctx context.Context, t *turn) error {
	if t != nil {
		select {
		case <-t.done:
		case <-ctx.Done():
			return controlError(504, "Cancellation was requested; its final state is uncertain. Read session state before retrying.")
		case <-time.After(20 * time.Second):
			return controlError(504, "Cancellation is still in progress. Read session state before retrying.")
		}
		if t.stopErr != nil {
			return controlError(503, "Could not confirm all session processes stopped: "+t.stopErr.Error())
		}
	}
	return nil
}

func (a *app) events(w http.ResponseWriter, r *http.Request) {
	if a.store != nil {
		copy := r.Clone(r.Context())
		u := *r.URL
		query := u.Query()
		query.Set("scope", "conversation")
		query.Set("id", r.PathValue("id"))
		u.RawQuery = query.Encode()
		copy.URL = &u
		a.scopedSQLUpdates(w, copy)
		return
	}
	id := r.PathValue("id")
	ch := make(chan struct{}, 1)
	since, resumable := parseEventRevision(r)
	a.mu.Lock()
	update := a.sessionUpdateLocked(id, since, !resumable)
	if update == nil {
		a.mu.Unlock()
		fail(w, 404, "Session not found.")
		return
	}
	if a.listeners[id] == nil {
		a.listeners[id] = map[chan struct{}]bool{}
	}
	a.listeners[id][ch] = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.listeners[id], ch)
		if len(a.listeners[id]) == 0 {
			delete(a.listeners, id)
		}
		a.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	send := func(update *SessionUpdate) error {
		_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
		b, err := json.Marshal(update)
		if err != nil {
			return err
		}
		prefix := []byte("id: " + strconv.FormatUint(update.Revision, 10) + "\ndata: ")
		if _, err := w.Write(append(append(prefix, b...), '\n', '\n')); err != nil {
			return err
		}
		return controller.Flush()
	}
	if send(update) != nil {
		return
	}
	since = update.Revision
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ch:
			a.mu.Lock()
			update = a.sessionUpdateLocked(id, since, false)
			a.mu.Unlock()
			if update == nil || send(update) != nil {
				return
			}
			since = update.Revision
		case <-heartbeat.C:
			_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
				return
			}
			if controller.Flush() != nil {
				return
			}
		}
	}
}

// Node sessions expose their request reply routes, but are not independent chats.
func (a *app) chatSessionHandler(handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.store != nil {
			s, err := a.store.readSessionMeta(r.Context(), r.PathValue("id"))
			if err != nil {
				sqlHTTPError(w, err)
				return
			}
			if s.GraphRunID != "" || s.Role == sessionRoleSubagent && r.Method != http.MethodGet {
				fail(w, 404, "Conversation not found.")
				return
			}
			if s.Role == sessionRoleSubagent {
				if err := a.validateGraphChildRead(r.Context(), s.ID); err != nil {
					sqlHTTPError(w, err)
					return
				}
			}
			if s.ProjectID != "" {
				p, err := a.store.readProjectMeta(r.Context(), s.ProjectID)
				if err != nil {
					sqlHTTPError(w, err)
					return
				}
				if p.Removed {
					fail(w, 404, "Project not found.")
					return
				}
			}
			handler(w, r)
			return
		}
		a.mu.Lock()
		s := a.state.session(r.PathValue("id"))
		private := s != nil && s.GraphRunID != ""
		readOnly := s != nil && s.Role == sessionRoleSubagent && r.Method != http.MethodGet
		a.mu.Unlock()
		if private || readOnly {
			fail(w, 404, "Conversation not found.")
			return
		}
		handler(w, r)
	}
}

func (a *app) getConversationGraph(w http.ResponseWriter, r *http.Request) {
	if a.store != nil {
		a.getSQLConversationGraph(w, r)
		return
	}
	a.mu.Lock()
	s := a.state.session(r.PathValue("id"))
	if s == nil || s.Role == sessionRoleGeneralAgent || s.ParentID != "" || s.GraphRunID != "" {
		a.mu.Unlock()
		fail(w, 404, "Main conversation not found.")
		return
	}
	projection := a.state.graphProjection(s.ID)
	a.mu.Unlock()
	respond(w, 200, projection)
}

func (a *app) selectConversationGraph(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SelectedGraphID *string `json:"selectedGraphId"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.SelectedGraphID == nil {
		fail(w, 400, "Provide selectedGraphId; use an empty string for None.")
		return
	}
	id := r.PathValue("id")
	if err := a.changeConversationGraph(r.Context(), id, *body.SelectedGraphID); err != nil {
		failSessionControl(w, err)
		return
	}
	if a.store != nil {
		a.getSQLConversationGraph(w, r)
		return
	}
	a.mu.Lock()
	projection := a.state.graphProjection(id)
	a.mu.Unlock()
	respond(w, 200, projection)
}

type GraphRunSummary struct {
	ID             string          `json:"id"`
	ActivityID     string          `json:"activityId"`
	ConversationID string          `json:"conversationId"`
	GraphID        string          `json:"graphId"`
	Status         string          `json:"status"`
	Active         bool            `json:"active"`
	Revision       uint64          `json:"revision"`
	Result         *GraphRunResult `json:"result"`
	CreatedAt      string          `json:"createdAt"`
	EndedAt        string          `json:"endedAt,omitempty"`
}

func (a *app) getGraphRun(w http.ResponseWriter, r *http.Request) {
	if a.store != nil {
		a.getSQLGraphRun(w, r)
		return
	}
	a.mu.Lock()
	run := a.state.graphRun(r.PathValue("runID"))
	if run == nil {
		a.mu.Unlock()
		fail(w, 404, "Graph run not found.")
		return
	}
	response := GraphRunSummary{ID: run.ID, ActivityID: run.ActivityID, ConversationID: run.ConversationID, GraphID: run.GraphID, Status: run.Status, Active: graphRunActive(run.Status), Revision: a.state.GraphRevision, Result: run.Result, CreatedAt: run.CreatedAt, EndedAt: run.EndedAt}
	a.mu.Unlock()
	respond(w, 200, response)
}

func (a *app) directory(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5*time.Minute + 10*time.Second))
	select {
	case a.picker <- struct{}{}:
		defer func() { <-a.picker }()
	default:
		fail(w, 409, "A directory picker is already open on the engine computer. Complete or cancel it, then retry.")
		return
	}
	cmd, err := pickerCommand(ctx)
	if err != nil {
		fail(w, 501, err.Error())
		return
	}
	var output cappedBuffer
	cmd.Stdout = &output
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			fail(w, 408, "Directory picker timed out or was cancelled.")
		} else {
			fail(w, 500, "Could not open the native directory picker.")
		}
		return
	}
	path := strings.TrimPrefix(output.String(), "\ufeff")
	if path == "" {
		respond(w, 200, map[string]any{"path": nil})
		return
	}
	path, err = existingDirectory(path)
	if err != nil || !utf8.ValidString(path) || output.truncated {
		fail(w, 500, "Directory picker returned an invalid path.")
		return
	}
	respond(w, 200, map[string]string{"path": path})
}
