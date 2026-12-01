package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

type workspaceMetric struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Value int    `json:"value"`
}

type workspaceItem struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Path  string `json:"path"`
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
	// Installation-wide counts and fixed console links are safe to show in Research.
	result := workspaceActivity{
		SchemaVersion: "fastresearch.workspace.v1", AppID: "agenthost", AccountState: "active",
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		Items: []workspaceItem{
			{ID: "new-task", Kind: "shortcut", Title: "新建任务", Path: "/#/"},
			{ID: "runs", Kind: "shortcut", Title: "运行记录", Path: "/#/runs"},
			{ID: "tasks", Kind: "shortcut", Title: "任务库", Path: "/#/tasks"},
			{ID: "servers", Kind: "shortcut", Title: "执行服务器", Path: "/#/servers"},
		},
	}
	online := 0
	for _, node := range s.eng.Config().Nodes.List() {
		if node.Online {
			online++
		}
	}
	result.Metrics = []workspaceMetric{
		{ID: "nodes", Label: "在线节点", Value: online},
		{ID: "sessions", Label: "会话", Value: s.eng.SessionCount()},
		{ID: "runs", Label: "活跃任务", Value: s.eng.RunStats("").Active},
	}
	writeJSON(w, http.StatusOK, result)
}
