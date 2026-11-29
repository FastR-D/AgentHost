package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHarnessGatewayAuthBoundaries(t *testing.T) {
	var authorization, cookie, forged, path string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization, cookie, forged, path = r.Header.Get("Authorization"), r.Header.Get("Cookie"), r.Header.Get("X-Harness-Subject"), r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `[]`)
	}))
	defer upstream.Close()
	config := HarnessGateway{URL: upstream.URL, Token: strings.Repeat("s", 40)}
	if err := config.Validate(); err != nil {
		t.Fatal(err)
	}
	handler := NewWithHarness(nil, "administrator", nil, nil, config)
	request := func(path, bearer string) int {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Authorization", "Bearer "+bearer)
		r.Header.Set("Cookie", "agenthost_token=administrator")
		r.Header.Set("X-Harness-Subject", "victim")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code
	}
	if code := request("/api/harness/v1/profiles", "cas-access-token"); code != 200 {
		t.Fatal(code)
	}
	if authorization != "Bearer cas-access-token" || cookie != "" || forged != "" {
		t.Fatalf("identity headers leaked: %q %q %q", authorization, cookie, forged)
	}
	if code := request("/api/harness-admin/v1/profiles", "cas-access-token"); code != 401 {
		t.Fatalf("CAS user became administrator: %d", code)
	}
	if code := request("/api/harness-admin/v1/profiles", "administrator"); code != 200 || authorization != "Bearer "+config.Token || path != "/api/harness/v1/configuration/profiles" {
		t.Fatal("admin configuration delegation failed")
	}
	if code := request("/api/harness-admin/v1/status", "cas-access-token"); code != 401 {
		t.Fatalf("CAS user read admin status: %d", code)
	}
	if code := request("/api/harness-admin/v1/status", "administrator"); code != 200 || path != "/api/harness/v1/info" {
		t.Fatal("admin status delegation failed")
	}
	if code := request("/api/harness-admin/v1/sessions", "administrator"); code != 404 {
		t.Fatalf("admin can impersonate users: %d", code)
	}
}

func TestHarnessGatewayDoesNotFallBack(t *testing.T) {
	w := httptest.NewRecorder()
	New(nil, "admin", nil, nil).ServeHTTP(w, httptest.NewRequest("GET", "/api/harness/v1/profiles", nil))
	if w.Code != 503 {
		t.Fatal(w.Code)
	}
	for _, value := range []string{"http://example.com", "https://user:pass@example.com", "https://example.com/path", "https://example.com?token=x"} {
		if (HarnessGateway{URL: value, Token: strings.Repeat("s", 40)}).Validate() == nil {
			t.Fatal("accepted", value)
		}
	}
}

func TestHarnessGatewayPreservesIsolationFailure(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `{"error":{"code":"ISOLATION_UNAVAILABLE","message":"Cloud runner unavailable"}}`)
	}))
	defer upstream.Close()
	handler := NewWithHarness(nil, "admin", nil, nil, HarnessGateway{URL: upstream.URL, Token: strings.Repeat("s", 40)})
	request := httptest.NewRequest("POST", "/api/harness/v1/sessions/session/runs", strings.NewReader(`{}`))
	request.Header.Set("Authorization", "Bearer user-cas-token")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != 503 || !strings.Contains(response.Body.String(), "ISOLATION_UNAVAILABLE") {
		t.Fatalf("isolation failure changed: %d %s", response.Code, response.Body.String())
	}
}
