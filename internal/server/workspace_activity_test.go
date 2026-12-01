package server

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"agenthost/internal/engine"
	"agenthost/internal/node"
)

const workspacePath = "/api/integrations/fastresearch/workspace"

type workspaceIssuer struct {
	server        *httptest.Server
	key           *rsa.PrivateKey
	mu            sync.Mutex
	live          map[string]any
	status        int
	jwksURL       string
	loginNonce    string
	loginRedirect string
	role          string
	activity      chan []activityEvent
}

func newWorkspaceIssuer(t *testing.T) *workspaceIssuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &workspaceIssuer{key: key, status: http.StatusOK, role: "admin", activity: make(chan []activityEvent, 4)}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			jwks := f.server.URL + "/jwks"
			if f.jwksURL != "" {
				jwks = f.jwksURL
			}
			writeJSON(w, 200, map[string]any{"issuer": f.server.URL, "jwks_uri": jwks, "introspection_endpoint": f.server.URL + "/introspect", "authorization_endpoint": f.server.URL + "/authorize", "token_endpoint": f.server.URL + "/token", "userinfo_endpoint": f.server.URL + "/userinfo"})
		case "/token":
			id, secret, ok := r.BasicAuth()
			redirect := f.loginRedirect
			if redirect == "" {
				redirect = f.server.URL + consoleCallback
			}
			if !ok || id != "agenthost" || secret != "secret" || r.FormValue("code") != "issued-code" || r.FormValue("code_verifier") == "" || r.FormValue("redirect_uri") != redirect {
				t.Error("invalid browser token exchange")
				w.WriteHeader(400)
				return
			}
			idToken := f.token(t, map[string]any{"sub": "console-user", "nonce": f.loginNonce, "aud": "agenthost"})
			writeJSON(w, 200, map[string]any{"access_token": "browser-access", "token_type": "Bearer", "expires_in": 3600, "id_token": idToken})
		case "/userinfo":
			if r.Header.Get("Authorization") != "Bearer browser-access" {
				w.WriteHeader(401)
				return
			}
			writeJSON(w, 200, map[string]string{"sub": "console-user", "role": f.role})
		case "/api/v1/telemetry/events":
			id, secret, ok := r.BasicAuth()
			var eventBatch struct {
				Events []activityEvent `json:"events"`
			}
			if !ok || id != "agenthost" || secret != "secret" || r.Header.Get("X-FastCAS-Activity-Aggregation") != "daily" || json.NewDecoder(r.Body).Decode(&eventBatch) != nil {
				t.Error("invalid telemetry request")
				w.WriteHeader(400)
				return
			}
			f.activity <- eventBatch.Events
			writeJSON(w, 200, map[string]int{"accepted": len(eventBatch.Events)})
		case "/jwks":
			writeJSON(w, 200, map[string]any{"keys": []any{map[string]any{
				"kty": "RSA", "kid": "test-key", "alg": "RS256", "use": "sig",
				"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
				"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
			}}})
		case "/introspect":
			user, password, ok := r.BasicAuth()
			if r.Method != http.MethodPost || !ok || user != "agenthost" || password != "secret" || r.FormValue("token") == "" {
				t.Error("invalid introspection request")
				w.WriteHeader(400)
				return
			}
			if f.live != nil {
				writeJSON(w, f.status, f.live)
				return
			}
			// Echo the signed token's identity as an active central record.
			parts := strings.Split(r.FormValue("token"), ".")
			if len(parts) != 3 {
				t.Error("introspection received malformed JWT")
				w.WriteHeader(400)
				return
			}
			payload, _ := base64.RawURLEncoding.DecodeString(parts[1])
			var claims map[string]any
			if err := json.Unmarshal(payload, &claims); err != nil {
				t.Error(err)
			}
			writeJSON(w, f.status, map[string]any{"active": true, "sub": claims["sub"], "client_id": claims["client_id"], "aud": claims["aud"], "scope": claims["scope"]})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.server.Close)
	t.Setenv("AGENTHOST_FASTCAS_ISSUER", f.server.URL)
	t.Setenv("AGENTHOST_FASTCAS_CLIENT_ID", "agenthost")
	t.Setenv("AGENTHOST_FASTCAS_CLIENT_SECRET", "secret")
	t.Setenv("AGENTHOST_FASTCAS_ALLOW_LOOPBACK_HTTP", "true")
	t.Setenv("AGENTHOST_FASTCAS_REDIRECT_URI", "")
	t.Setenv("AGENTHOST_FASTCAS_ALIAS_REDIRECT_URI", "")
	t.Setenv("AGENTHOST_FASTRESEARCH_CLIENT_ID", "")
	return f
}

