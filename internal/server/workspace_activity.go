package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"agenthost/internal/engine"
)

type workspaceMetric struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Value int    `json:"value"`
}

type workspaceItem struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Path        string `json:"path"`
	OccurredAt  string `json:"occurredAt,omitempty"`
}

type workspaceActivity struct {
	SchemaVersion string            `json:"schemaVersion"`
	AppID         string            `json:"appId"`
	AccountState  string            `json:"accountState"`
	UpdatedAt     string            `json:"updatedAt"`
	Metrics       []workspaceMetric `json:"metrics"`
	Items         []workspaceItem   `json:"items"`
}

func (s *Server) workspaceActivity(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeErr(w, &httpError{http.StatusMethodNotAllowed, "method not allowed"})
		return
	}
	if s.workspaceCAS == nil {
		writeErr(w, &httpError{http.StatusServiceUnavailable, "FastCAS is not configured"})
		return
	}
	auth := strings.Fields(r.Header.Get("Authorization"))
	if len(auth) != 2 || !strings.EqualFold(auth[0], "Bearer") || s.workspaceCAS.verify(r.Context(), auth[1]) != nil {
		writeErr(w, &httpError{http.StatusUnauthorized, "valid FastCAS workspace service token required"})
		return
	}
	var body struct {
		Subject string `json:"subject"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil || decoder.Decode(&struct{}{}) != io.EOF || strings.TrimSpace(body.Subject) == "" || len(body.Subject) > 256 {
		writeErr(w, bad("valid subject required"))
		return
	}
	if s.eng == nil {
		writeErr(w, &httpError{http.StatusServiceUnavailable, "workspace state unavailable"})
		return
	}
	// AgentHost's console state is installation-wide, not partitioned by CAS
	// subject. Only the authorized FastResearch service may read this summary.
	var sessions []engine.SessionInfo
	if err := json.Unmarshal(s.eng.ListSessions(), &sessions); err != nil {
		writeErr(w, &httpError{http.StatusInternalServerError, "workspace state unavailable"})
		return
	}
	result := workspaceActivity{
		SchemaVersion: "fastresearch.workspace.v1", AppID: "agenthost", AccountState: "active",
		UpdatedAt: time.Now().UTC().Format(time.RFC3339), Items: []workspaceItem{},
	}
	// ListSessions returns a locked snapshot ordered by most recent update.
	for _, session := range sessions {
		if len(result.Items) == 6 {
			break
		}
		result.Items = append(result.Items, workspaceItem{
			ID: "session:" + session.ID, Kind: "session", Title: workspaceTitle(session.Title, "会话"),
			Path: "/", OccurredAt: session.UpdatedAt.UTC().Format(time.RFC3339),
		})
	}
	online := 0
	for _, node := range s.eng.Config().Nodes.List() {
		if !node.Online {
			continue
		}
		online++
		if len(result.Items) == 6 {
			continue
		}
		item := workspaceItem{ID: "node:" + node.ID, Kind: "node", Title: workspaceTitle(node.Name, "节点"), Description: "节点在线", Path: "/"}
		if !node.ConnectedAt.IsZero() {
			item.OccurredAt = node.ConnectedAt.UTC().Format(time.RFC3339)
		}
		result.Items = append(result.Items, item)
	}
	result.Metrics = []workspaceMetric{
		{ID: "nodes", Label: "在线节点", Value: online},
		{ID: "sessions", Label: "会话", Value: len(sessions)},
		{ID: "runs", Label: "活跃任务", Value: s.eng.RunStats("").Active},
	}
	writeJSON(w, http.StatusOK, result)
}

func workspaceTitle(title, fallback string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return fallback
	}
	// Protocol limits titles to 1000 bytes; 250 Unicode code points fit even
	// when each character uses four UTF-8 bytes.
	runes := []rune(title)
	if len(runes) > 250 {
		title = string(runes[:250])
	}
	return title
}
