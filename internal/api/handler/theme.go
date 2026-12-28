package handler

import "strings"

// withTheme keeps the server-rendered pages on one visual system without
// changing their existing inline application scripts.
func withTheme(page string) string {
	page = strings.Replace(page, "</style>", themeCSS+polishCSS+"</style>", 1)
	if strings.Contains(page, `id="topbar"`) {
		page = strings.Replace(page, `<div class="right">`, `<div class="right">`+themeButton, 1)
	} else if strings.Contains(page, `class="nav-links"`) {
		page = strings.Replace(page, `<div class="nav-links">`, `<button type="button" class="nav-menu-toggle" aria-label="Open menu" aria-expanded="false" aria-controls="public-nav-links"><i class="fas fa-bars" aria-hidden="true"></i><span>Menu</span></button><div class="nav-links" id="public-nav-links">`+themeButton, 1)
		page = strings.Replace(page, "</body>", publicFooter+"</body>", 1)
	} else {
		page = strings.Replace(page, "<body>", "<body>"+themeButton, 1)
	}
	return strings.Replace(page, "</body>", themeScript+"</body>", 1)
}

const themeButton = `<button type="button" class="theme-toggle" aria-label="Switch color theme"><i class="fas fa-sun" aria-hidden="true"></i><span>Theme</span></button>`

const publicFooter = `<footer class="site-footer"><div class="site-footer-main"><a class="footer-brand" href="/"><span class="footer-brand-mark"><i class="fas fa-bolt" aria-hidden="true"></i></span><span>TaskQueue</span></a><p>Reliable background work, with the controls and visibility to keep it moving.</p></div><div class="site-footer-links"><div><strong>Explore</strong><a href="/features">Features</a><a href="/how-it-works">How it works</a><a href="/use-cases">Use cases</a></div><div><strong>Build</strong><a href="/docs">Documentation</a><a href="/docs/sdk">Developer SDK</a><a href="/swagger/">API reference</a></div><div><strong>Access</strong><a href="/client/login">Client portal</a><a href="/ui">Operator UI</a></div></div><div class="site-footer-bottom"><span>TaskQueue</span><span>Built for work that runs beyond a request.</span></div></footer>`

