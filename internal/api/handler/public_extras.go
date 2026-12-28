package handler

const howItWorksHTML = sharedHeader + `
<main class="page-container">
  <header class="page-intro"><span class="page-kicker">The workflow</span><h1>From request to finished job</h1><p>TaskQueue handles background work in stages you can inspect and control. Here is how a task moves through the system.</p></header>
  <div class="public-step"><span class="step-index">1</span><div><h2>Submit work</h2><p>Send a job type and JSON payload through the API or client portal. Set priority, retries, and an optional deduplication key when needed.</p></div></div>
  <div class="public-step"><span class="step-index">2</span><div><h2>Queue and schedule</h2><p>The scheduler holds work until it is due, then promotes it to the active queue. Priority tiers help urgent tasks move first.</p></div></div>
  <div class="public-step"><span class="step-index">3</span><div><h2>Process safely</h2><p>Workers execute the registered job handler. Retry policy and circuit breakers help manage transient failures and unhealthy integrations.</p></div></div>
  <div class="public-step"><span class="step-index">4</span><div><h2>Observe and recover</h2><p>Follow status and progress in the dashboard or event stream. Jobs that exhaust retries move to the dead letter queue for inspection.</p></div></div>
  <div class="public-cta"><div><h2>Ready to try the flow?</h2><p>Create a tenant, then submit your first job from the portal.</p></div><a class="btn" href="/#register">Get an API key</a></div>
</main>
</body></html>`

const useCasesHTML = sharedHeader + `
<main class="page-container">
  <header class="page-intro"><span class="page-kicker">Where it fits</span><h1>Keep slow work out of the request path</h1><p>Use the queue when a task needs to run after a user action, on a schedule, or with room to retry safely.</p></header>
  <section class="public-grid" aria-label="Common uses">
    <article class="public-card"><i class="fas fa-envelope" aria-hidden="true"></i><h2>Notifications</h2><p>Dispatch email or webhook jobs after an event and keep the user-facing request responsive.</p></article>
    <article class="public-card"><i class="fas fa-image" aria-hidden="true"></i><h2>Media processing</h2><p>Run image work in the background and check progress or final status from the client portal.</p></article>
    <article class="public-card"><i class="fas fa-file-export" aria-hidden="true"></i><h2>Data exports</h2><p>Start long-running exports as jobs and inspect failures without tying up a browser request.</p></article>
    <article class="public-card"><i class="fas fa-diagram-project" aria-hidden="true"></i><h2>Dependent tasks</h2><p>Model workflows where one task must complete before another begins.</p></article>
    <article class="public-card"><i class="fas fa-arrows-rotate" aria-hidden="true"></i><h2>External APIs</h2><p>Use retries and circuit breakers around calls that can fail or temporarily slow down.</p></article>
    <article class="public-card"><i class="fas fa-clock" aria-hidden="true"></i><h2>Scheduled work</h2><p>Queue work for later processing and track it alongside immediate jobs.</p></article>
  </section>
  <div class="public-cta"><div><h2>Explore the API</h2><p>Read the job lifecycle and integration examples.</p></div><a class="btn" href="/docs">Read documentation</a></div>
</main>
</body></html>`
