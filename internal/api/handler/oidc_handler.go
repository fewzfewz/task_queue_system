package handler

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
	"task-queue-system/internal/api/middleware"
	"task-queue-system/internal/config"
)

const oidcFlowCookieName = "tq_oidc_flow"

type oidcClient struct {
	issuerURL    string
	clientID     string
	clientSecret string
	redirectURL  string
	adminGroup   string
	viewerGroup  string
	mu           sync.Mutex
	oauth        *oauth2.Config
	verifier     *oidc.IDTokenVerifier
}

type oidcFlow struct {
	State    string `json:"state"`
	Nonce    string `json:"nonce"`
	Verifier string `json:"verifier"`
	Created  int64  `json:"created"`
}

func newOIDCClient(cfg *config.Config) *oidcClient {
	return &oidcClient{
		issuerURL: cfg.OIDCIssuerURL, clientID: cfg.OIDCClientID,
		clientSecret: cfg.OIDCClientSecret, redirectURL: cfg.OIDCRedirectURL,
		adminGroup: cfg.OIDCAdminGroup, viewerGroup: cfg.OIDCViewerGroup,
	}
}

func (c *oidcClient) provider(ctx context.Context) (*oauth2.Config, *oidc.IDTokenVerifier, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.oauth == nil {
		provider, err := oidc.NewProvider(ctx, c.issuerURL)
		if err != nil {
			return nil, nil, err
		}
		c.oauth = &oauth2.Config{
			ClientID: c.clientID, ClientSecret: c.clientSecret,
			RedirectURL: c.redirectURL, Endpoint: provider.Endpoint(),
			Scopes: []string{oidc.ScopeOpenID, "profile", "email"},
		}
		c.verifier = provider.Verifier(&oidc.Config{ClientID: c.clientID})
	}
	return c.oauth, c.verifier, nil
}

func oidcRandom() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (c *oidcClient) flowCookie(value string, maxAge int) *http.Cookie {
	secure := strings.HasPrefix(c.redirectURL, "https://")
	name := oidcFlowCookieName
	if secure {
		name = "__Host-" + name
	}
	return &http.Cookie{
		Name: name, Value: value, Path: "/", HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode, MaxAge: maxAge,
	}
}

// StartOIDCLogin begins the authorization-code flow with PKCE and a one-use
// state/nonce pair stored in a short-lived, HTTP-only browser cookie.
func (h *JobHandler) StartOIDCLogin(w http.ResponseWriter, r *http.Request) {
	if h.oidcClient == nil {
		http.NotFound(w, r)
		return
	}
	if !h.loginLimiter.Allow(h.clientIP(r)) {
		http.Error(w, "too many login attempts", http.StatusTooManyRequests)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	oauth, _, err := h.oidcClient.provider(ctx)
	if err != nil {
		h.logger.Error("OIDC discovery failed", "error", err)
		http.Error(w, "identity provider unavailable", http.StatusBadGateway)
		return
	}
	state, err := oidcRandom()
	if err != nil {
		http.Error(w, "login unavailable", http.StatusInternalServerError)
		return
	}
	nonce, err := oidcRandom()
	if err != nil {
		http.Error(w, "login unavailable", http.StatusInternalServerError)
		return
	}
	flow := oidcFlow{State: state, Nonce: nonce, Verifier: oauth2.GenerateVerifier(), Created: time.Now().Unix()}
	encoded, err := json.Marshal(flow)
	if err != nil {
		http.Error(w, "login unavailable", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, h.oidcClient.flowCookie(base64.RawURLEncoding.EncodeToString(encoded), 300))
	http.Redirect(w, r, oauth.AuthCodeURL(state, oauth2.S256ChallengeOption(flow.Verifier), oauth2.SetAuthURLParam("nonce", nonce)), http.StatusFound)
}

// OIDCCallback validates the provider's ID token before issuing a normal
// server-side operator session. Users without a mapped group are denied.
func (h *JobHandler) OIDCCallback(w http.ResponseWriter, r *http.Request) {
	if h.oidcClient == nil {
		http.NotFound(w, r)
		return
	}
	cookie, err := r.Cookie(h.oidcClient.flowCookie("", 0).Name)
	http.SetCookie(w, h.oidcClient.flowCookie("", -1))
	if err != nil || r.URL.Query().Get("error") != "" {
		http.Error(w, "identity login failed", http.StatusUnauthorized)
		return
	}
	data, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil {
		http.Error(w, "invalid login state", http.StatusUnauthorized)
		return
	}
	var flow oidcFlow
	if json.Unmarshal(data, &flow) != nil || flow.State == "" || flow.Nonce == "" || flow.Verifier == "" ||
		time.Since(time.Unix(flow.Created, 0)) > 5*time.Minute || flow.Created > time.Now().Unix() ||
		subtle.ConstantTimeCompare([]byte(flow.State), []byte(r.URL.Query().Get("state"))) != 1 {
		http.Error(w, "invalid login state", http.StatusUnauthorized)
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		http.Error(w, "missing authorization code", http.StatusUnauthorized)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	oauth, verifier, err := h.oidcClient.provider(ctx)
	if err != nil {
		http.Error(w, "identity provider unavailable", http.StatusBadGateway)
		return
	}
	token, err := oauth.Exchange(ctx, code, oauth2.VerifierOption(flow.Verifier))
	if err != nil {
		h.logger.Warn("OIDC code exchange failed", "error", err)
		http.Error(w, "identity login failed", http.StatusUnauthorized)
		return
	}
	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		http.Error(w, "identity token missing", http.StatusUnauthorized)
		return
	}
	idToken, err := verifier.Verify(ctx, rawIDToken)
	if err != nil {
		h.logger.Warn("OIDC ID token rejected", "error", err)
		http.Error(w, "identity token invalid", http.StatusUnauthorized)
		return
	}
	var claims struct {
		Subject string   `json:"sub"`
		Nonce   string   `json:"nonce"`
		Groups  []string `json:"groups"`
	}
	if err := idToken.Claims(&claims); err != nil || claims.Subject == "" || subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(flow.Nonce)) != 1 {
		http.Error(w, "identity claims invalid", http.StatusUnauthorized)
		return
	}
	role := ""
	for _, group := range claims.Groups {
		if h.oidcClient.adminGroup != "" && group == h.oidcClient.adminGroup {
			role = middleware.RoleAdmin
			break
		}
		if h.oidcClient.viewerGroup != "" && group == h.oidcClient.viewerGroup {
			role = middleware.RoleViewer
		}
	}
	if role == "" {
		http.Error(w, "operator access denied", http.StatusForbidden)
		return
	}
	sess, err := h.sessions.Create("oidc:"+claims.Subject, role)
	if err != nil {
		h.logger.Error("failed to create OIDC session", "error", err)
		http.Error(w, "login unavailable", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, sessionCookie(sess.ID, sess.ExpiresAt))
	http.Redirect(w, r, "/ui", http.StatusSeeOther)
}
