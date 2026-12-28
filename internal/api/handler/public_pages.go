package handler

import (
	"net/http"
	"strings"
)

func writePublicPage(w http.ResponseWriter, title, page string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	page = strings.Replace(page, "<title>TaskQueue</title>", "<title>"+title+" — TaskQueue</title>", 1)
	w.Write([]byte(withTheme(page)))
}

func (h *JobHandler) ServeFeaturesPage(w http.ResponseWriter, r *http.Request) {
	writePublicPage(w, "Features", featuresHTML)
}

func (h *JobHandler) ServeDocsPage(w http.ResponseWriter, r *http.Request) {
	writePublicPage(w, "Documentation", docsHTML)
}

func (h *JobHandler) ServeSDKPage(w http.ResponseWriter, r *http.Request) {
	writePublicPage(w, "Developer SDK", sdkHTML)
}

func (h *JobHandler) ServeHowItWorksPage(w http.ResponseWriter, r *http.Request) {
	writePublicPage(w, "How it works", howItWorksHTML)
}

func (h *JobHandler) ServeUseCasesPage(w http.ResponseWriter, r *http.Request) {
	writePublicPage(w, "Use cases", useCasesHTML)
}

const sharedHeader = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8">
  <meta name="viewport" content="width=device-width,initial-scale=1">
  <title>TaskQueue</title>
  <link href="https://fonts.googleapis.com/css2?family=Outfit:wght@300;400;500;600;700;800;900&family=Inter:wght@400;500&display=swap" rel="stylesheet">
  <link rel="stylesheet" href="https://cdnjs.cloudflare.com/ajax/libs/font-awesome/6.5.1/css/all.min.css">
  <style>
    *{margin:0;padding:0;box-sizing:border-box}
    :root{
      --bg:#05080f;--bg2:#0a0f1e;--surface:rgba(26,34,54,0.5);--surface2:rgba(31,42,64,0.8);
      --border:rgba(255,255,255,0.07);--border-h:rgba(255,255,255,0.14);
      --text:#f8fafc;--muted:#94a3b8;--muted2:#64748b;
      --accent:#6366f1;--accent2:#818cf8;--accent3:#c084fc;--accent4:#38bdf8;
      --good:#34d399;--bad:#f87171;--warn:#fbbf24;
    }
    body{font-family:'Outfit','Inter',sans-serif;background:var(--bg);color:var(--text);min-height:100vh;overflow-x:hidden}
    ::-webkit-scrollbar{width:6px}
    ::-webkit-scrollbar-thumb{background:rgba(99,102,241,.4);border-radius:3px}

    /* ── Ambient background ── */
    body::before{
      content:'';position:fixed;inset:0;z-index:-1;
      background:
        radial-gradient(ellipse 80% 60% at 20% -10%,rgba(99,102,241,.18) 0%,transparent 60%),
        radial-gradient(ellipse 60% 50% at 85% 10%,rgba(192,132,252,.12) 0%,transparent 55%),
        radial-gradient(ellipse 50% 40% at 50% 90%,rgba(56,189,248,.08) 0%,transparent 50%);
    }

    /* ── Navbar ── */
    nav{
      position:fixed;top:0;left:0;right:0;z-index:100;
      display:flex;align-items:center;justify-content:space-between;
      padding:0 clamp(20px,5vw,80px);height:68px;
      background:rgba(5,8,15,0.7);backdrop-filter:blur(20px);
      border-bottom:1px solid var(--border);
    }
    .nav-brand{display:flex;align-items:center;gap:12px;text-decoration:none}
    .nav-logo{
      width:38px;height:38px;border-radius:10px;
      background:linear-gradient(135deg,var(--accent),var(--accent3));
      display:flex;align-items:center;justify-content:center;
      box-shadow:0 6px 20px rgba(99,102,241,.4);
    }
    .nav-logo i{color:#fff;font-size:17px}
    .nav-brand h1{font-size:18px;font-weight:700;color:var(--text)}
    .nav-links{display:flex;align-items:center;gap:8px}
    .nav-links a{
      color:var(--muted);text-decoration:none;font-size:14px;font-weight:500;
      padding:8px 14px;border-radius:8px;transition:all .2s;
    }
    .nav-links a:hover{color:var(--text);background:rgba(255,255,255,.06)}
    .nav-cta{
      background:linear-gradient(135deg,var(--accent),var(--accent3));
      color:#fff !important;border-radius:10px !important;
      box-shadow:0 4px 16px rgba(99,102,241,.35);
    }
    .nav-cta:hover{opacity:.9;transform:translateY(-1px)}
    
    .page-container {
        padding: 120px clamp(20px, 5vw, 80px) 80px;
        max-width: 1000px;
        margin: 0 auto;
    }
    .page-container h1 { font-size: 42px; font-weight: 800; margin-bottom: 24px; color: var(--text); }
    .page-container h2 { font-size: 28px; font-weight: 700; margin-top: 48px; margin-bottom: 16px; color: var(--accent2); }
    .page-container p { font-size: 16px; color: var(--muted); margin-bottom: 24px; line-height: 1.7; }
    .page-container ul { margin-left: 24px; margin-bottom: 24px; color: var(--muted); line-height: 1.7; }
    .page-container li { margin-bottom: 8px; }
    .page-container pre { background: var(--surface2); padding: 16px; border-radius: 8px; margin-bottom: 24px; overflow-x: auto; color: var(--text); border: 1px solid var(--border); }
    .page-container code { font-family: 'SF Mono', monospace; font-size: 14px; }
    .btn { display: inline-block; background: var(--surface2); color: var(--text); padding: 10px 20px; text-decoration: none; border-radius: 8px; border: 1px solid var(--border); transition: all .2s; }
    .btn:hover { background: rgba(255,255,255,0.1); border-color: var(--border-h); }
    .page-container{max-width:1120px}
    .page-intro{max-width:720px;margin-bottom:42px}
    .page-kicker{display:inline-block;color:var(--accent2);font-size:13px;font-weight:700;letter-spacing:.12em;text-transform:uppercase;margin-bottom:14px}
    .page-container .page-intro h1{font-size:clamp(34px,5vw,54px);line-height:1.12;margin-bottom:16px}
    .page-container .page-intro p{font-size:18px;margin-bottom:0}
    .public-grid{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:18px;margin:32px 0 56px}
    .public-card{background:var(--surface);border:1px solid var(--border);border-radius:20px;padding:26px;min-width:0;transition:transform .2s,border-color .2s}
    .public-card:hover{transform:translateY(-3px);border-color:var(--accent2)}
    .public-card i{display:inline-flex;align-items:center;justify-content:center;width:42px;height:42px;border-radius:12px;background:rgba(99,102,241,.12);color:var(--accent2);margin-bottom:20px}
    .page-container .public-card h2{font-size:20px;color:var(--text);margin:0 0 10px}
    .page-container .public-card p{font-size:16px;line-height:1.65;margin:0}
    .public-step{display:grid;grid-template-columns:48px 1fr;gap:18px;padding:26px 0;border-top:1px solid var(--border)}
    .step-index{display:flex;align-items:center;justify-content:center;width:44px;height:44px;border-radius:12px;background:rgba(99,102,241,.15);color:var(--accent2);font-weight:800}
    .page-container .public-step h2{font-size:23px;color:var(--text);margin:0 0 8px}
    .page-container .public-step p{margin:0}
    .public-cta{background:var(--surface);border:1px solid var(--border);border-radius:22px;padding:32px;margin-top:36px;display:flex;align-items:center;justify-content:space-between;gap:20px}
    .page-container .public-cta h2{font-size:24px;color:var(--text);margin:0 0 6px}
    .page-container .public-cta p{margin:0}
    .public-cta .btn{background:var(--accent);color:#fff;white-space:nowrap;border-color:transparent}
    @media(max-width:820px){.public-grid{grid-template-columns:repeat(2,minmax(0,1fr))}.nav-links{gap:2px}.nav-links a{padding:8px}}
    @media(max-width:620px){nav{height:auto;min-height:68px;flex-wrap:wrap;padding:12px 20px}.nav-links{width:100%;overflow-x:auto}.nav-links a{white-space:nowrap}.page-container{padding-top:150px}.public-grid{grid-template-columns:1fr}.public-cta{display:block}.public-cta .btn{margin-top:20px}}
  </style>
</head>
<body>
<nav>
  <a class="nav-brand" href="/">
    <div class="nav-logo"><i class="fas fa-bolt"></i></div>
    <h1>TaskQueue</h1>
  </a>
  <div class="nav-links">
    <a href="/features">Features</a>
    <a href="/how-it-works">How it works</a>
    <a href="/use-cases">Use cases</a>
    <a href="/docs">Docs</a>
    <a href="/docs/sdk">Dev SDK</a>
    <a href="/ui">Operator UI</a>
    <a href="/client/login">Sign In</a>
    <a href="/#register" class="nav-cta">Get Started</a>
  </div>
</nav>
`

const featuresHTML = sharedHeader + `
<main class="page-container">
  <header class="page-intro"><span class="page-kicker">Capabilities</span><h1>Tools for work that cannot wait on a request</h1><p>Control how jobs are queued, processed, and recovered. Use the portal to keep the whole flow visible.</p></header>
  <section class="public-grid" aria-label="Queue features">
    <article class="public-card"><i class="fas fa-list-ol" aria-hidden="true"></i><h2>Priority queues</h2><p>Choose high, medium, or low priority to put urgent work ahead of routine tasks.</p></article>
    <article class="public-card"><i class="fas fa-arrows-rotate" aria-hidden="true"></i><h2>Retries with backoff</h2><p>Give a failed job another chance without repeatedly hammering a downstream service.</p></article>
    <article class="public-card"><i class="fas fa-shield-halved" aria-hidden="true"></i><h2>Circuit breakers</h2><p>Pause a failing job handler until the underlying service is healthy again.</p></article>
    <article class="public-card"><i class="fas fa-box-archive" aria-hidden="true"></i><h2>Dead letter queue</h2><p>Inspect jobs that exhausted their retries and replay them after the issue is fixed.</p></article>
    <article class="public-card"><i class="fas fa-gauge" aria-hidden="true"></i><h2>Concurrency limits</h2><p>Set a maximum number of running jobs per type to protect downstream systems.</p></article>
    <article class="public-card"><i class="fas fa-satellite-dish" aria-hidden="true"></i><h2>Live events</h2><p>Follow job status in the dashboard and receive updates through the event stream.</p></article>
  </section>
  <div class="public-cta"><div><h2>See the workflow</h2><p>Follow a task from submission to completion.</p></div><a href="/how-it-works" class="btn">How it works</a></div>
</main>
</body>
</html>`

const docsHTML = sharedHeader + `
<main class="page-container doc-page">
  <header class="doc-hero"><span class="page-kicker">Documentation</span><h1>Build with TaskQueue</h1><p>Learn the job lifecycle, send your first request, and find the right integration path for your service.</p><div class="doc-hero-actions"><a class="btn doc-primary" href="/#register">Get an API key</a><a class="btn" href="/swagger/">API reference</a></div></header>
  <div class="docs-layout">
    <aside class="docs-sidebar" aria-label="On this page"><strong>On this page</strong><a href="#concepts">Core concepts</a><a href="#lifecycle">Job lifecycle</a><a href="#first-request">First API request</a><a href="#resources">More resources</a><div class="docs-sidebar-note"><i class="fas fa-book-open" aria-hidden="true"></i><span>Using Go? <a href="/docs/sdk">See the SDK guide</a></span></div></aside>
    <div class="docs-content">
      <section id="concepts" class="doc-section"><span class="doc-section-kicker">01 / Understand</span><h2>Core concepts</h2><p>Each job belongs to a tenant and carries the details a worker needs to process it.</p><dl class="concept-list"><div><dt>Tenant ID</dt><dd>The identifier for your organization. Jobs and metrics are scoped to the tenant.</dd></div><div><dt>Job type</dt><dd>The registered handler that processes work, such as <code>email</code> or <code>http</code>.</dd></div><div><dt>Payload</dt><dd>JSON data passed to the selected worker when it runs.</dd></div><div><dt>Deduplication key</dt><dd>An optional <code>dedup_key</code> that rejects another submission with the same key.</dd></div></dl></section>
      <section id="lifecycle" class="doc-section"><span class="doc-section-kicker">02 / Follow</span><h2>Job lifecycle</h2><p>A job begins as <code>pending</code>. The scheduler makes it available when due, and a worker moves it to <code>processing</code>. It finishes as <code>completed</code> or <code>failed</code>; failed work can retry under your policy.</p><div class="lifecycle-track" aria-label="Pending, processing, then completed or failed"><span>Pending</span><span>Processing</span><span>Completed or failed</span></div></section>
      <section id="first-request" class="doc-section"><span class="doc-section-kicker">03 / Build</span><h2>Send your first job</h2><p>Include your API key in the <code>X-API-Key</code> header. Send a job type and JSON payload to <code>POST /jobs</code>.</p><div class="code-panel"><div class="code-panel-label"><span>cURL · POST /jobs</span><span>JSON request</span></div><pre><code>curl -X POST https://your-taskqueue.com/jobs \
  -H "X-API-Key: YOUR_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"type":"email","payload":{"to":"user@example.com"}}'</code></pre></div><p class="doc-note">The <code>email</code> handler in the included demo logs the message; it does not send real SMTP mail.</p></section>
      <section id="resources" class="doc-section"><span class="doc-section-kicker">04 / Explore</span><h2>More resources</h2><div class="resource-links"><a href="/swagger/"><span><strong>API reference</strong><small>Explore endpoints and request shapes</small></span><i class="fas fa-arrow-up-right-from-square" aria-hidden="true"></i></a><a href="/docs/sdk"><span><strong>Go SDK guide</strong><small>Use the typed client from Go</small></span><i class="fas fa-arrow-up-right-from-square" aria-hidden="true"></i></a><a href="/how-it-works"><span><strong>How it works</strong><small>See the queue from start to finish</small></span><i class="fas fa-arrow-up-right-from-square" aria-hidden="true"></i></a></div></section>
    </div>
  </div>
</main>
</body>
</html>`

const sdkHTML = sharedHeader + `
<main class="page-container doc-page">
  <header class="doc-hero"><span class="page-kicker">Go SDK</span><h1>Use the typed Go client</h1><p>The client in <code>pkg/tq</code> handles API key headers and JSON for job requests.</p><div class="doc-hero-actions"><a class="btn doc-primary" href="/#register">Get an API key</a><a class="btn" href="/docs">API basics</a></div></header>
  <div class="docs-layout">
    <aside class="docs-sidebar" aria-label="On this page"><strong>On this page</strong><a href="#sdk-import">Import</a><a href="#sdk-client">Create a client</a><a href="#sdk-submit">Submit a job</a><a href="#sdk-status">Read status</a><a href="#sdk-cancel">Cancel a job</a><div class="docs-sidebar-note"><i class="fas fa-code" aria-hidden="true"></i><span>Need raw HTTP? <a href="/docs#first-request">See the API example</a></span></div></aside>
    <div class="docs-content">
      <section id="sdk-import" class="doc-section"><span class="doc-section-kicker">01 / Prepare</span><h2>Import the package</h2><p>Use the SDK module path in your Go service.</p><div class="code-panel"><div class="code-panel-label"><span>Go · import</span></div><pre><code>import "github.com/fewzfewz/task_queue_system/pkg/tq"</code></pre></div></section>
      <section id="sdk-client" class="doc-section"><span class="doc-section-kicker">02 / Connect</span><h2>Create a client</h2><p>Pass the TaskQueue server URL and your tenant API key.</p><div class="code-panel"><div class="code-panel-label"><span>Go · client</span></div><pre><code>client := tq.NewClient("https://your-taskqueue.com", "YOUR_API_KEY")</code></pre></div></section>
      <section id="sdk-submit" class="doc-section"><span class="doc-section-kicker">03 / Submit</span><h2>Queue a job</h2><p>Call <code>Submit</code> with a <code>SubmitJobRequest</code>. Priority accepts <code>high</code>, <code>medium</code>, or <code>low</code>.</p><div class="code-panel"><div class="code-panel-label"><span>Go · submit job</span></div><pre><code>job, err := client.Submit(context.Background(), tq.SubmitJobRequest{
    Type:     "email",
    Payload:  map[string]interface{}{"to": "user@example.com"},
    Priority: "high",
})</code></pre></div></section>
      <section id="sdk-status" class="doc-section"><span class="doc-section-kicker">04 / Observe</span><h2>Read job status</h2><p>Use the returned job ID to retrieve status and progress.</p><div class="code-panel"><div class="code-panel-label"><span>Go · get job</span></div><pre><code>status, err := client.GetJob(context.Background(), job.ID)
fmt.Printf("Status: %s, Progress: %.0f%%\n", status.Status, status.Progress)</code></pre></div></section>
      <section id="sdk-cancel" class="doc-section"><span class="doc-section-kicker">05 / Control</span><h2>Cancel a job</h2><p>Call <code>Cancel</code> when a pending or executing job should stop.</p><div class="code-panel"><div class="code-panel-label"><span>Go · cancel job</span></div><pre><code>err := client.Cancel(context.Background(), job.ID)</code></pre></div></section>
    </div>
  </div>
</main>
</body>
</html>`
