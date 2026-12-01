package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestConsoleFastCASAndKeyLogin(t *testing.T) {
	for _, alias := range []bool{false, true} {
		name := "primary"
		if alias {
			name = "alias"
		}
		t.Run(name, func(t *testing.T) { testConsoleFastCASAndKeyLogin(t, alias) })
	}
}

func testConsoleFastCASAndKeyLogin(t *testing.T, alias bool) {
	t.Helper()
	f := newWorkspaceIssuer(t)
	t.Setenv("AGENTHOST_FASTCAS_REDIRECT_URI", f.server.URL+consoleCallback)
	base := f.server.URL
	if alias {
		base = strings.Replace(base, "127.0.0.1", "localhost", 1)
		t.Setenv("AGENTHOST_FASTCAS_ALIAS_REDIRECT_URI", base+consoleCallback)
		f.mu.Lock()
		f.loginRedirect = base + consoleCallback
		f.mu.Unlock()
	}
	t.Setenv("AGENTHOST_LEGACY_TOKEN", "legacy-key")
	h := New(nil, "existing-key", nil, map[string]any{"name": "console"})
	request := func(method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, base+path, strings.NewReader(body))
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	start := func() (*http.Cookie, string) {
		t.Helper()
		w := request("GET", "/api/auth/fastcas/login?returnTo="+url.QueryEscape("/#/runs"), "", nil)
		location, err := url.Parse(w.Header().Get("Location"))
		if err != nil || w.Code != 302 || location.Path != "/authorize" || location.Query().Get("code_challenge_method") != "S256" || location.Query().Get("redirect_uri") != base+consoleCallback {
			t.Fatalf("login did not start: %d %s", w.Code, w.Header().Get("Location"))
		}
		f.mu.Lock()
		f.loginNonce = location.Query().Get("nonce")
		f.mu.Unlock()
		cookies := w.Result().Cookies()
		if len(cookies) != 1 || cookies[0].Name != bindingCookie || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteLaxMode {
			t.Fatal("invalid login binding cookie")
		}
		return cookies[0], consoleCallback + "?code=issued-code&state=" + location.Query().Get("state")
	}
	binding, callback := start()
	w := request("GET", callback, "", binding)
	if w.Code != 303 || w.Header().Get("Location") != "/#/runs" {
		t.Fatalf("callback failed: %d %s", w.Code, w.Header().Get("Location"))
	}
	var cookie *http.Cookie
	for _, candidate := range w.Result().Cookies() {
		if candidate.Name == consoleCookie && candidate.MaxAge > 0 {
			cookie = candidate
		}
	}
	if cookie == nil || !cookie.HttpOnly || cookie.Value == "existing-key" || cookie.Value == "browser-access" {
		t.Fatal("console session is missing or exposed a credential")
	}
	if w := request("GET", "/api/info", "", cookie); w.Code != 200 {
		t.Fatalf("administrator denied: %d", w.Code)
	}
	if w := request("GET", callback, "", binding); w.Header().Get("Location") != "/?fastcas=failed" {
		t.Fatal("replayed callback was accepted")
	}
	if w := request("POST", "/api/telemetry", `{"seconds":100}`, cookie); w.Code != 400 {
		t.Fatalf("invalid telemetry duration returned %d", w.Code)
	}
	select {
	case batch := <-f.activity:
		if len(batch) != 1 || batch[0].Subject != "console-user" || batch[0].Metric != "logins" || batch[0].Value != 1 || batch[0].Key == "" {
			t.Fatalf("unexpected login activity: %+v", batch)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("login activity did not reach FastCAS")
	}
	if w := request("DELETE", "/api/auth", "", cookie); w.Code != 200 {
		t.Fatal("sign-out failed")
	}
	if w := request("GET", "/api/info", "", cookie); w.Code != 401 {
		t.Fatal("opaque console session survived sign-out")
	}

	f.mu.Lock()
	f.role = "member"
	f.mu.Unlock()
	binding, callback = start()
	if w := request("GET", callback, "", binding); w.Header().Get("Location") != "/?fastcas=forbidden" {
		t.Fatal("ordinary FastCAS account was granted console access")
	}
	keyLogin := request("POST", "/api/auth", `{"token":"existing-key"}`, nil)
	if keyLogin.Code != 200 {
		t.Fatal("existing key login failed")
	}
	var keyCookie *http.Cookie
	for _, candidate := range keyLogin.Result().Cookies() {
		if candidate.Name == cookieName {
			keyCookie = candidate
		}
	}
	if keyCookie == nil || request("GET", "/api/info", "", keyCookie).Code != 200 {
		t.Fatal("key session lost console access")
	}
	if w := request("POST", "/api/auth", `{"token":"legacy-key"}`, nil); w.Code != 200 {
		t.Fatalf("legacy key login failed: %d", w.Code)
	}
}