const themeCSS = `
  :root{color-scheme:dark;--theme-panel:#151b2b;--theme-input:#0f1629;--theme-shadow:0 16px 44px rgba(0,0,0,.2)}
  :root[data-theme="light"]{
    color-scheme:light;--bg:#f5f7fc;--bg2:#eaf0f9;--surface:#ffffff;--surface2:#eef2fb;
    --border:#dce3ef;--border-h:#b9c6db;--border-hover:#b9c6db;
    --text:#17213a;--muted:#475569;--muted2:#64748b;
    --accent:#4f46e5;--accent2:#4338ca;--accent3:#7c3aed;--accent4:#0369a1;
    --good:#047857;--bad:#b91c1c;--warn:#92400e;--info:#1d4ed8;
    --good-bg:#ecfdf5;--bad-bg:#fef2f2;--warn-bg:#fffbeb;--info-bg:#eff6ff;
    --good-border:#a7f3d0;--bad-border:#fecaca;--warn-border:#fde68a;--info-border:#bfdbfe;
    --sev-ok:#047857;--sev-ok-bg:#ecfdf5;--sev-ok-border:#a7f3d0;
    --sev-warn:#92400e;--sev-warn-bg:#fffbeb;--sev-warn-border:#fde68a;
    --sev-crit:#b91c1c;--sev-crit-bg:#fef2f2;--sev-crit-border:#fecaca;
    --sev-info:#1d4ed8;--sev-info-bg:#eff6ff;--sev-info-border:#bfdbfe;
    --theme-panel:#fff;--theme-input:#f8faff;--theme-shadow:0 16px 44px rgba(24,39,78,.08)
  }
  :root[data-theme="light"] body::before{opacity:.3}
  :root[data-theme="light"] body{background:var(--bg)}
  :root[data-theme="light"] nav:not(#sidebar){background:rgba(255,255,255,.94)}
  :root[data-theme="light"] #sidebar{background:rgba(255,255,255,.97)}
  :root[data-theme="light"] #topbar{background:rgba(255,255,255,.94)}
  :root[data-theme="light"] .terminal{background:#17213a;color:#f8fafc}
  :root[data-theme="light"] .terminal .tc-cmd{color:#f8fafc}
  :root[data-theme="light"] .feat-card,
  :root[data-theme="light"] .register-card,
  :root[data-theme="light"] .stat-card,
  :root[data-theme="light"] .section-card,
  :root[data-theme="light"] .modal,
  :root[data-theme="light"] .card,
  :root[data-theme="light"] .login-card{background:var(--surface);box-shadow:var(--theme-shadow)}
  :root[data-theme="light"] input,
  :root[data-theme="light"] select,
  :root[data-theme="light"] textarea,
  :root[data-theme="light"] .key-box,
  :root[data-theme="light"] pre,
  :root[data-theme="light"] .code-block{background:var(--theme-input);color:var(--text)}
  :root[data-theme="light"] th{background:#f0f4fb}
  :root[data-theme="light"] tr:hover td{background:#f3f6fc}
  .theme-toggle{position:fixed;right:18px;bottom:18px;z-index:150;display:inline-flex;align-items:center;justify-content:center;gap:8px;min-height:44px;padding:10px 14px;border-radius:999px;border:1px solid var(--border);background:var(--theme-panel);color:var(--text);font:600 13px 'Outfit',sans-serif;box-shadow:var(--theme-shadow);cursor:pointer}
  .theme-toggle:hover{border-color:var(--accent2);color:var(--accent2)}
  .theme-toggle:focus-visible{outline:3px solid var(--accent2);outline-offset:3px}
  .stat-card,.feat-card{min-width:0}
  .stats-grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(100%,205px),1fr));gap:16px}
  .stat-card{display:flex;flex-direction:column;justify-content:space-between;min-height:150px;padding:22px;border-radius:18px;box-shadow:var(--theme-shadow)}
  .stat-card .stat-icon{margin-bottom:16px}
  .stat-card .stat-label{font-size:13px;letter-spacing:.04em;color:var(--muted)}
  .stat-card .stat-value{font-size:clamp(28px,3vw,36px);line-height:1.15;margin-top:8px}
  .stat-card .stat-desc{font-size:13px;line-height:1.4;margin-top:8px;color:var(--muted)}
  .section-card{border-radius:20px;box-shadow:var(--theme-shadow)}
  .feat-card{display:flex;flex-direction:column;align-items:flex-start;min-height:190px;background:var(--surface);border-radius:18px;padding:24px}
  .feat-card h4{font-size:17px;line-height:1.35;margin-bottom:8px}
  .feat-card p{font-size:16px;line-height:1.6;color:var(--muted)}
  .bottom-layout{gap:36px;align-items:start}
  .register-section{padding-top:0}
  .register-card{padding:clamp(24px,4vw,40px);background:var(--surface)}
  .register-card .rc-head h3{display:block;font-size:24px;margin-bottom:8px}
  .register-card .rc-head p{display:block;color:var(--muted);font-size:15px}
  .nav-links{flex-wrap:wrap;justify-content:flex-end}
  a:focus-visible,button:focus-visible{outline:3px solid var(--accent2);outline-offset:3px}
  .stat-card .stat-value{font-variant-numeric:tabular-nums;overflow-wrap:anywhere}
  @media(max-width:1050px){nav:not(#sidebar){height:auto;min-height:68px;padding-top:10px;padding-bottom:10px}.page-container{padding-top:160px}.hero{padding-top:160px}}
  @media(max-width:900px){.hero{grid-template-columns:1fr}.hero-visual{display:block}.bottom-layout{grid-template-columns:1fr}.register-section{width:100%;max-width:680px;margin:auto}}
  @media(max-width:640px){.theme-toggle span{display:none}.theme-toggle{width:44px;padding:0}.stats-grid{grid-template-columns:repeat(auto-fit,minmax(min(100%,150px),1fr))!important}.grid-2,.grid-3,.feat-grid{grid-template-columns:1fr!important}nav:not(#sidebar){height:auto;min-height:68px;flex-wrap:wrap;padding:12px 20px}.nav-links{width:100%;justify-content:flex-start;overflow-x:auto;flex-wrap:nowrap}.nav-links a{white-space:nowrap}.hero{padding-top:150px}.terminal{font-size:11px;overflow-x:auto}.public-cta{padding:24px}}
  @media(prefers-reduced-motion:reduce){*,*::before,*::after{animation-duration:.01ms!important;transition-duration:.01ms!important;scroll-behavior:auto!important}}
`

const themeScript = `<script>
  (function(){
    const root=document.documentElement;
    const saved=localStorage.getItem('task_queue_theme');
    const preferred=window.matchMedia && window.matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark';
    function setTheme(value){
      root.dataset.theme=value;
      const button=document.querySelector('.theme-toggle');
      if(button){button.setAttribute('aria-label','Switch to '+(value==='light'?'dark':'light')+' theme');button.querySelector('i').className='fas fa-'+(value==='light'?'moon':'sun');}
    }
    setTheme(saved==='light'||saved==='dark'?saved:preferred);
    document.querySelector('.theme-toggle')?.addEventListener('click',function(){
      const next=root.dataset.theme==='light'?'dark':'light';
      localStorage.setItem('task_queue_theme',next);
      setTheme(next);
    });
    const menu=document.querySelector('.nav-menu-toggle');
    const links=document.querySelector('#public-nav-links');
    if(menu && links){
      function closeMenu(){links.classList.remove('open');menu.setAttribute('aria-expanded','false');menu.setAttribute('aria-label','Open menu');menu.querySelector('i').className='fas fa-bars';}
      menu.addEventListener('click',function(){
        const open=links.classList.toggle('open');
        menu.setAttribute('aria-expanded',String(open));
        menu.setAttribute('aria-label',open?'Close menu':'Open menu');
        menu.querySelector('i').className='fas fa-'+(open?'xmark':'bars');
      });
      links.querySelectorAll('a').forEach(function(link){link.addEventListener('click',closeMenu);});
      document.addEventListener('keydown',function(e){if(e.key==='Escape' && links.classList.contains('open')){closeMenu();menu.focus();}});
    }
    document.querySelectorAll('#sidebar .nav-item:not(button):not([href])').forEach(function(item){
      item.setAttribute('role','button');item.setAttribute('tabindex','0');
      item.addEventListener('keydown',function(e){if(e.key==='Enter'||e.key===' '){e.preventDefault();item.click();}});
    });
  })();
</script>`
