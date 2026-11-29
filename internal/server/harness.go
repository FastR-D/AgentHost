package server

import (
	"errors"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"
)

// HarnessGateway mounts the versioned Bun execution service. The public route
// authenticates FastCAS in the runtime; an AgentHost login is administrator
// access ONLY on the separate admin route. No client identity headers are trusted.
type HarnessGateway struct {
	URL   string
	Token string
}

func (c HarnessGateway) Validate() error {
	if c.URL == "" {
		return nil
	}
	u, err := url.Parse(c.URL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return errors.New("AGENTHOST_HARNESS_URL must be an origin without credentials, path, query or fragment")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1")) {
		return errors.New("Harness upstream requires HTTPS or loopback HTTP")
	}
	if len(c.Token) < 32 {
		return errors.New("AGENTHOST_HARNESS_TOKEN must contain at least 32 characters")
	}
	return nil
}

func (s *Server) harnessProxy(c HarnessGateway) http.Handler {
	if c.URL == "" {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, 503, map[string]any{"error": map[string]string{"code": "HARNESS_UNAVAILABLE", "message": "Configure the Bun Harness runtime on AgentHost"}})
		})
	}
	target, _ := url.Parse(c.URL)
	proxy := httputil.NewSingleHostReverseProxy(target)
	director := proxy.Director
	proxy.Director = func(r *http.Request) {
		director(r)
		r.Host = target.Host
		r.Header.Del("Cookie")
		r.Header.Del("Origin")
		for key := range r.Header {
			if strings.HasPrefix(strings.ToLower(key), "x-") {
				r.Header.Del(key)
			}
		}
		// Go's proxy would otherwise add X-Forwarded-For again.
		r.Header["X-Forwarded-For"] = nil
	}
	proxy.FlushInterval = -1
	proxy.Transport = &http.Transport{ResponseHeaderTimeout: 30 * time.Second, IdleConnTimeout: 60 * time.Second, MaxIdleConnsPerHost: 20}
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		writeJSON(w, 502, map[string]any{"error": map[string]string{"code": "HARNESS_UNAVAILABLE", "message": "The selected Harness runtime is unavailable"}})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || u.Host != r.Host || (u.Scheme != "http" && u.Scheme != "https") {
				writeJSON(w, 403, map[string]string{"error": "cross-origin request rejected"})
				return
			}
		}
		admin := strings.HasPrefix(r.URL.Path, "/api/harness-admin/v1/")
		if admin {
			if s.token == "" || !s.authed(r) {
				writeJSON(w, 401, map[string]string{"error": "AgentHost administrator login required"})
				return
			}
			// Only configuration is delegated. Admin UI cannot impersonate user sessions.
			switch r.URL.Path {
			case "/api/harness-admin/v1/profiles":
				r.URL.Path = "/api/harness/v1/configuration/profiles"
			case "/api/harness-admin/v1/status":
				if r.Method != http.MethodGet {
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				r.URL.Path = "/api/harness/v1/info"
			default:
				http.NotFound(w, r)
				return
			}
			r.Header.Set("Authorization", "Bearer "+c.Token)
		} else if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			writeJSON(w, 401, map[string]any{"error": map[string]string{"code": "CAS_AUTH_REQUIRED", "message": "FastCAS bearer token required"}})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 24_000_000)
		proxy.ServeHTTP(w, r)
	})
}
