package handler

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"task-queue-system/internal/api/middleware"
	"task-queue-system/internal/config"
)

func signOIDCTestToken(t *testing.T, key *rsa.PrivateKey, claims map[string]any) string {
	t.Helper()
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "test", "typ": "JWT"})
	payload, _ := json.Marshal(claims)
	message := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload)
	digest := sha256.Sum256([]byte(message))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return message + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func TestOIDCLoginValidatesTokenAndGroup(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var issuer, nonce, group string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]string{
				"issuer": issuer, "authorization_endpoint": issuer + "/authorize",
				"token_endpoint": issuer + "/token", "jwks_uri": issuer + "/keys",
			})
		case "/keys":
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
				"kty": "RSA", "kid": "test", "use": "sig", "alg": "RS256",
				"n": base64.RawURLEncoding.EncodeToString(key.PublicKey.N.Bytes()),
				"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.PublicKey.E)).Bytes()),
			}}})
		case "/token":
			if err := r.ParseForm(); err != nil || r.Form.Get("code_verifier") == "" {
				http.Error(w, "PKCE verifier missing", http.StatusBadRequest)
				return
			}
			token := signOIDCTestToken(t, key, map[string]any{
				"iss": issuer, "sub": "subject-1", "aud": "client", "exp": time.Now().Add(time.Hour).Unix(),
				"iat": time.Now().Unix(), "nonce": nonce, "groups": []string{group},
			})
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "access", "token_type": "Bearer", "expires_in": 3600, "id_token": token})
		default:
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()
	issuer = provider.URL

	h, sessions := newSessionHandler(10)
	h.SetOIDC(&config.Config{
		OIDCIssuerURL: issuer, OIDCClientID: "client", OIDCClientSecret: "secret",
		OIDCRedirectURL: "http://localhost:8080/api/v1/oidc/callback",
		OIDCAdminGroup:  "operators", OIDCViewerGroup: "viewers",
	})
	for _, tc := range []struct {
		group    string
		want     string
		code     int
		badNonce bool
	}{{"operators", middleware.RoleAdmin, http.StatusSeeOther, false}, {"viewers", middleware.RoleViewer, http.StatusSeeOther, false}, {"unmapped", "", http.StatusForbidden, false}, {"nonce-mismatch", "", http.StatusUnauthorized, true}} {
		t.Run(tc.group, func(t *testing.T) {
			group = tc.group
			start := httptest.NewRecorder()
			h.StartOIDCLogin(start, httptest.NewRequest(http.MethodGet, "/api/v1/oidc/login", nil))
			if start.Code != http.StatusFound {
				t.Fatalf("start returned %d: %s", start.Code, start.Body.String())
			}
			authorize, err := url.Parse(start.Header().Get("Location"))
			if err != nil {
				t.Fatal(err)
			}
			nonce = authorize.Query().Get("nonce")
			if tc.badNonce {
				nonce = "wrong-nonce"
			}
			if nonce == "" || authorize.Query().Get("code_challenge") == "" {
				t.Fatal("OIDC nonce or PKCE challenge missing")
			}
			callbackURL := "/api/v1/oidc/callback?code=ok&state=" + url.QueryEscape(authorize.Query().Get("state"))
			request := httptest.NewRequest(http.MethodGet, callbackURL, nil)
			request.AddCookie(start.Result().Cookies()[0])
			callback := httptest.NewRecorder()
			h.OIDCCallback(callback, request)
			if callback.Code != tc.code {
				t.Fatalf("callback returned %d: %s", callback.Code, callback.Body.String())
			}
			if tc.want != "" {
				var sessionCookie *http.Cookie
				for _, c := range callback.Result().Cookies() {
					if c.Name == middleware.SessionCookieName {
						sessionCookie = c
					}
				}
				if sessionCookie == nil {
					t.Fatal("operator session cookie missing")
				}
				sess, ok := sessions.Get(sessionCookie.Value)
				if !ok || sess.Role != tc.want {
					t.Fatalf("session role mismatch: %v", ok)
				}
			}
		})
	}

	invalid := httptest.NewRecorder()
	start := httptest.NewRecorder()
	h.StartOIDCLogin(start, httptest.NewRequest(http.MethodGet, "/api/v1/oidc/login", nil))
	request := httptest.NewRequest(http.MethodGet, "/api/v1/oidc/callback?code=ok&state=wrong", nil)
	request.AddCookie(start.Result().Cookies()[0])
	h.OIDCCallback(invalid, request)
	if invalid.Code != http.StatusUnauthorized || !strings.Contains(invalid.Body.String(), "invalid login state") {
		t.Fatalf("invalid state was accepted: %d", invalid.Code)
	}
}

func TestOIDCFlowCookieUsesHostPrefixOnHTTPS(t *testing.T) {
	cookie := (&oidcClient{redirectURL: "https://queue.example.com/api/v1/oidc/callback"}).flowCookie("value", 300)
	if cookie.Name != "__Host-"+oidcFlowCookieName || !cookie.Secure || !cookie.HttpOnly || cookie.Path != "/" || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatal("OIDC flow cookie is not protected for HTTPS callbacks")
	}
}
