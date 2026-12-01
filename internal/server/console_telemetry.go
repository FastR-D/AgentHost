package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"time"

	fastcas "github.com/FastR-D/FastCAS/sdk/go"
)

type activityEvent struct {
	Key      string    `json:"idempotency_key"`
	Subject  string    `json:"subject"`
	Module   string    `json:"module"`
	Metric   string    `json:"metric_type"`
	Value    int       `json:"value"`
	Occurred time.Time `json:"occurred_at"`
}

func (c *consoleCAS) record(subject, module, metric string, value int) {
	if c == nil || subject == "" || value <= 0 {
		return
	}
	event := activityEvent{Key: fastcas.RandomBinding(), Subject: subject, Module: module, Metric: metric, Value: value, Occurred: time.Now().UTC()}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.events) >= 256 {
		return
	}
	c.events = append(c.events, event)
	if !c.sending {
		c.sending = true
		go c.sendActivity()
	}
}

func (c *consoleCAS) sendActivity() {
	client := *c.provider.http
	client.Timeout = 4 * time.Second
	time.Sleep(500 * time.Millisecond)
	for {
		c.mu.Lock()
		if len(c.events) == 0 {
			c.sending = false
			c.mu.Unlock()
			return
		}
		n := min(len(c.events), 100)
		batch := append([]activityEvent(nil), c.events[:n]...)
		c.events = c.events[n:]
		c.mu.Unlock()
		data, err := json.Marshal(struct {
			Events []activityEvent `json:"events"`
		}{batch})
		if err != nil {
			continue
		}
		req, err := http.NewRequest(http.MethodPost, c.provider.issuer+"/api/v1/telemetry/events", bytes.NewReader(data))
		if err != nil {
			continue
		}
		req.SetBasicAuth(url.QueryEscape(c.provider.clientID), url.QueryEscape(c.provider.secret))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-FastCAS-Activity-Aggregation", "daily")
		if res, err := client.Do(req); err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
			_ = res.Body.Close()
		}
	}
}

func (s *Server) foregroundActivity(w http.ResponseWriter, r *http.Request, subject string) error {
	if subject == "" {
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	var body struct {
		Seconds int `json:"seconds"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 256)
	if err := readJSON(r, &body); err != nil {
		return err
	}
	if body.Seconds < 1 || body.Seconds > 60 {
		return bad("活动时长必须为 1 到 60 秒")
	}
	seconds := s.console.claimActivity(r, body.Seconds)
	s.console.record(subject, "console", "active_seconds", seconds)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (c *consoleCAS) claimActivity(r *http.Request, seconds int) int {
	cookie, err := r.Cookie(consoleCookie)
	if err != nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	session, ok := c.sessions[cookie.Value]
	if !ok {
		return 0
	}
	now := time.Now()
	seconds = min(seconds, int(now.Sub(session.lastActivity).Seconds()))
	if seconds > 0 {
		session.lastActivity = now
		c.sessions[cookie.Value] = session
	}
	return seconds
}
