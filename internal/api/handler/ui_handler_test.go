package handler

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"task-queue-system/internal/config"
)

func extractInlineScript(html string) string {
	const open = "<script>"
	const close = "</script>"
	start := strings.Index(html, open)
	if start < 0 {
		return ""
	}
	start += len(open)
	end := strings.Index(html[start:], close)
	if end < 0 {
		return ""
	}
	return html[start : start+end]
}

func TestAppHTMLInlineScriptSyntax(t *testing.T) {
	script := extractInlineScript(appHTML)
	if script == "" {
		t.Fatal("appHTML has no inline script block")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "app.js")
	if err := os.WriteFile(path, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("node", "--check", path).CombinedOutput()
	if err != nil {
		t.Fatalf("embedded UI script syntax error: %v\n%s", err, out)
	}
}

func TestLoginPageInlineScriptSyntax(t *testing.T) {
	script := extractInlineScript(loginPageHTML)
	if script == "" {
		t.Fatal("loginPageHTML has no inline script block")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "login.js")
	if err := os.WriteFile(path, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("node", "--check", path).CombinedOutput()
	if err != nil {
		t.Fatalf("login page script syntax error: %v\n%s", err, out)
	}
}

func TestLoginPageDemoCardsOnlyForLocalAccounts(t *testing.T) {
	h, _ := newSessionHandler(5)
	h.SetReadonlyCredentials("viewer", "viewer123")
	req := httptest.NewRequest(http.MethodGet, "/login", nil)

	t.Setenv("DEMO_LOGIN_ENABLED", "false")
	plain := httptest.NewRecorder()
	h.ServeLoginPage(plain, req)
	if strings.Contains(plain.Body.String(), `data-demo-user="`) || strings.Contains(plain.Body.String(), "viewer123") {
		t.Fatal("demo credentials appeared when demo login is disabled")
	}

	t.Setenv("DEMO_LOGIN_ENABLED", "true")
	demo := httptest.NewRecorder()
	h.ServeLoginPage(demo, req)
	for _, expected := range []string{`data-demo-user="admin"`, `data-demo-user="viewer"`, `href="/client/register"`} {
		if !strings.Contains(demo.Body.String(), expected) {
			t.Fatalf("demo login page missing %q", expected)
		}
	}

	h.SetReadonlyCredentials("viewer", "different-password")
	changed := httptest.NewRecorder()
	h.ServeLoginPage(changed, req)
	if strings.Contains(changed.Body.String(), `data-demo-user="`) {
		t.Fatal("demo cards appeared for non-demo account credentials")
	}
}

func TestLoginPageShowsSSOAndHidesLocalFormWhenRequired(t *testing.T) {
	h, _ := newSessionHandler(5)
	h.SetOIDC(&config.Config{OIDCIssuerURL: "https://id.example.com", OIDCRequireSSO: true})
	rec := httptest.NewRecorder()
	h.ServeLoginPage(rec, httptest.NewRequest(http.MethodGet, "/login", nil))
	page := rec.Body.String()
	if !strings.Contains(page, `href="/api/v1/oidc/login"`) || !strings.Contains(page, `<div id="local-login" style="display:none">`) {
		t.Fatal("SSO-only login page did not show organization sign-in and hide local credentials")
	}
}

func TestClientDashboardInlineScriptSyntax(t *testing.T) {
	script := extractInlineScript(clientDashboardHTML)
	if script == "" {
		t.Fatal("client dashboard has no inline script block")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	path := filepath.Join(t.TempDir(), "client-dashboard.js")
	if err := os.WriteFile(path, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("node", "--check", path).CombinedOutput()
	if err != nil {
		t.Fatalf("client dashboard script syntax error: %v\n%s", err, out)
	}
}

func TestClientDashboardJobFlows(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	script := extractInlineScript(clientDashboardHTML)
	start := strings.Index(script, "// ── Start ─")
	if start < 0 {
		t.Fatal("client dashboard startup marker missing")
	}
	const prelude = `
const elements = {};
globalThis.localStorage = {getItem: () => 'tenant-key'};
globalThis.window = {location: {}};
globalThis.document = {getElementById: id => elements[id] ||= {
  value: '', disabled: false, innerHTML: '', textContent: '',
  classList: {classes: new Set(), add(v) {this.classes.add(v)}, remove(v) {this.classes.delete(v)}, toggle(v, force) {if(force) this.classes.add(v); else this.classes.delete(v)}}
}};
let requestedURL = '';
globalThis.fetch = async url => {
  requestedURL = url;
  return {ok: true, json: async () => ({jobs: [], total: 35})};
};
`
	const checks = `
jobTypeRegistry.custom = {handler: 'http', external: true};
if (validatePayload({text: 'hello'}, 'custom') !== null) throw new Error('external payload rejected');
if (validatePayload({text: 'hello'}, 'http') === null) throw new Error('built-in HTTP URL no longer required');
document.getElementById('job-type').value = 'custom';
onJobTypeChange();
if (document.getElementById('job-payload').value !== '{}') throw new Error('external JSON editor not shown');
if (!document.getElementById('payload-mode-toggle').classList.classes.has('hidden')) throw new Error('external mode toggle visible');
if (escHtml('<img src=x>') !== '&lt;img src=x&gt;') throw new Error('HTML escaping failed');
jobsPage = 1;
loadJobs().then(() => {
  if (!requestedURL.includes('page=2')) throw new Error('second page was not requested');
  if (!document.getElementById('jobs-next').disabled) throw new Error('last-page Next button enabled');
}).catch(err => {console.error(err); process.exitCode = 1});
`
	path := filepath.Join(t.TempDir(), "client-dashboard-flows.js")
	if err := os.WriteFile(path, []byte(prelude+script[:start]+checks), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("node", path).CombinedOutput()
	if err != nil {
		t.Fatalf("client dashboard job flow failed: %v\n%s", err, out)
	}
}
