package server

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	fastcas "github.com/FastR-D/FastCAS/sdk/go"
	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	consoleCookie   = "agenthost_fastcas"
	bindingCookie   = "agenthost_fastcas_binding"
	consoleCallback = "/api/auth/fastcas/callback"
)

type consoleCAS struct {
	client   *fastcas.Client
	provider *workspaceCAS
	callback url.URL
	mu       sync.Mutex
	pending  map[string]fastcas.Transaction
	sessions map[string]consoleSession
	events   []activityEvent
	sending  bool
}

type consoleSession struct {
	subject, token                 string
	expires, checked, lastActivity time.Time
}

func newConsoleCAS(provider *workspaceCAS) *consoleCAS {
	if provider == nil {
		return nil
	}
	callback, err := url.Parse(fastCASSetting("FASTCAS_REDIRECT_URI"))
	if err != nil || callback.Path != consoleCallback || callback.RawPath != "" || callback.RawQuery != "" || callback.ForceQuery {
		return nil
	}
	c := &consoleCAS{provider: provider, callback: *callback, pending: make(map[string]fastcas.Transaction), sessions: make(map[string]consoleSession)}
	c.client, err = fastcas.New(fastcas.Config{
		Issuer: provider.issuer, ClientID: provider.clientID, ClientSecret: provider.secret,
		RedirectURI: callback.String(), AllowLoopbackHTTP: fastCASSetting("FASTCAS_ALLOW_LOOPBACK_HTTP") == "true", HTTPClient: provider.http,
	}, c)
	if err != nil {
		return nil
	}
	return c
}

func (c *consoleCAS) Put(_ context.Context, transaction fastcas.Transaction) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	for state, pending := range c.pending {
		if !now.Before(pending.ExpiresAt) {
			delete(c.pending, state)
		}
	}
	if len(c.pending) >= 512 {
		return errors.New("too many outstanding login requests")
	}
	c.pending[transaction.State] = transaction
	return nil
}

func (c *consoleCAS) Take(_ context.Context, state string) (*fastcas.Transaction, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	transaction, ok := c.pending[state]
	if !ok {
		return nil, nil
	}
	delete(c.pending, state)
	return &transaction, nil
}

func (c *consoleCAS) setCookie(w http.ResponseWriter, name, value string, lifetime int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: lifetime,
		Secure: c.callback.Scheme == "https", HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

func consoleReturnTo(raw string) string {
	u, err := url.Parse(raw)
	if len(raw) > 2048 || err != nil || u.IsAbs() || u.Host != "" || u.Path != "/" || u.RawPath != "" || u.RawQuery != "" || strings.ContainsAny(raw, "\\\r\n") {
		return "/"
	}
	return u.String()
}

func (c *consoleCAS) login(w http.ResponseWriter, r *http.Request) {
	binding := fastcas.RandomBinding()
	location, err := c.client.BeginLogin(r.Context(), fastcas.BeginOptions{
		BrowserBinding: binding, ReturnTo: consoleReturnTo(r.URL.Query().Get("returnTo")), Scopes: []string{"openid", "profile"},
	})
	if err != nil {
		http.Redirect(w, r, "/?fastcas=unavailable", http.StatusSeeOther)
		return
	}
	c.setCookie(w, bindingCookie, binding, 300)
	http.Redirect(w, r, location, http.StatusFound)
}

func (s *Server) finishCASLogin(w http.ResponseWriter, r *http.Request) {
	c := s.console
	c.setCookie(w, bindingCookie, "", -1)
	binding, err := r.Cookie(bindingCookie)
	if err != nil {
		http.Redirect(w, r, "/?fastcas=failed", http.StatusSeeOther)
		return
	}
	callback := c.callback
	callback.RawQuery = r.URL.RawQuery
	result, err := c.client.FinishLogin(r.Context(), callback.String(), fastcas.FinishOptions{BrowserBinding: binding.Value})
	if err != nil {
		http.Redirect(w, r, "/?fastcas=failed", http.StatusSeeOther)
		return
	}
	if result.Identity.Role != "admin" {
		http.Redirect(w, r, "/?fastcas=forbidden", http.StatusSeeOther)
		return
	}
	now := time.Now()
	expires := result.Token.Expiry
	if expires.IsZero() || expires.After(now.Add(time.Hour)) {
		expires = now.Add(time.Hour)
	}
	if !expires.After(now) {
		http.Redirect(w, r, "/?fastcas=failed", http.StatusSeeOther)
		return
	}
	key := fastcas.RandomBinding()
	c.forgetSession(r)
	c.mu.Lock()
	for id, session := range c.sessions {
		if !now.Before(session.expires) {
			delete(c.sessions, id)
		}
	}
	if len(c.sessions) >= 1024 {
		c.mu.Unlock()
		http.Redirect(w, r, "/?fastcas=unavailable", http.StatusSeeOther)
		return
	}
	c.sessions[key] = consoleSession{subject: result.Identity.Subject, token: result.Token.AccessToken, checked: now, expires: expires, lastActivity: now}
	c.mu.Unlock()
	s.setCookie(w, r, "", -1)
	c.setCookie(w, consoleCookie, key, int(expires.Sub(now).Seconds())+1)
	c.record(result.Identity.Subject, "console", "logins", 1)
	http.Redirect(w, r, consoleReturnTo(result.Transaction.ReturnTo), http.StatusSeeOther)
}

func (c *consoleCAS) clearSession(w http.ResponseWriter, r *http.Request) {
	if c == nil {
		return
	}
	c.forgetSession(r)
	c.setCookie(w, consoleCookie, "", -1)
}

func (c *consoleCAS) forgetSession(r *http.Request) {
	if cookie, err := r.Cookie(consoleCookie); err == nil {
		c.mu.Lock()
		delete(c.sessions, cookie.Value)
		c.mu.Unlock()
	}
}

func (c *consoleCAS) subject(r *http.Request) string {
	if c == nil {
		return ""
	}
	cookie, err := r.Cookie(consoleCookie)
	if err != nil || len(cookie.Value) > 128 {
		return ""
	}
	c.mu.Lock()
	session, ok := c.sessions[cookie.Value]
	now := time.Now()
	if !ok || !now.Before(session.expires) {
		delete(c.sessions, cookie.Value)
		c.mu.Unlock()
		return ""
	}
	c.mu.Unlock()
	if now.Sub(session.checked) < 30*time.Second {
		return session.subject
	}
	allowed := c.liveAdmin(r.Context(), session)
	c.mu.Lock()
	defer c.mu.Unlock()
	current, ok := c.sessions[cookie.Value]
	if !ok || !time.Now().Before(current.expires) {
		return ""
	}
	if !allowed {
		return ""
	}
	current.checked = now
	c.sessions[cookie.Value] = current
	return current.subject
}

func (c *consoleCAS) liveAdmin(ctx context.Context, session consoleSession) bool {
	ctx, cancel := context.WithTimeout(oidc.ClientContext(ctx, c.provider.http), 4*time.Second)
	defer cancel()
	provider, _, err := c.provider.discovery(ctx)
	if err != nil {
		return false
	}
	var metadata struct {
		UserInfo string `json:"userinfo_endpoint"`
	}
	if provider.Claims(&metadata) != nil || !c.provider.ownsEndpoint(metadata.UserInfo) {
		return false
	}
	info, err := provider.UserInfo(ctx, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: session.token}))
	var profile struct {
		Role string `json:"role"`
	}
	return err == nil && info.Subject == session.subject && info.Claims(&profile) == nil && profile.Role == "admin"
}
