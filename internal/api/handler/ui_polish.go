package handler

// polishCSS is shared by the Go-rendered public pages and both dashboards.
// It is intentionally last in the stylesheet so the older page-specific rules
// can remain while the interface moves to a consistent visual system.
const polishCSS = `
  :root{
    --bg:#0b1020;--bg2:#111a2e;--surface:#151e32;--surface2:#202b43;
    --border:#29354d;--border-h:#41526e;--border-hover:#41526e;
    --text:#eef3ff;--muted:#b3bfd3;--muted2:#8a9bb6;
    --accent:#5579f7;--accent2:#a4b8ff;--accent3:#3cc5cf;--accent4:#68d4dd;
    --sidebar-bg:#0e1729;--workspace-bg:#0b1020;--card-shadow:0 18px 40px rgba(2,8,25,.12)
  }
  :root[data-theme="light"]{
    --bg:#f5f7fc;--bg2:#edf1f8;--surface:#ffffff;--surface2:#eff3fb;
    --border:#dbe2ee;--border-h:#b9c7de;--border-hover:#b9c7de;
    --text:#17223a;--muted:#4d5d76;--muted2:#65748c;
    --accent:#345de3;--accent2:#3155cc;--accent3:#067f93;--accent4:#047f93;
    --sidebar-bg:#ffffff;--workspace-bg:#f5f7fc;--card-shadow:0 14px 35px rgba(26,48,91,.06)
  }
  html{scroll-behavior:smooth}
  body{font-family:'Outfit','Inter',sans-serif;line-height:1.5;background:var(--bg)}
  a{color:var(--accent2)}
  a:hover{color:var(--accent3)}
  ::selection{background:rgba(85,121,247,.32)}

  /* Dashboard shell */
  #main{display:flex;flex-direction:column;min-width:0;background:radial-gradient(ellipse 75% 48% at 65% -18%,rgba(85,121,247,.11),transparent 75%),var(--workspace-bg)}
  #content{width:100%;max-width:1480px;margin:0 auto;padding:clamp(20px,3vw,42px);flex:1}
  #sidebar{background:var(--sidebar-bg);border-right:1px solid var(--border);box-shadow:8px 0 32px rgba(2,8,25,.08)}
  :root[data-theme="light"] #sidebar{background:var(--sidebar-bg)}
  .sidebar-brand{min-height:78px;padding:18px 22px;border-bottom:1px solid var(--border)}
  .sidebar-brand .brand-icon{border-radius:13px;background:linear-gradient(135deg,var(--accent),var(--accent3));box-shadow:none}
  .sidebar-brand h2{font-size:17px;letter-spacing:-.03em}
  .sidebar-brand span{font-size:12px;color:var(--muted)}
  .sidebar-nav{padding:18px 12px}
  .sidebar-nav .nav-label,.nav-label{font-size:11px;letter-spacing:.11em;color:var(--muted2);padding:20px 13px 8px}
  .nav-item{min-height:42px;padding:10px 13px;border-radius:10px;font-size:14px;font-weight:500;position:relative}
  .nav-item i{color:var(--muted2)}
  .nav-item:hover{background:var(--surface2);color:var(--text)}
  .nav-item.active{background:rgba(85,121,247,.14);color:var(--accent2);font-weight:700}
  .nav-item.active i{color:var(--accent2)}
  :root[data-theme="light"] .nav-item.active{background:#e9efff;color:var(--accent)}
  :root[data-theme="light"] .nav-item.active i{color:var(--accent)}
  .sidebar-footer{min-height:70px;padding:14px 18px}
  .sidebar-footer .user-name,.sidebar-footer .user{font-size:13px;color:var(--text)}
  .sidebar-footer .user-role{font-size:12px;color:var(--muted)}
  #topbar{height:auto;min-height:78px;padding:12px clamp(20px,3vw,42px);background:rgba(18,27,46,.93);border-bottom:1px solid var(--border);gap:18px}
  :root[data-theme="light"] #topbar{background:rgba(255,255,255,.94)}
  #topbar .left,#topbar .right{min-width:0}
  #topbar .title-section h3,.page-title h3{font-size:16px;font-weight:700;line-height:1.2}
  #topbar .title-section p,.page-title p{font-size:12px;color:var(--muted);margin-top:3px}
  .topbar-eyebrow{display:block;color:var(--muted2);font-size:10px;font-weight:700;letter-spacing:.1em;text-transform:uppercase;margin-bottom:3px}
  #topbar .right{display:flex;align-items:center;gap:10px;flex-wrap:wrap;justify-content:flex-end}
  #topbar .right>button{min-height:38px}
  .theme-toggle{font-family:inherit}
  #topbar .theme-toggle,.nav-links .theme-toggle{position:static;right:auto;bottom:auto;min-height:38px;border-radius:10px;padding:8px 13px;box-shadow:none;font-size:13px;background:var(--surface2);color:var(--text)}
  #topbar .theme-toggle:hover,.nav-links .theme-toggle:hover{border-color:var(--accent);background:var(--surface)}
  .page.active{animation:polishReveal .25s ease both}
  @keyframes polishReveal{from{opacity:.75;transform:translateY(5px)}to{opacity:1;transform:translateY(0)}}

  /* Overview headers and cards */
  .dashboard-intro{display:flex;align-items:center;justify-content:space-between;gap:24px;min-height:186px;padding:32px clamp(24px,4vw,42px);margin-bottom:27px;border:1px solid #334c82;border-radius:24px;background:radial-gradient(circle at 86% 16%,rgba(70,207,219,.2),transparent 28%),linear-gradient(118deg,#1d3568 0%,#182a52 48%,#13233e 100%);box-shadow:0 20px 55px rgba(4,13,43,.14);color:#f4f7ff}
  .dashboard-intro>div:first-child{max-width:680px}
  .dashboard-intro h1{font-size:clamp(26px,3vw,38px);line-height:1.1;letter-spacing:-.04em;margin:9px 0 10px;color:#fff}
  .dashboard-intro p{font-size:16px;line-height:1.55;color:#cddaf4;max-width:570px}
  .dashboard-kicker{display:inline-flex;align-items:center;gap:8px;color:var(--accent2);font-size:12px;font-weight:700;text-transform:uppercase;letter-spacing:.12em}
  .dashboard-intro .dashboard-kicker{color:#9ee6f0}
  .dashboard-intro-actions{display:flex;align-items:center;gap:10px;flex-wrap:wrap;justify-content:flex-end;flex-shrink:0}
  .dashboard-intro-actions button{min-height:44px;white-space:nowrap;font-size:14px}
  .dashboard-intro-actions .btn-primary{background:#fff;color:#1b3672;box-shadow:none}
  .dashboard-intro-actions .btn-primary:hover{background:#edf3ff;opacity:1}
  .dashboard-intro-actions .btn-secondary{background:rgba(255,255,255,.11);color:#fff;border:1px solid rgba(255,255,255,.3)}
  .dashboard-intro-actions .btn-secondary:hover{background:rgba(255,255,255,.2)}
  :root[data-theme="light"] .dashboard-intro{border-color:#c8d9ff;background:radial-gradient(circle at 86% 16%,rgba(36,174,191,.14),transparent 30%),linear-gradient(118deg,#e9efff,#dce9ff 60%,#e7f7fa);box-shadow:var(--card-shadow)}
  :root[data-theme="light"] .dashboard-intro h1{color:#172f63}
  :root[data-theme="light"] .dashboard-intro p{color:#425c83}
  :root[data-theme="light"] .dashboard-intro .dashboard-kicker{color:#166f84}
  :root[data-theme="light"] .dashboard-intro-actions .btn-primary{background:var(--accent);color:#fff}
  :root[data-theme="light"] .dashboard-intro-actions .btn-secondary{background:#fff;color:#25416d;border-color:#bed0ef}
  .dashboard-section-heading{display:flex;align-items:end;justify-content:space-between;gap:14px;margin:25px 0 16px}
  .dashboard-section-heading h2{font-size:23px;line-height:1.2;letter-spacing:-.03em;margin-top:5px;color:var(--text)}
  .dashboard-section-heading p{font-size:13px;color:var(--muted);margin:0}
  .stats-grid{gap:16px;margin-bottom:26px}
  #stats-grid{grid-template-columns:repeat(3,minmax(0,1fr))}
  .stat-card{min-height:165px;padding:22px;background:var(--surface);border:1px solid var(--border);box-shadow:var(--card-shadow);border-radius:18px;transition:border-color .18s,transform .18s}
  .stat-card:hover{transform:translateY(-2px);border-color:var(--border-h);box-shadow:var(--card-shadow)}
  .stat-card-top{display:flex;align-items:center;justify-content:space-between;gap:10px;width:100%}
  .stat-card .stat-label{font-size:13px;line-height:1.25;font-weight:600;letter-spacing:0;text-transform:none;color:var(--muted)}
  .stat-card .stat-value{font-size:clamp(30px,3vw,38px);font-weight:800;line-height:1.1;letter-spacing:-.04em;margin-top:12px}
  .stat-card .stat-desc{font-size:13px;line-height:1.4;color:var(--muted);margin-top:10px}
  .stat-symbol,.stat-card .stat-icon{width:38px;height:38px;display:inline-flex;align-items:center;justify-content:center;flex-shrink:0;border-radius:11px;background:rgba(85,121,247,.15);color:var(--accent2);font-size:16px;margin:0}
  .stat-symbol.danger{background:var(--sev-crit-bg);color:var(--sev-crit)}
  .stat-symbol.warning{background:var(--sev-warn-bg);color:var(--sev-warn)}
  .stat-card .stat-icon{margin-bottom:13px}
  #health-banner,.section-card{background:var(--surface);border:1px solid var(--border);border-radius:18px;box-shadow:var(--card-shadow)}
  #health-banner{padding:23px;margin-bottom:24px}
  .health-head{margin-bottom:16px}
  .health-head .health-title{font-size:16px}
  .health-metrics{grid-template-columns:repeat(auto-fit,minmax(min(100%,156px),1fr));gap:12px}
  .health-metric{min-height:98px;padding:15px;border-radius:12px;background:var(--bg2)}
  .health-metric .hm-label{font-size:12px;letter-spacing:0;text-transform:none;color:var(--muted)}
  .health-metric .hm-value{font-size:24px;margin-top:7px}
  .health-metric .hm-sub{font-size:12px;margin-top:5px}
  .section-card{padding:clamp(20px,2.5vw,28px);transition:border-color .18s}
  .section-card:hover{transform:none;box-shadow:var(--card-shadow);border-color:var(--border-h)}
  .section-card .section-title,.section-title{font-size:16px;font-weight:700;letter-spacing:-.01em;text-transform:none;color:var(--text);margin-bottom:18px}
  .section-card .section-title i,.section-title i{color:var(--accent2);margin-right:7px}
  .overview-panels{display:grid;grid-template-columns:minmax(0,.9fr) minmax(0,1.1fr);gap:20px;align-items:start}
  .overview-panels .section-card{min-width:0}
  #recent-jobs-table{overflow-x:auto}
  #feed-body .feed-item{border-bottom:1px solid var(--border);font-size:13px;padding:11px 4px}
  .state-box{min-height:54px;border-radius:11px}

  /* Controls, data and footer */
  .form-group label{font-size:14px;color:var(--text);font-weight:600;margin-bottom:7px}
  input,select,textarea,.input{min-height:42px;font-size:14px;background:var(--bg2);border-color:var(--border);color:var(--text)}
  input::placeholder,textarea::placeholder{color:var(--muted2)}
  .field-help{font-size:13px;line-height:1.55;color:var(--muted);margin:0 0 16px}
  .search-filters{grid-template-columns:repeat(4,minmax(0,1fr));gap:14px}
  .search-paging{grid-template-columns:minmax(90px,.65fr) minmax(90px,.65fr) minmax(0,2fr);gap:14px;margin-bottom:14px}
  .table-controls{flex-wrap:wrap;align-items:center}
  .table-controls input,.table-controls select{min-width:0;flex:1 1 145px}
  .table-controls button{flex:0 0 auto}
  .login-card{box-shadow:var(--card-shadow);border-color:var(--border)}
  .login-card .logo{background:linear-gradient(135deg,var(--accent),var(--accent3))}
  .login-card #login-btn{background:var(--accent);color:#fff}
  .auth-eyebrow{display:block;color:var(--accent2);font-size:12px;font-weight:800;text-transform:uppercase;letter-spacing:.1em;margin-bottom:8px}
  .login-card h1{font-size:28px;letter-spacing:-.035em}
  .login-card label{display:block;font-size:13px;font-weight:700;color:var(--text);margin:0 0 7px}
  .login-card #local-login input{margin-bottom:15px}
  body>.theme-toggle{font-family:'Outfit',sans-serif}
  button,.btn{font-family:inherit}
  .btn-sm{font-size:13px;padding:8px 12px}
  .btn-primary{background:var(--accent);color:#fff;box-shadow:none}
  .btn-primary:hover{background:#466be8;opacity:1}
  .btn-secondary{background:var(--surface2);color:var(--text);border:1px solid var(--border)}
  .btn-secondary:hover{background:var(--bg2);border-color:var(--border-h)}
  table{font-size:14px}
  th{font-size:12px;color:var(--muted);background:var(--bg2)}
  th,td{padding:12px 14px;border-bottom:1px solid var(--border)}
  tr:hover td{background:var(--bg2)}
  .app-footer{width:100%;max-width:1480px;margin:0 auto;padding:22px clamp(20px,3vw,42px);border-top:1px solid var(--border);display:flex;justify-content:space-between;align-items:center;gap:16px;flex-wrap:wrap;color:var(--muted);font-size:13px}
  .app-footer div{display:flex;gap:20px;flex-wrap:wrap}
  .app-footer a{color:var(--muted);text-decoration:none}
  .app-footer a:hover{color:var(--accent2)}
  .footer-dot{padding:0 5px;color:var(--accent2)}

  /* Public pages */
  nav:not(#sidebar){background:rgba(11,16,32,.94);border-bottom:1px solid var(--border);box-shadow:0 8px 30px rgba(2,8,25,.08)}
  :root[data-theme="light"] nav:not(#sidebar){background:rgba(255,255,255,.95)}
  .nav-logo{box-shadow:none;border-radius:11px}
  .nav-brand h1{font-size:19px;letter-spacing:-.03em}
  .nav-links a{font-size:14px;min-height:38px;display:inline-flex;align-items:center}
  .nav-cta{background:var(--accent);box-shadow:none}
  .nav-menu-toggle{display:none;min-width:42px;height:42px;align-items:center;justify-content:center;gap:8px;padding:0 13px;border:1px solid var(--border);border-radius:10px;background:var(--surface2);color:var(--text);font:600 13px 'Outfit',sans-serif}
  .hero{max-width:1340px;gap:clamp(30px,5vw,78px);padding-bottom:60px}
  .hero h2{font-size:clamp(38px,5.2vw,68px);letter-spacing:-.05em;line-height:1.05}
  .hero p{font-size:18px;max-width:570px}
  .hero-badge{font-size:12px;letter-spacing:.11em}
  .terminal-wrapper{box-shadow:none}
  .terminal{box-shadow:0 26px 65px rgba(2,8,25,.28)}
  .stat-chip .sc-val{color:#eef4ff}
  .stat-chip .sc-lbl{color:#e0eaff;font-size:12px}
  .bottom-layout{max-width:1340px;gap:clamp(24px,4vw,58px);padding-top:45px}
  .features .section-header{text-align:left;margin-bottom:28px}
  .features .section-header p{margin-left:0}
  .feat-grid{grid-template-columns:repeat(2,minmax(0,1fr));gap:16px}
  .feat-card{min-height:205px;background:var(--surface);border-color:var(--border);box-shadow:var(--card-shadow)}
  .feat-card:hover,.public-card:hover{transform:translateY(-3px);border-color:var(--accent);box-shadow:var(--card-shadow)}
  .register-card{box-shadow:var(--card-shadow);border-color:var(--border)}
  .page-container{max-width:1180px}
  .page-intro{margin-bottom:36px}
  .public-card{box-shadow:var(--card-shadow)}
  .public-step{max-width:830px}
  .public-cta{background:linear-gradient(110deg,var(--surface),var(--bg2));box-shadow:var(--card-shadow)}
  .site-footer{display:grid;grid-template-columns:minmax(220px,1fr) minmax(0,1.65fr);gap:42px 70px;width:100%;max-width:none;margin-top:60px;padding:58px clamp(20px,5vw,80px) 24px;background:var(--sidebar-bg);border-top:1px solid var(--border);box-shadow:none}
  .site-footer-main{max-width:360px}
  .footer-brand{display:inline-flex;align-items:center;gap:10px;font-size:20px;font-weight:800;letter-spacing:-.04em;text-decoration:none;color:var(--text)}
  .footer-brand-mark{width:36px;height:36px;border-radius:10px;background:linear-gradient(135deg,var(--accent),var(--accent3));display:flex;align-items:center;justify-content:center;color:#fff;font-size:16px}
  .site-footer-main p{margin-top:16px;font-size:15px;line-height:1.6;color:var(--muted)}
  .site-footer-links{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:20px}
  .site-footer-links>div{display:flex;flex-direction:column;align-items:flex-start;gap:11px}
  .site-footer-links strong{font-size:13px;color:var(--text);margin-bottom:5px}
  .site-footer-links a{font-size:14px;color:var(--muted);text-decoration:none}
  .site-footer-links a:hover{color:var(--accent2)}
  .site-footer-bottom{grid-column:1/-1;display:flex;justify-content:space-between;gap:20px;padding-top:21px;border-top:1px solid var(--border);font-size:12px;color:var(--muted2)}

  /* Documentation */
  .doc-page{max-width:1240px}
  .doc-hero{padding:clamp(28px,4vw,50px);border:1px solid var(--border);border-radius:24px;background:radial-gradient(circle at 92% 16%,rgba(60,197,207,.15),transparent 29%),linear-gradient(120deg,var(--surface),var(--bg2));box-shadow:var(--card-shadow);margin-bottom:34px}
  .doc-page .doc-hero h1{font-size:clamp(35px,4.4vw,56px);line-height:1.08;letter-spacing:-.045em;margin:0 0 14px;color:var(--text)}
  .doc-page .doc-hero p{font-size:18px;line-height:1.6;max-width:700px;margin:0;color:var(--muted)}
  .doc-hero-actions{display:flex;gap:10px;flex-wrap:wrap;margin-top:26px}
  .doc-hero-actions .btn{font-size:14px;font-weight:700;border-radius:11px;padding:11px 18px}
  .doc-hero-actions .doc-primary{background:var(--accent);color:#fff;border-color:var(--accent)}
  .docs-layout{display:grid;grid-template-columns:225px minmax(0,1fr);align-items:start;gap:clamp(28px,4vw,60px)}
  .docs-sidebar{position:sticky;top:92px;display:flex;flex-direction:column;gap:4px;padding:21px;border:1px solid var(--border);border-radius:16px;background:var(--surface);box-shadow:var(--card-shadow)}
  .docs-sidebar>strong{font-size:12px;letter-spacing:.11em;text-transform:uppercase;color:var(--muted2);padding:0 8px 10px}
  .docs-sidebar>a{padding:9px 10px;border-radius:9px;color:var(--muted);text-decoration:none;font-size:14px;font-weight:600}
  .docs-sidebar>a:hover,.docs-sidebar>a:focus-visible{color:var(--accent2);background:var(--surface2)}
  .docs-sidebar-note{display:flex;gap:10px;align-items:flex-start;border-top:1px solid var(--border);padding:17px 8px 2px;margin-top:12px;font-size:13px;color:var(--muted);line-height:1.5}
  .docs-sidebar-note i{color:var(--accent2);margin-top:3px}
  .docs-sidebar-note a{font-weight:700;text-decoration:none}
  .docs-content{min-width:0}
  .doc-section{padding:6px 0 42px;margin-bottom:36px;border-bottom:1px solid var(--border);scroll-margin-top:105px}
  .doc-section:last-child{border-bottom:none;margin-bottom:0;padding-bottom:0}
  .doc-section-kicker{font-size:12px;font-weight:800;letter-spacing:.11em;text-transform:uppercase;color:var(--accent2)}
  .doc-page .doc-section h2{font-size:clamp(25px,3vw,32px);letter-spacing:-.035em;color:var(--text);margin:9px 0 12px}
  .doc-page .doc-section p{font-size:16px;line-height:1.7;color:var(--muted);margin:0 0 20px}
  .doc-page .doc-section code:not(pre code){padding:2px 5px;border-radius:5px;background:var(--surface2);font-size:.88em;color:var(--text)}
  .concept-list{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:12px;margin:26px 0 0}
  .concept-list>div{padding:20px;border:1px solid var(--border);border-radius:14px;background:var(--surface)}
  .concept-list dt{font-size:16px;font-weight:700;color:var(--text);margin-bottom:6px}
  .concept-list dd{font-size:14px;line-height:1.6;color:var(--muted);margin:0}
  .lifecycle-track{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:10px;margin-top:24px}
  .lifecycle-track span{padding:14px 16px;border:1px solid var(--border);border-radius:10px;background:var(--surface);font-size:14px;font-weight:700;color:var(--text)}
  .lifecycle-track span:nth-child(2){border-color:rgba(85,121,247,.45);background:rgba(85,121,247,.12);color:var(--accent2)}
  .code-panel{overflow:hidden;border:1px solid var(--border);border-radius:15px;background:var(--bg2)}
  .code-panel-label{display:flex;justify-content:space-between;gap:12px;padding:11px 17px;border-bottom:1px solid var(--border);font:700 12px 'Outfit',sans-serif;letter-spacing:.04em;color:var(--muted)}
  .doc-page .code-panel pre{margin:0;padding:20px;border:0;border-radius:0;background:transparent;box-shadow:none;color:var(--text);font-size:13px;line-height:1.7;white-space:pre;overflow-x:auto}
  .doc-page .doc-note{font-size:14px;color:var(--muted2);margin-top:15px}
  .resource-links{display:grid;gap:10px}
  .resource-links a{display:flex;align-items:center;justify-content:space-between;gap:16px;padding:17px 20px;border:1px solid var(--border);border-radius:12px;background:var(--surface);text-decoration:none;color:var(--text)}
  .resource-links a:hover{border-color:var(--accent2);background:var(--surface2)}
  .resource-links strong{display:block;font-size:15px}
  .resource-links small{display:block;font-size:13px;color:var(--muted);margin-top:3px}
  .resource-links i{font-size:13px;color:var(--accent2)}

  @media(max-width:1120px){.dashboard-intro{align-items:flex-start;flex-direction:column}.dashboard-intro-actions{justify-content:flex-start}.overview-panels{grid-template-columns:1fr}#stats-grid{grid-template-columns:repeat(2,minmax(0,1fr))}}
  @media(max-width:850px){.docs-layout{grid-template-columns:1fr}.docs-sidebar{position:static;flex-direction:row;align-items:center;flex-wrap:wrap;padding:12px}.docs-sidebar>strong{width:100%;padding:2px 8px}.docs-sidebar-note{width:100%;margin-top:4px;padding:12px 8px 2px}}
  @media(max-width:850px){.search-filters{grid-template-columns:repeat(2,minmax(0,1fr))}.search-paging{grid-template-columns:repeat(2,minmax(0,1fr))}.search-paging>div:last-child{grid-column:1/-1}}
  @media(max-width:900px){.site-footer{grid-template-columns:1fr}.site-footer-main{max-width:600px}.hero{gap:28px}.bottom-layout{padding-top:20px}}
  @media(max-width:768px){#topbar{min-height:68px}#content{padding:20px}.dashboard-intro{padding:26px}.site-footer-links{gap:15px}}
  @media(max-width:620px){.dashboard-intro{border-radius:18px}.dashboard-intro-actions{width:100%}.dashboard-intro-actions button{flex:1}.dashboard-section-heading{align-items:flex-start;flex-direction:column}.site-footer{padding:40px 20px 22px}.site-footer-links{grid-template-columns:repeat(2,minmax(0,1fr))}.site-footer-bottom{flex-direction:column;gap:4px}.app-footer{align-items:flex-start}.hero-visual{max-width:100%}.stat-chips{gap:6px}.stat-chip{min-width:0}.page-container{padding-left:20px;padding-right:20px}nav:not(#sidebar){min-height:68px!important;height:68px!important;display:flex;flex-wrap:nowrap!important;align-items:center;justify-content:space-between}.nav-menu-toggle{display:inline-flex;flex-shrink:0}.nav-links{display:none!important;position:absolute;top:100%;left:12px;right:12px;width:auto!important;max-height:calc(100vh - 88px);overflow-y:auto;flex-direction:column;align-items:stretch;gap:4px;padding:14px;border:1px solid var(--border);border-radius:15px;background:var(--surface);box-shadow:var(--card-shadow)}.nav-links.open{display:flex!important}.nav-links a{width:100%;padding:10px 12px}.nav-links .theme-toggle{width:100%;justify-content:flex-start;min-height:42px;padding:10px 12px}.hero{padding-top:126px}.page-container{padding-top:126px}#stats-grid{grid-template-columns:1fr}}
  @media(max-width:620px){.concept-list{grid-template-columns:1fr}.lifecycle-track{grid-template-columns:1fr}.doc-hero{padding:24px}.doc-page .code-panel pre{font-size:12px}}
  @media(max-width:620px){.search-filters,.search-paging{grid-template-columns:1fr}.search-paging>div:last-child{grid-column:auto}.search-paging>div:last-child button{flex:1}.table-controls{width:100%}body>.theme-toggle{width:auto;padding:10px 14px}body>.theme-toggle span{display:inline}}
  @media(max-width:620px){#main input,#main select,#main textarea,.login-card input,.card input,.register-card input{font-size:16px}}
  @media(max-width:480px){#topbar{padding:9px 14px;gap:8px}#topbar .left{gap:8px}#topbar .left button{font-size:12px;display:inline-flex;align-items:center;gap:5px;padding:6px}#topbar .title-section p,.page-title p{display:none}#topbar .right{gap:6px}#topbar .right>button:not(.theme-toggle){padding:7px 9px;font-size:12px}#topbar .right>button:not(.theme-toggle) i{display:none}#topbar .theme-toggle span,.nav-links .theme-toggle span{display:inline}#topbar .theme-toggle{padding:7px 9px;font-size:12px}#topbar .theme-toggle i{display:none}#status-label{display:none}.dashboard-intro-actions button{min-width:100%}.site-footer-links{grid-template-columns:1fr 1fr}}
  @media(min-width:481px) and (max-width:620px){.nav-links .theme-toggle span{display:inline}}
  @media(max-width:480px){#topbar .left{flex:1;min-width:0}#topbar .right{flex-wrap:nowrap;flex-shrink:0}#status-indicator{font-size:0;white-space:nowrap}}
  @media(max-width:360px){.topbar-eyebrow{display:none}#topbar .title-section h3,.page-title h3{font-size:14px}}
`