func (f *workspaceIssuer) token(t *testing.T, changes map[string]any) string {
	t.Helper()
	claims := map[string]any{
		"iss": f.server.URL, "sub": "fastresearch", "aud": []string{"agenthost"},
		"client_id": "fastresearch", "service": true, "token_use": "access",
		"scope": "openid workspace:read", "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
	}
	for k, v := range changes {
		if v == nil {
			delete(claims, k)
		} else {
			claims[k] = v
		}
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","kid":"test-key"}`))
	raw := header + "." + base64.RawURLEncoding.EncodeToString(payload)
	digest := sha256.Sum256([]byte(raw))
	signature, err := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return raw + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func workspaceRequest(handler http.Handler, method, authorization, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, workspacePath, strings.NewReader(body))
	r.Header.Set("Authorization", authorization)
	// Neither the console cookie nor forged identity headers authorize this API.
	r.AddCookie(&http.Cookie{Name: cookieName, Value: "admin"})
	r.Header.Set("X-Harness-Subject", "fastresearch")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func TestWorkspaceServiceAuthentication(t *testing.T) {
	f := newWorkspaceIssuer(t)
	h := New(nil, "admin", nil, nil)
	for _, tc := range []struct {
		name    string
		changes map[string]any
	}{
		{"non-service", map[string]any{"service": false}},
		{"missing-service", map[string]any{"service": nil}},
		{"wrong-client", map[string]any{"client_id": "fastnews"}},
		{"wrong-audience", map[string]any{"aud": []string{"fastharness"}}},
		{"missing-audience", map[string]any{"aud": nil}},
		{"wrong-issuer", map[string]any{"iss": "https://other.example"}},
		{"scope-substring", map[string]any{"scope": "workspace:read:all"}},
		{"missing-scope", map[string]any{"scope": nil}},
		{"id-token", map[string]any{"token_use": "id"}},
		{"missing-subject", map[string]any{"sub": nil}},
		{"expired", map[string]any{"exp": time.Now().Add(-time.Minute).Unix()}},
		{"missing-expiry", map[string]any{"exp": nil}},
		{"missing-issued-at", map[string]any{"iat": nil}},
		{"future-issued-at", map[string]any{"iat": time.Now().Add(time.Hour).Unix()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := workspaceRequest(h, "POST", "Bearer "+f.token(t, tc.changes), `{"subject":"user"}`)
			if w.Code != 401 {
				t.Fatalf("got %d: %s", w.Code, w.Body.String())
			}
		})
	}
	valid := f.token(t, nil)
	parts := strings.Split(valid, ".")
	for _, auth := range []string{"", "Basic admin", "Bearer admin", "Bearer", "Bearer " + valid + " extra", "Bearer " + parts[0] + "." + parts[1] + ".AAAA", "Bearer " + base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`)) + "." + parts[1] + "."} {
		if w := workspaceRequest(h, "POST", auth, `{"subject":"user"}`); w.Code != 401 {
			t.Fatalf("invalid authorization accepted: %d", w.Code)
		}
	}
	for _, field := range []string{"active", "sub", "client_id", "aud", "scope", "unavailable"} {
		t.Run("introspection-"+field, func(t *testing.T) {
			live := map[string]any{"active": true, "sub": "fastresearch", "client_id": "fastresearch", "aud": []string{"agenthost"}, "scope": "workspace:read"}
			switch field {
			case "active":
				live[field] = false
			case "aud":
				live[field] = []string{"another-app"}
			default:
				live[field] = "wrong"
			}
			f.mu.Lock()
			f.live = live
			if field == "unavailable" {
				f.status = 503
			}
			f.mu.Unlock()
			w := workspaceRequest(h, "POST", "Bearer "+valid, `{"subject":"user"}`)
			if w.Code != 401 {
				t.Fatalf("got %d: %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestWorkspaceRequestValidation(t *testing.T) {
	f := newWorkspaceIssuer(t)
	h := New(nil, "admin", nil, nil)
	auth := "Bearer " + f.token(t, nil)
	for _, body := range []string{"", "{", "null", "[]", `{}`, `{"subject":null}`, `{"subject":42}`, `{"subject":" "}`, `{"subject":"u","extra":true}`, `{"subject":"u"}{}`, `{"subject":"u"} junk`, `{"subject":"` + strings.Repeat("a", 257) + `"}`, `{"subject":"u"}` + strings.Repeat(" ", 4096)} {
		if w := workspaceRequest(h, "POST", auth, body); w.Code != 400 {
			t.Fatalf("body %.80q: got %d", body, w.Code)
		}
	}
	for _, method := range []string{"GET", "PUT", "DELETE", "OPTIONS"} {
		w := workspaceRequest(h, method, auth, `{"subject":"user"}`)
		if w.Code != 405 || w.Header().Get("Allow") != "POST" {
			t.Fatalf("method %s: %d", method, w.Code)
		}
	}
}

func TestWorkspaceConfiguration(t *testing.T) {
	for _, key := range []string{"ISSUER", "CLIENT_ID", "CLIENT_SECRET", "ALLOW_LOOPBACK_HTTP"} {
		t.Setenv("AGENTHOST_FASTCAS_"+key, "")
	}
	if w := workspaceRequest(New(nil, "", nil, nil), "POST", "", `{}`); w.Code != 503 {
		t.Fatalf("unconfigured: %d", w.Code)
	}
	f := newWorkspaceIssuer(t)
	for _, key := range []string{"ISSUER", "CLIENT_ID", "CLIENT_SECRET", "ALLOW_LOOPBACK_HTTP"} {
		t.Run("missing-"+key, func(t *testing.T) {
			t.Setenv("AGENTHOST_FASTCAS_"+key, "")
			if w := workspaceRequest(New(nil, "", nil, nil), "POST", "Bearer "+f.token(t, nil), `{}`); w.Code != 503 {
				t.Fatalf("partial configuration: %d", w.Code)
			}
		})
	}
	t.Run("untrusted-jwks", func(t *testing.T) {
		f.mu.Lock()
		f.jwksURL = "https://other.example/jwks"
		f.mu.Unlock()
		w := workspaceRequest(New(nil, "", nil, nil), "POST", "Bearer "+f.token(t, nil), `{"subject":"user"}`)
		if w.Code != 401 {
			t.Fatalf("untrusted JWKS: %d", w.Code)
		}
	})
}

func TestWorkspaceLiveActivity(t *testing.T) {
	f := newWorkspaceIssuer(t)
	t.Setenv("AGENTHOST_FASTRESEARCH_CLIENT_ID", "research-custom")
	dir := t.TempDir()
	local := node.NewLocal(node.Info{Name: "worker", Workspace: dir})
	reg := node.NewRegistry(local, dir, "")
	eng, err := engine.New(engine.Config{DataDir: dir, Workspace: dir, Nodes: reg})
	if err != nil {
		t.Fatal(err)
	}
	h := New(eng, "admin", nil, nil)
	auth := "Bearer " + f.token(t, map[string]any{"client_id": "research-custom", "sub": "research-custom"})
	read := func() workspaceActivity {
		t.Helper()
		w := workspaceRequest(h, "POST", auth, `{"subject":"user-123"}`)
		if w.Code != 200 {
			t.Fatalf("got %d: %s", w.Code, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
			t.Fatal("missing response headers")
		}
		var result workspaceActivity
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.SchemaVersion != "fastresearch.workspace.v1" || result.AppID != "agenthost" || result.AccountState != "active" {
			t.Fatalf("invalid protocol: %+v", result)
		}
		if _, err := time.Parse(time.RFC3339, result.UpdatedAt); err != nil {
			t.Fatal(err)
		}
		if len(result.Items) != 4 || len(result.Metrics) != 3 {
			t.Fatalf("invalid bounds: %+v", result)
		}
		for i, path := range []string{"/#/", "/#/runs", "/#/tasks", "/#/servers"} {
			if item := result.Items[i]; item.Path != path || item.Kind != "shortcut" {
				t.Fatalf("invalid item: %+v", item)
			}
		}
		return result
	}
	result := read()
	if result.Metrics[0].Value != 1 || result.Metrics[1].Value != 0 || result.Metrics[2].Value != 0 {
		t.Fatalf("unexpected initial state: %+v", result)
	}
	local.SetInfo(func(info *node.Info) { info.Online = false })
	result = read()
	if result.Metrics[0].Value != 0 {
		t.Fatalf("offline node counted: %+v", result)
	}
	local.SetInfo(func(info *node.Info) { info.Online = true })
	for i := 0; i < 8; i++ {
		title := fmt.Sprintf("session %d", i)
		_, err := eng.CreateSession(title, dir, node.LocalID)
		if err != nil {
			t.Fatal(err)
		}
	}
	result = read()
	if result.Metrics[1].Value != 8 || len(result.Items) != 4 {
		t.Fatalf("state requires live counts and fixed shortcuts: %+v", result)
	}
	if w := workspaceRequest(h, "POST", "Bearer "+f.token(t, nil), `{"subject":"user"}`); w.Code != 401 {
		t.Fatalf("default client accepted despite override: %d", w.Code)
	}
}
