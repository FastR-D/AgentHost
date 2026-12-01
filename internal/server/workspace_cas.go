package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

// The Harness gateway delegates user JWT verification to Bun. This verifier
// applies FastCAS's access-token policy to the Go workspace service endpoint,
// using OIDC discovery/JWKS and live introspection as the FastCAS SDK does.
type workspaceCAS struct {
	issuer, clientID, secret, researchClientID string
	http                                       *http.Client
	mu                                         sync.Mutex
	provider                                   *oidc.Provider
	introspection                              string
}

func fastCASSetting(name string) string {
	if v, ok := os.LookupEnv("AGENTHOST_" + name); ok {
		return strings.TrimSpace(v)
	}
	return strings.TrimSpace(os.Getenv(name))
}

func workspaceCASFromEnv() *workspaceCAS {
	issuer, clientID, secret := fastCASSetting("FASTCAS_ISSUER"), fastCASSetting("FASTCAS_CLIENT_ID"), fastCASSetting("FASTCAS_CLIENT_SECRET")
	u, err := url.Parse(issuer)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || clientID == "" || secret == "" {
		return nil
	}
	loopback := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback && fastCASSetting("FASTCAS_ALLOW_LOOPBACK_HTTP") == "true") {
		return nil
	}
	researchClientID := strings.TrimSpace(os.Getenv("AGENTHOST_FASTRESEARCH_CLIENT_ID"))
	if researchClientID == "" {
		researchClientID = "fastresearch"
	}
	return &workspaceCAS{issuer: issuer, clientID: clientID, secret: secret, researchClientID: researchClientID,
		http: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

func (c *workspaceCAS) ownsEndpoint(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.User == nil && u.Fragment == "" && u.Scheme+"://"+u.Host == c.issuer
}

func (c *workspaceCAS) discovery(ctx context.Context) (*oidc.Provider, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.provider != nil {
		return c.provider, c.introspection, nil
	}
	p, err := oidc.NewProvider(ctx, c.issuer)
	if err != nil {
		return nil, "", err
	}
	var metadata struct {
		JWKS          string `json:"jwks_uri"`
		Introspection string `json:"introspection_endpoint"`
	}
	if err = p.Claims(&metadata); err != nil {
		return nil, "", err
	}
	for _, raw := range []string{metadata.JWKS, metadata.Introspection} {
		if !c.ownsEndpoint(raw) {
			return nil, "", errors.New("FastCAS endpoint does not belong to issuer")
		}
	}
	c.provider, c.introspection = p, metadata.Introspection
	return p, metadata.Introspection, nil
}

func (c *workspaceCAS) verify(ctx context.Context, raw string) error {
	ctx, cancel := context.WithTimeout(oidc.ClientContext(ctx, c.http), 10*time.Second)
	defer cancel()
	provider, introspection, err := c.discovery(ctx)
	if err != nil {
		return err
	}
	verified, err := provider.Verifier(&oidc.Config{ClientID: c.clientID, SupportedSigningAlgs: []string{"RS256"}}).Verify(ctx, raw)
	if err != nil {
		return err
	}
	var claims struct {
		Subject  string   `json:"sub"`
		ClientID string   `json:"client_id"`
		Scope    string   `json:"scope"`
		TokenUse string   `json:"token_use"`
		Service  bool     `json:"service"`
		IssuedAt *float64 `json:"iat"`
	}
	if err = verified.Claims(&claims); err != nil {
		return err
	}
	if !claims.Service || claims.ClientID != c.researchClientID || claims.Subject == "" || claims.TokenUse != "access" || claims.IssuedAt == nil || *claims.IssuedAt > float64(time.Now().Unix())+60 || !workspaceContains(strings.Fields(claims.Scope), "workspace:read") {
		return errors.New("invalid FastResearch service claims")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, introspection, strings.NewReader(url.Values{"token": {raw}}.Encode()))
	if err != nil {
		return err
	}
	req.SetBasicAuth(url.QueryEscape(c.clientID), url.QueryEscape(c.secret))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	response, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return errors.New("FastCAS introspection failed")
	}
	var live struct {
		Active   bool     `json:"active"`
		Subject  string   `json:"sub"`
		ClientID string   `json:"client_id"`
		Audience []string `json:"aud"`
		Scope    string   `json:"scope"`
	}
	if err = json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&live); err != nil {
		return err
	}
	if !live.Active || live.Subject != claims.Subject || live.ClientID != claims.ClientID || !workspaceContains(live.Audience, c.clientID) || !workspaceContains(strings.Fields(live.Scope), "workspace:read") {
		return errors.New("FastResearch service token is inactive")
	}
	return nil
}

func workspaceContains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
