package gateway

// dashboardHTML is a self-contained provider-management and observability page
// for the gateway. It uses no external assets and only talks to same-origin
// /api/* and /stats endpoints.
const dashboardHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Silphium Gateway</title>
<link rel="icon" href="data:,">
<style>
:root{
  --bg:#0b0e14;
  --panel:#121722;
  --panel-2:#171d2b;
  --input:#0c111a;
  --border:#242d3e;
  --border-strong:#33415c;
  --fg:#e8ecf4;
  --muted:#8f9bb1;
  --faint:#667085;
  --accent:#6ea8fe;
  --accent-2:#8b5cf6;
  --good:#34d399;
  --bad:#f87171;
  --warn:#fbbf24;
  --radius:14px;
  --shadow:0 22px 60px rgba(0,0,0,.42);
}
*{box-sizing:border-box}
[hidden]{display:none !important}
html{color-scheme:dark}
body{
  margin:0;
  min-height:100vh;
  color:var(--fg);
  font:14px/1.55 ui-sans-serif,-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Hiragino Sans GB","Microsoft YaHei",sans-serif;
  background:
    radial-gradient(1100px 620px at 82% -12%, rgba(110,168,254,.14), transparent 62%),
    radial-gradient(900px 520px at -12% 24%, rgba(139,92,246,.11), transparent 60%),
    var(--bg);
}
body.modal-open{overflow:hidden}
.page{max-width:1160px;margin:0 auto;padding:28px 20px 64px}
.topbar{display:flex;align-items:center;justify-content:space-between;gap:16px;margin-bottom:22px;flex-wrap:wrap}
.brand{display:flex;align-items:center;gap:12px;min-width:0}
.mark{
  width:38px;height:38px;border-radius:11px;display:grid;place-items:center;
  font-weight:800;font-size:17px;color:#08101e;
  background:linear-gradient(135deg,#7db4ff,#a78bfa);
  box-shadow:0 8px 24px rgba(110,168,254,.28);
}
.brand h1{margin:0;font-size:18px;letter-spacing:.2px}
.sub{margin-top:2px;color:var(--muted);font-size:12.5px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis;max-width:70vw}
.live{display:inline-flex;align-items:center;gap:8px;padding:7px 12px;border:1px solid var(--border);border-radius:999px;background:rgba(18,23,34,.78);color:var(--muted);font-size:12.5px}
.dot{width:8px;height:8px;border-radius:50%;background:var(--faint);box-shadow:0 0 0 3px rgba(102,112,133,.14)}
.dot.ok{background:var(--good);box-shadow:0 0 0 3px rgba(52,211,153,.14);animation:pulse 2.2s ease-in-out infinite}
.dot.bad{background:var(--bad);box-shadow:0 0 0 3px rgba(248,113,113,.14)}
@keyframes pulse{0%,100%{opacity:1}50%{opacity:.55}}
.tabs{display:inline-flex;gap:4px;padding:4px;border:1px solid var(--border);border-radius:12px;background:rgba(18,23,34,.78);margin-bottom:22px}
.tab{
  appearance:none;border:0;background:transparent;color:var(--muted);
  padding:8px 16px;border-radius:9px;font:inherit;font-weight:600;cursor:pointer;transition:.16s ease;
}
.tab:hover{color:var(--fg)}
.tab.active{background:linear-gradient(135deg,rgba(110,168,254,.22),rgba(139,92,246,.18));color:#dbe9ff;box-shadow:inset 0 0 0 1px rgba(110,168,254,.3)}
.panel{
  background:linear-gradient(180deg,rgba(23,29,43,.92),rgba(18,23,34,.92));
  border:1px solid var(--border);border-radius:var(--radius);padding:18px 20px;
  box-shadow:0 12px 34px rgba(0,0,0,.16);
}
.panel h2,.section-head h2{margin:0;font-size:15px;letter-spacing:.1px}
.panel p,.section-head p{margin:5px 0 0;color:var(--muted);font-size:12.5px}
.settings{margin-bottom:24px}
.panel-head{display:flex;align-items:flex-end;justify-content:space-between;gap:18px;flex-wrap:wrap}
.inline-form{display:flex;align-items:center;gap:8px;flex:1;min-width:280px;max-width:560px}
.inline-form .input{flex:1;min-width:0}
.section-head{display:flex;align-items:flex-end;justify-content:space-between;gap:16px;margin:0 2px 14px;flex-wrap:wrap}
.count{
  display:inline-grid;place-items:center;min-width:23px;height:21px;padding:0 7px;margin-left:4px;
  border-radius:999px;background:rgba(110,168,254,.14);color:#b9d4ff;font-size:12px;vertical-align:1px;
}
.input{
  width:100%;padding:10px 12px;border-radius:10px;border:1px solid var(--border);
  background:var(--input);color:var(--fg);font:inherit;outline:none;transition:border-color .15s,box-shadow .15s;
}
.input::placeholder{color:#4f5b70}
.input:hover{border-color:var(--border-strong)}
.input:focus{border-color:var(--accent);box-shadow:0 0 0 3px rgba(110,168,254,.14)}
textarea.input{resize:vertical;min-height:82px}
select.input{appearance:none;background-image:linear-gradient(45deg,transparent 50%,var(--muted) 50%),linear-gradient(135deg,var(--muted) 50%,transparent 50%);background-position:calc(100% - 17px) 50%,calc(100% - 12px) 50%;background-size:5px 5px,5px 5px;background-repeat:no-repeat;padding-right:32px}
.mono{font-family:ui-monospace,SFMono-Regular,Menlo,Monaco,Consolas,monospace;font-size:12.5px}
.btn{
  appearance:none;display:inline-flex;align-items:center;justify-content:center;gap:6px;
  padding:9px 14px;border-radius:10px;border:1px solid var(--border);background:var(--panel-2);
  color:var(--fg);font:inherit;font-weight:600;cursor:pointer;white-space:nowrap;
  transition:transform .12s ease,border-color .15s,background .15s,opacity .15s;
}
.btn:hover{border-color:var(--border-strong);background:#1b2232}
.btn:active{transform:translateY(1px)}
.btn:disabled{opacity:.55;cursor:not-allowed;transform:none}
.btn.primary{background:linear-gradient(135deg,#4f8ff7,#7c5cf6);border-color:transparent;color:#fff;box-shadow:0 8px 22px rgba(89,124,246,.24)}
.btn.primary:hover{filter:brightness(1.08)}
.btn.ghost{background:transparent}
.btn.danger{color:#fca5a5;border-color:rgba(248,113,113,.28);background:rgba(248,113,113,.08)}
.btn.danger:hover{background:rgba(248,113,113,.15);border-color:rgba(248,113,113,.45)}
.btn.small{padding:6px 10px;font-size:12.5px;border-radius:8px}
.icon-btn{appearance:none;border:0;background:transparent;color:var(--muted);font-size:24px;line-height:1;width:34px;height:34px;border-radius:9px;cursor:pointer}
.icon-btn:hover{background:rgba(255,255,255,.06);color:var(--fg)}
.provider-grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(320px,1fr));gap:14px}
.provider-card{
  display:flex;flex-direction:column;gap:13px;padding:17px;border-radius:var(--radius);
  border:1px solid var(--border);background:linear-gradient(180deg,rgba(23,29,43,.88),rgba(16,21,31,.92));
  transition:border-color .16s ease,transform .16s ease,box-shadow .16s ease;
}
.provider-card:hover{border-color:rgba(110,168,254,.38);transform:translateY(-1px);box-shadow:0 14px 32px rgba(0,0,0,.2)}
.provider-top{display:flex;align-items:flex-start;justify-content:space-between;gap:10px}
.provider-name{font-size:15px;font-weight:700;overflow-wrap:anywhere}
.badges{display:flex;gap:6px;flex-wrap:wrap;justify-content:flex-end}
.badge{display:inline-flex;align-items:center;padding:3px 8px;border-radius:999px;border:1px solid var(--border);background:rgba(255,255,255,.03);color:var(--muted);font-size:11.5px;white-space:nowrap}
.badge.good{color:#9ff0d0;border-color:rgba(52,211,153,.3);background:rgba(52,211,153,.09)}
.badge.warn{color:#fde68a;border-color:rgba(251,191,36,.28);background:rgba(251,191,36,.08)}
.provider-url{color:#a9bad4;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.provider-models{min-height:44px}
.mini-label{font-size:11px;letter-spacing:.6px;text-transform:uppercase;color:var(--faint);margin-bottom:7px}
.chips{display:flex;flex-wrap:wrap;gap:6px}
.chip{padding:3px 8px;border-radius:7px;background:rgba(110,168,254,.09);border:1px solid rgba(110,168,254,.18);color:#c3dbff;overflow-wrap:anywhere}
.small{font-size:12.5px}
.muted{color:var(--muted)}
.card-actions{display:flex;gap:8px;margin-top:auto;padding-top:2px;flex-wrap:wrap}
.card-actions a.btn{text-decoration:none}
.usage-panel{border-top:1px solid rgba(36,45,62,.7);padding-top:12px;display:flex;flex-direction:column;gap:9px}
.usage-head{display:flex;align-items:center;justify-content:space-between;gap:8px}
.usage-head .mini-label{margin:0}
.usage-head-actions{display:flex;align-items:center;gap:7px}
.usage-updated{color:var(--faint);font-size:11px}
.usage-row{display:flex;flex-direction:column;gap:5px}
.usage-row-head{display:flex;justify-content:space-between;gap:8px;font-size:12px;color:var(--muted)}
.usage-row-head strong{color:var(--fg);font-weight:600;font-variant-numeric:tabular-nums}
.usage-bar{height:6px;border-radius:999px;background:rgba(255,255,255,.07);overflow:hidden}
.usage-bar-fill{height:100%;border-radius:inherit;background:linear-gradient(90deg,#4f8ff7,#7c5cf6)}
.usage-bar-fill.warn{background:linear-gradient(90deg,#f59e0b,#fbbf24)}
.usage-bar-fill.danger{background:linear-gradient(90deg,#ef4444,#f87171)}
.usage-reset{font-size:11px;color:var(--faint)}
.usage-error{font-size:12px;color:#fecaca;line-height:1.5;overflow-wrap:anywhere}
.usage-error a{color:#b9d4ff}
.usage-muted{font-size:12px;color:var(--muted)}
.token-plan-bar{
  display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap;
  padding:9px 11px;border-radius:10px;border:1px solid rgba(110,168,254,.28);
  background:rgba(110,168,254,.08);color:#c3dbff;font-size:12.5px;
}
.token-plan-bar[hidden]{display:none}
.token-plan-bar-actions{display:flex;gap:6px;flex-wrap:wrap}
.token-plan-bar-actions a.btn{text-decoration:none}
.empty-state{
  border:1px dashed var(--border-strong);border-radius:var(--radius);padding:44px 20px;text-align:center;
  background:rgba(18,23,34,.55);
}
.empty-icon{width:48px;height:48px;margin:0 auto 12px;border-radius:14px;display:grid;place-items:center;font-size:22px;background:rgba(110,168,254,.12);border:1px solid rgba(110,168,254,.22)}
.empty-state h3{margin:0 0 6px;font-size:15px}
.empty-state p{margin:0 auto 18px;color:var(--muted);max-width:460px;font-size:13px}
.notice{
  margin-bottom:16px;padding:12px 14px;border-radius:11px;border:1px solid rgba(248,113,113,.32);
  background:rgba(248,113,113,.09);color:#fecaca;font-size:13px;
}
.tiles{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:12px;margin-bottom:16px}
.tile{background:linear-gradient(180deg,rgba(23,29,43,.9),rgba(18,23,34,.92));border:1px solid var(--border);border-radius:13px;padding:15px 16px;min-width:0}
.tile .label{color:var(--muted);font-size:12px;margin-bottom:7px}
.tile .value{font-size:22px;font-weight:700;letter-spacing:-.3px;font-variant-numeric:tabular-nums;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.tile .value.bad{color:#fca5a5}
.table-wrap{overflow-x:auto;margin-top:14px}
table{width:100%;border-collapse:collapse;font-size:12.5px}
th,td{text-align:right;padding:9px 10px;border-bottom:1px solid rgba(36,45,62,.7);white-space:nowrap}
th:first-child,td:first-child{text-align:left}
th{color:var(--faint);font-weight:600;font-size:11px;letter-spacing:.4px;text-transform:uppercase}
tbody tr:last-child td{border-bottom:0}
tbody tr:hover td{background:rgba(255,255,255,.02)}
.status-ok{color:var(--good)}
.status-bad{color:var(--bad)}
.stack{display:flex;flex-direction:column;gap:16px}
.modal{position:fixed;inset:0;z-index:40;display:grid;place-items:center;padding:20px}
.modal-backdrop{position:absolute;inset:0;background:rgba(4,7,12,.72);backdrop-filter:blur(6px)}
.modal-card{
  position:relative;width:min(640px,100%);max-height:calc(100vh - 40px);overflow:auto;
  background:linear-gradient(180deg,#182031,#111621);border:1px solid var(--border-strong);
  border-radius:18px;padding:22px;box-shadow:var(--shadow);
}
.modal:not([hidden]) .modal-card{animation:pop .17s ease-out}
@keyframes pop{from{opacity:0;transform:translateY(8px) scale(.985)}to{opacity:1;transform:none}}
.modal-head{display:flex;align-items:flex-start;justify-content:space-between;gap:14px;margin-bottom:18px}
.modal-head h2{margin:0;font-size:17px}
.modal-head p{margin:4px 0 0;color:var(--muted);font-size:12.5px}
.form{display:flex;flex-direction:column;gap:15px}
.field label{display:block;font-size:12.5px;font-weight:600;margin-bottom:6px;color:#d4dceb}
.req{color:#fca5a5}
.hint{margin-top:6px;color:var(--muted);font-size:12px;line-height:1.5}
.hint code{font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;color:#b9d4ff;background:rgba(110,168,254,.09);padding:1px 5px;border-radius:5px}
.check{display:inline-flex;align-items:center;gap:7px;margin-top:9px;font-size:12.5px;color:#fca5a5;cursor:pointer}
.check input{accent-color:#f87171}
.field-head{display:flex;align-items:center;justify-content:space-between;gap:10px;margin-bottom:6px}
.field-head label{margin-bottom:0}
.model-picker{position:relative}
.model-picker-toggle{display:flex;align-items:center;justify-content:space-between;gap:10px;width:100%;cursor:pointer;text-align:left}
.model-picker-caret{color:var(--muted);font-size:11px;flex:none}
.model-picker-menu{
  position:absolute;left:0;right:0;top:calc(100% + 6px);z-index:30;max-height:220px;overflow:auto;
  padding:6px;border:1px solid var(--border-strong);border-radius:10px;background:var(--panel-2);
  box-shadow:0 14px 32px rgba(0,0,0,.38);
}
.model-picker-menu[hidden]{display:none}
.model-picker-options{display:flex;flex-direction:column;gap:2px}
.field .model-option{display:flex;align-items:center;gap:8px;margin:0;padding:7px 8px;border-radius:7px;font-size:12.5px;font-weight:500;color:var(--fg);cursor:pointer;overflow-wrap:anywhere}
.field .model-option:hover{background:rgba(110,168,254,.09)}
.field .model-option input{accent-color:var(--accent);margin:0;flex:none}
.model-option-empty{padding:8px;color:var(--muted);font-size:12.5px}
.model-chips{margin-top:7px}
.model-chips:empty{display:none;margin-top:0}
.model-chip{display:inline-flex;align-items:center;gap:5px;padding-right:4px}
.model-chip select{appearance:auto;border:1px solid var(--border);border-radius:5px;background:var(--panel-2);color:var(--muted);font:inherit;font-size:11px;padding:1px 3px;max-width:96px}
.model-chip button{appearance:none;border:0;background:transparent;color:inherit;cursor:pointer;padding:0 3px;font-size:13px;line-height:1;opacity:.72}
.model-chip button:hover{opacity:1}
.model-manual{display:flex;gap:8px;margin-top:8px}
.model-manual .input{flex:1;min-width:0;margin:0}
.model-hint-error{color:#fca5a5}
.auto-route-row{display:flex;align-items:center;gap:10px;margin-top:14px;padding-top:14px;border-top:1px solid var(--border)}
.auto-route-row label{display:inline-flex;align-items:center;gap:8px;margin:0;font-size:13px;font-weight:600;color:var(--fg);cursor:pointer}
.auto-route-row input{accent-color:var(--accent);width:15px;height:15px}
.auto-route-row .hint{margin:4px 0 0}
.model-meta-list{display:flex;flex-direction:column;gap:7px;margin-top:8px}
.model-meta-list:empty{display:none}
.model-meta{border:1px solid var(--border);border-radius:9px;background:rgba(255,255,255,.02)}
.model-meta summary{display:flex;align-items:center;justify-content:space-between;gap:8px;padding:8px 10px;cursor:pointer;font-size:12.5px;overflow-wrap:anywhere}
.model-meta summary .muted{font-weight:400;font-size:11.5px;flex:none}
.model-meta-body{padding:0 10px 10px;border-top:1px solid var(--border)}
.model-meta-grid{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:10px;margin-top:10px}
.model-meta-grid .field{margin:0}
.model-meta-grid input,.model-meta-grid select{width:100%;min-width:0}
.meta-caps{display:flex;flex-wrap:wrap;gap:6px 12px;margin-top:11px}
.meta-caps label{display:inline-flex;align-items:center;gap:5px;margin:0;font-size:12px;font-weight:500;color:#d4dceb;cursor:pointer}
.meta-caps input{accent-color:var(--accent);margin:0}
.row-2{display:grid;grid-template-columns:1fr 1.55fr;gap:12px}
.form-error{padding:10px 12px;border-radius:10px;border:1px solid rgba(248,113,113,.32);background:rgba(248,113,113,.09);color:#fecaca;font-size:12.5px;overflow-wrap:anywhere}
.modal-actions{display:flex;justify-content:flex-end;gap:9px;margin-top:2px}
.toasts{position:fixed;right:18px;bottom:18px;z-index:60;display:flex;flex-direction:column;gap:9px;max-width:min(380px,calc(100vw - 36px))}
.toast{
  padding:11px 14px;border-radius:11px;border:1px solid var(--border-strong);background:#182131;color:var(--fg);
  box-shadow:0 14px 36px rgba(0,0,0,.38);font-size:13px;overflow-wrap:anywhere;animation:pop .16s ease-out;
}
.toast.ok{border-color:rgba(52,211,153,.36);color:#c9f7e5}
.toast.error{border-color:rgba(248,113,113,.4);color:#fecaca}
:focus-visible{outline:2px solid rgba(110,168,254,.65);outline-offset:2px}
@media (max-width:820px){
  .tiles{grid-template-columns:repeat(2,minmax(0,1fr))}
  .row-2{grid-template-columns:1fr}
  .model-meta-grid{grid-template-columns:1fr}
}
@media (max-width:620px){
  .page{padding:18px 14px 48px}
  .provider-grid{grid-template-columns:1fr}
  .inline-form{min-width:100%;max-width:none}
  .settings{padding:16px}
  .panel-head{align-items:stretch}
  .modal{padding:12px}
  .modal-card{padding:18px;border-radius:15px}
  .sub{max-width:62vw}
}
</style>
</head>
<body>
<div class="page">
  <header class="topbar">
    <div class="brand">
      <div class="mark">S</div>
      <div>
        <h1>Silphium Gateway</h1>
        <div class="sub" id="sub">连接中…</div>
      </div>
    </div>
    <div class="live"><span id="dot" class="dot"></span><span id="liveText">Gateway</span></div>
  </header>

  <nav class="tabs" role="tablist" aria-label="Gateway sections">
    <button class="tab active" type="button" role="tab" id="tab-btn-providers" aria-selected="true" aria-controls="tab-providers" data-tab="providers">厂商配置</button>
    <button class="tab" type="button" role="tab" id="tab-btn-observability" aria-selected="false" aria-controls="tab-observability" data-tab="observability">运行观测</button>
  </nav>

  <section id="tab-providers" class="tab-panel" role="tabpanel" aria-labelledby="tab-btn-providers">
    <div class="notice" id="providersError" role="alert" hidden></div>

    <div class="panel settings">
      <div class="panel-head">
        <div>
          <h2>虚拟模型映射</h2>
          <p>客户端固定使用模型 <code>silphium</code>。未开启智能路由时转发到下方目标模型；开启后按意图、可用性、延迟与计价类型自动选择：<code>coding_plan</code> 稳定可用时不会切换到后付费，只有它完全不可用时才使用 <code>postpaid</code>（Token Plan / 按量计费均属后付费），不会回退到目标模型。显式模型名与 <code>厂商/模型</code> 始终按原规则转发。</p>
        </div>
        <form id="default-model-form" class="inline-form">
          <input id="default-model" class="input mono" placeholder="deepseek/deepseek-chat" autocomplete="off" aria-label="目标模型">
          <button class="btn primary" id="default-model-save" type="submit">保存</button>
        </form>
      </div>
      <div class="auto-route-row">
        <div>
          <label for="auto-route"><input type="checkbox" id="auto-route"> 开启智能路由（仅对模型 <code>silphium</code> 生效）</label>
          <div class="hint">意图识别：请求含工具 → <code>code</code>；请求体 ≥200KB → <code>long</code>；代码块 → <code>code</code>；否则按代码/推理关键词命中数加权判定，平局取 <code>code</code>，无命中为 <code>chat</code>。候选来自各厂商已配置的 models 及 <code>model_meta</code>，路由结合健康状态（连续失败冷却、429/鉴权冷却）与延迟评分；全部候选不可用时返回 503。</div>
        </div>
      </div>
    </div>

    <div class="section-head">
      <div>
        <h2>转发厂商 <span class="count" id="provider-count">0</span></h2>
        <p>显式路由：按 models 精确匹配，或用 厂商/模型 指定。保存后立即热生效；仅开启智能路由时才会按意图自动选择。</p>
      </div>
      <button class="btn primary add-provider-btn" type="button">+ 添加厂商</button>
    </div>

    <div id="providers" class="provider-grid"></div>
    <div id="empty-providers" class="empty-state" hidden>
      <div class="empty-icon">+</div>
      <h3>还没有配置厂商</h3>
      <p>添加一个模型后端后，Gateway 就会按显式规则把请求转发过去。API Key 只保存在本机配置文件中。</p>
      <button class="btn primary add-provider-btn" type="button">+ 添加第一个厂商</button>
    </div>
  </section>

  <section id="tab-observability" class="tab-panel" role="tabpanel" aria-labelledby="tab-btn-observability" hidden>
    <div class="tiles">
      <div class="tile"><div class="label">请求数</div><div class="value" id="t-requests">0</div></div>
      <div class="tile"><div class="label">已压缩请求</div><div class="value" id="t-compressed">0</div></div>
      <div class="tile"><div class="label">节省字节</div><div class="value" id="t-saved">0 B</div></div>
      <div class="tile"><div class="label">节省率</div><div class="value" id="t-rate">0.0%</div></div>
      <div class="tile"><div class="label">平均延迟</div><div class="value" id="t-latency">0 ms</div></div>
      <div class="tile"><div class="label">响应字节</div><div class="value" id="t-resp">0 B</div></div>
      <div class="tile"><div class="label">错误</div><div class="value" id="t-errors">0</div></div>
      <div class="tile"><div class="label">上游错误</div><div class="value" id="t-upstream">0</div></div>
      <div class="tile"><div class="label">输入 Token</div><div class="value" id="t-prompt">0</div></div>
      <div class="tile"><div class="label">输出 Token</div><div class="value" id="t-completion">0</div></div>
      <div class="tile"><div class="label">缓存命中</div><div class="value" id="t-cached">0</div></div>
      <div class="tile"><div class="label">缓存命中率</div><div class="value" id="t-cache-rate">0.0%</div></div>
    </div>
    <div class="stack">
      <div class="panel">
        <h2>按端点统计</h2>
        <p>不同 API 端点的请求量、压缩收益与字节数。</p>
        <div class="table-wrap">
          <table>
            <thead><tr><th>端点</th><th>请求</th><th>压缩</th><th>输入</th><th>输出</th><th>节省率</th></tr></thead>
            <tbody id="endpoints"><tr><td colspan="6" class="muted">暂无数据</td></tr></tbody>
          </table>
        </div>
      </div>
      <div class="panel">
        <h2>按厂商统计</h2>
        <p>按实际路由厂商汇总的 Token 与缓存命中情况。</p>
        <div class="table-wrap">
          <table>
            <thead><tr><th>厂商</th><th>请求</th><th>输入 Token</th><th>输出 Token</th><th>缓存命中</th><th>缓存写入</th><th>命中率</th></tr></thead>
            <tbody id="vendors"><tr><td colspan="7" class="muted">暂无数据</td></tr></tbody>
          </table>
        </div>
      </div>
      <div class="panel">
        <h2>按模型统计</h2>
        <p>按实际转发的模型汇总的 Token 与缓存命中情况。</p>
        <div class="table-wrap">
          <table>
            <thead><tr><th>模型</th><th>请求</th><th>输入 Token</th><th>输出 Token</th><th>缓存命中</th><th>缓存写入</th><th>命中率</th></tr></thead>
            <tbody id="models"><tr><td colspan="7" class="muted">暂无数据</td></tr></tbody>
          </table>
        </div>
      </div>
      <div class="panel">
        <h2>最近请求</h2>
        <p>环形缓冲区中最近 100 条代理请求。</p>
        <div class="table-wrap">
          <table>
            <thead><tr><th>时间</th><th>端点</th><th>状态</th><th>输入</th><th>输出</th><th>响应</th><th>延迟</th><th>备注</th></tr></thead>
            <tbody id="recent"><tr><td colspan="8" class="muted">暂无数据</td></tr></tbody>
          </table>
        </div>
      </div>
    </div>
  </section>
</div>

<div id="modal" class="modal" hidden>
  <div class="modal-backdrop" data-close="1"></div>
  <div class="modal-card" role="dialog" aria-modal="true" aria-labelledby="modal-title">
    <div class="modal-head">
      <div>
        <h2 id="modal-title">添加厂商</h2>
        <p id="modal-sub">配置一个显式转发的模型后端</p>
      </div>
      <button class="icon-btn" type="button" data-close="1" aria-label="关闭">×</button>
    </div>
    <form id="provider-form" class="form" novalidate>
      <div class="field">
        <label for="p-name">名称 <span class="req">*</span></label>
        <input id="p-name" class="input mono" placeholder="deepseek" autocomplete="off" required>
        <div class="hint">用于显式路由前缀：<code>&lt;名称&gt;/&lt;模型&gt;</code>；不能包含空白或 <code>/</code>。</div>
      </div>
      <div class="row-2">
        <div class="field">
          <label for="p-api-type">API 类型</label>
          <select id="p-api-type" class="input">
            <option value="openai">OpenAI 兼容</option>
            <option value="anthropic">Anthropic</option>
          </select>
        </div>
        <div class="field">
          <label for="p-base-url">Base URL <span class="req">*</span></label>
          <input id="p-base-url" class="input mono" placeholder="https://api.deepseek.com/v1" autocomplete="off" required>
        </div>
      </div>
      <div id="token-plan-bar" class="token-plan-bar" hidden>
        <span>已识别为百炼 Token Plan</span>
        <div class="token-plan-bar-actions">
          <button id="token-plan-fill" class="btn small" type="button">填入默认地址</button>
          <a id="token-plan-console-modal" class="btn small" href="https://bailian.console.aliyun.com/cn-beijing/subscription/token-plan/personal" target="_blank" rel="noopener noreferrer">打开百炼后台 ↗</a>
        </div>
      </div>
      <div class="field">
        <label for="p-api-key">API Key</label>
        <input id="p-api-key" class="input mono" type="password" autocomplete="new-password" placeholder="sk-...">
        <div class="hint" id="key-hint">可选。Key 只保存在本机配置文件中，页面不会回显。</div>
        <label class="check" id="clear-key-row" hidden><input type="checkbox" id="p-clear-key"> 清除已保存的 Key</label>
      </div>
      <div class="field">
        <label for="p-vendor">默认厂商</label>
        <select id="p-vendor" class="input">
          <option value="auto">自动识别（按 Base URL）</option>
          <option value="bailian">阿里云百炼</option>
          <option value="deepseek">DeepSeek</option>
          <option value="volcengine">火山引擎</option>
          <option value="minimax">MiniMax</option>
          <option value="moonshot">Moonshot / Kimi</option>
          <option value="gemini">Google Gemini</option>
          <option value="zhipu">智谱 GLM</option>
          <option value="openai">OpenAI</option>
          <option value="anthropic">Anthropic</option>
          <option value="generic">其他 / 通用</option>
        </select>
        <div class="hint">显式选择后不再依赖 URL 识别，适合透明代理网关；每个模型可在下方单独指定厂商。</div>
      </div>
      <div class="field">
        <label for="p-billing">默认计价类型</label>
        <select id="p-billing" class="input">
          <option value="">未标记</option>
          <option value="coding_plan">Coding Plan</option>
          <option value="postpaid">后付费（Token Plan / 按量）</option>
        </select>
        <div class="hint">只有两类计价：Coding Plan 与后付费；旧标记 token_plan / payg 均视为后付费。单个模型可在下方覆盖。百炼 Token Plan 识别后默认填入后付费。</div>
      </div>
      <div class="field">
        <div class="field-head">
          <label for="model-picker-toggle">模型列表</label>
          <button id="fetch-models" class="btn small" type="button">获取模型</button>
        </div>
        <div class="model-picker" id="model-picker">
          <button id="model-picker-toggle" class="input mono model-picker-toggle" type="button" aria-label="选择模型" aria-haspopup="true" aria-expanded="false" aria-controls="model-picker-menu">
            <span id="model-picker-label">选择模型</span>
            <span class="model-picker-caret" aria-hidden="true">▾</span>
          </button>
          <div id="model-picker-menu" class="model-picker-menu" hidden>
            <div id="model-picker-options" class="model-picker-options"></div>
          </div>
        </div>
        <div id="selected-models" class="chips model-chips"></div>
        <div id="models-status" class="hint" aria-live="polite"></div>
        <div class="model-manual">
          <input id="p-model-manual" class="input mono" placeholder="手动添加模型 ID" autocomplete="off" aria-label="手动添加模型">
          <button id="add-model-manual" class="btn ghost small" type="button">添加</button>
        </div>
        <div class="hint">点击“获取模型”从上游拉取并多选，也可手动添加。每个模型可单独选择厂商；留空时只能用 <code>&lt;名称&gt;/&lt;模型&gt;</code> 指定（唯一厂商时可接受任意模型）。</div>
        <div class="model-meta-list" id="model-meta-editor"></div>
      </div>
      <div id="form-error" class="form-error" role="alert" hidden></div>
      <div class="modal-actions">
        <button class="btn ghost" type="button" data-close="1">取消</button>
        <button class="btn primary" type="submit" id="provider-save">保存厂商</button>
      </div>
    </form>
  </div>
</div>

<div id="toasts" class="toasts" aria-live="polite"></div>

<script>
(function () {
  "use strict";

  var state = { providers: [], default_model: "", auto_route: false, editing: null, usage: {} };
  var BAILIAN_TOKEN_PLAN_URL = "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1";
  var BAILIAN_CONSOLE_URL = "https://bailian.console.aliyun.com/cn-beijing/subscription/token-plan/personal";
  var VENDORS = [
    {value: "auto", label: "自动识别"},
    {value: "bailian", label: "阿里云百炼"},
    {value: "deepseek", label: "DeepSeek"},
    {value: "volcengine", label: "火山引擎"},
    {value: "minimax", label: "MiniMax"},
    {value: "moonshot", label: "Moonshot / Kimi"},
    {value: "gemini", label: "Google Gemini"},
    {value: "zhipu", label: "智谱 GLM"},
    {value: "openai", label: "OpenAI"},
    {value: "anthropic", label: "Anthropic"},
    {value: "generic", label: "其他 / 通用"}
  ];
  var BILLINGS = [
    {value: "", label: "未标记"},
    {value: "coding_plan", label: "Coding Plan"},
    {value: "postpaid", label: "后付费（Token Plan / 按量）"}
  ];
  var CAPABILITIES = [
    {value: "chat", label: "通用对话"},
    {value: "code", label: "代码"},
    {value: "reasoning", label: "推理"},
    {value: "long_context", label: "长上下文"},
    {value: "vision", label: "视觉"},
    {value: "tools", label: "工具调用"}
  ];
  function normalizeBilling(value) {
    if (!value) return "";
    return value === "coding_plan" ? "coding_plan" : "postpaid";
  }
  function billingLabel(value) {
    value = normalizeBilling(value);
    var found = BILLINGS.find(function (item) { return item.value === value; });
    return found && value ? found.label : (value || "");
  }
  function billingOptionsHtml(selected) {
    selected = normalizeBilling(selected);
    return BILLINGS.map(function (item) {
      return '<option value="' + esc(item.value) + '"' + (item.value === selected ? " selected" : "") + '>' +
        esc(item.label) + '</option>';
    }).join("");
  }
  function capabilityLabel(value) {
    var found = CAPABILITIES.find(function (item) { return item.value === value; });
    return found ? found.label : value;
  }
  function formatContextWindow(value) {
    var n = Number(value) || 0;
    if (!n) return "";
    if (n >= 1000000) return (n / 1000000).toFixed(n % 1000000 === 0 ? 0 : 1) + "M";
    if (n >= 1000) return (n / 1000).toFixed(n % 1000 === 0 ? 0 : 1) + "k";
    return String(n);
  }
  function metaSummary(meta) {
    if (!meta) return "";
    var parts = [];
    if (meta.billing) parts.push(billingLabel(meta.billing));
    if (Array.isArray(meta.capabilities) && meta.capabilities.length) {
      parts.push(meta.capabilities.map(capabilityLabel).join("/"));
    }
    if (meta.context_window) parts.push(formatContextWindow(meta.context_window) + " ctx");
    if (meta.quality) parts.push("Q" + meta.quality);
    if (meta.cost) parts.push("C" + meta.cost);
    if (meta.priority) parts.push("P" + meta.priority);
    return parts.join(" · ");
  }
  function vendorLabel(value) {
    var found = VENDORS.find(function (item) { return item.value === value; });
    return found ? found.label : (value || "自动识别");
  }
  function vendorOptionsHtml(selected) {
    return VENDORS.map(function (item) {
      return '<option value="' + esc(item.value) + '"' + (item.value === selected ? ' selected' : '') + '>' +
        esc(item.label) + '</option>';
    }).join("");
  }
  function $(id) { return document.getElementById(id); }
  function esc(value) {
    return String(value == null ? "" : value).replace(/[&<>"']/g, function (c) {
      return {"&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;"}[c];
    });
  }
  function fmtInt(n) {
    return (Number(n) || 0).toLocaleString("zh-CN");
  }
  function fmtBytes(n) {
    n = Number(n) || 0;
    if (n < 1024) return n + " B";
    if (n < 1024 * 1024) return (n / 1024).toFixed(1) + " KB";
    if (n < 1024 * 1024 * 1024) return (n / 1024 / 1024).toFixed(2) + " MB";
    return (n / 1024 / 1024 / 1024).toFixed(2) + " GB";
  }
  function fmtTime(value) {
    var d = new Date(value);
    return isNaN(d.getTime()) ? String(value || "") : d.toLocaleTimeString("zh-CN", {hour12: false});
  }
  function fmtDateTime(value) {
    var d = new Date(Number(value));
    return isNaN(d.getTime()) ? "" : d.toLocaleString("zh-CN", {
      month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false
    });
  }
  function isBailianTokenPlanKey(raw) {
    return String(raw || "").trim().indexOf("sk-sp-") === 0;
  }
  function isBailianTokenPlanURL(raw) {
    try {
      var u = new URL(String(raw || "").trim());
      var h = u.hostname.toLowerCase();
      return h === "token-plan.cn-beijing.maas.aliyuncs.com" ||
        (h.indexOf("token-plan.") === 0 && /\.maas\.aliyuncs\.com$/.test(h));
    } catch (_) {
      return false;
    }
  }
  function pct(inBytes, outBytes) {
    if (!inBytes || inBytes <= 0) return "0.0%";
    var saved = Math.max(0, inBytes - outBytes);
    return (saved / inBytes * 100).toFixed(1) + "%";
  }

  async function api(path, options) {
    var opts = options || {};
    opts.cache = "no-store";
    var res = await fetch(path, opts);
    var text = await res.text();
    var data = null;
    if (text) {
      try { data = JSON.parse(text); } catch (_) { data = null; }
    }
    if (!res.ok) {
      var msg = data && data.error ? data.error
        : (res.status === 401 ? "Gateway 需要访问令牌" : "请求失败（HTTP " + res.status + "）");
      throw new Error(msg);
    }
    return data;
  }

  function toast(message, kind) {
    var el = document.createElement("div");
    el.className = "toast " + (kind || "ok");
    el.textContent = message;
    $("toasts").appendChild(el);
    setTimeout(function () { el.remove(); }, 3600);
  }

  function applyData(data) {
    state.providers = data && Array.isArray(data.providers) ? data.providers : [];
    if (data && typeof data.default_model === "string") {
      state.default_model = data.default_model;
      $("default-model").value = data.default_model;
    }
    if (data && typeof data.auto_route === "boolean") {
      state.auto_route = data.auto_route;
      $("auto-route").checked = data.auto_route;
    }
    var names = {};
    state.providers.forEach(function (p) { names[p.name] = true; });
    Object.keys(state.usage).forEach(function (name) {
      if (!names[name]) delete state.usage[name];
    });
    $("providersError").hidden = true;
    renderProviders();
    ensureUsageLoaded();
  }

  function usageWindowLabel(w) {
    var unitNames = {Hour: "小时", Day: "天", Week: "周", Month: "个月"};
    var unit = unitNames[w.unit] || w.unit || "";
    if (w.count === 1) {
      if (w.unit === "Hour") return "每小时";
      if (w.unit === "Day") return "每天";
      if (w.unit === "Week") return "每周";
      if (w.unit === "Month") return "每月";
    }
    if (w.unit === "Hour") return w.count + " 小时";
    return w.count + " " + unit;
  }

  function usageWindowHtml(label, w) {
    if (!w) return "";
    var reset = w.reset_at
      ? '<span class="usage-reset">重置 ' + esc(fmtDateTime(w.reset_at)) + '</span>'
      : "";
    if (w.used_percent === null || w.used_percent === undefined || isNaN(Number(w.used_percent))) {
      return '<div class="usage-row">' +
        '<div class="usage-row-head"><span>' + label + '</span>' +
          '<span class="usage-muted">该窗口可能不限量，请到百炼后台确认</span></div>' +
        reset +
      '</div>';
    }
    var used = Math.max(0, Math.min(100, Number(w.used_percent) || 0));
    var cls = used >= 90 ? " danger" : (used >= 70 ? " warn" : "");
    return '<div class="usage-row">' +
      '<div class="usage-row-head"><span>' + label + '</span><strong>已用 ' + used.toFixed(1) + '%</strong></div>' +
      '<div class="usage-bar"><div class="usage-bar-fill' + cls + '" style="width:' + used.toFixed(1) + '%"></div></div>' +
      reset +
    '</div>';
  }

  function usageWindowsHtml(data) {
    var windows = data && Array.isArray(data.windows) ? data.windows : [];
    if (!windows.length) {
      windows = [{key: "per1Month", count: 1, unit: "Month"}];
    }
    return windows.map(function (w) {
      return usageWindowHtml(usageWindowLabel(w), w);
    }).join("");
  }

  function renderUsagePanel(p, i) {
    var entry = state.usage[p.name];
    var loading = !!(entry && entry.loading);
    var consoleURL = p.console_url || BAILIAN_CONSOLE_URL;
    var updated = entry && entry.data && entry.data.checked_at
      ? "更新于 " + esc(fmtTime(entry.data.checked_at))
      : "";
    var body;
    if (!entry) {
      body = '<div class="usage-muted">正在获取用量…</div>';
    } else if (entry.data) {
      body = usageWindowsHtml(entry.data);
    } else if (entry.loading) {
      body = '<div class="usage-muted">正在获取用量…</div>';
    } else {
      body = '<div class="usage-error">' + esc(entry.error || "获取用量失败") +
        ' <a href="' + esc(consoleURL) + '" target="_blank" rel="noopener noreferrer">打开百炼后台 ↗</a></div>';
    }
    return '<div class="usage-panel">' +
      '<div class="usage-head">' +
        '<div class="mini-label">Token Plan 用量</div>' +
        '<div class="usage-head-actions">' + updated +
          '<button class="btn small ghost" type="button" data-action="usage" data-index="' + i + '"' +
            (loading ? ' disabled' : '') + '>' + (loading ? '刷新中…' : '刷新') + '</button>' +
        '</div>' +
      '</div>' +
      body +
    '</div>';
  }

  async function loadUsage(name) {
    var existing = state.usage[name];
    if (existing && existing.loading) return;
    state.usage[name] = {loading: true, data: existing ? existing.data : null, error: ""};
    renderProviders();
    try {
      var data = await api("/api/providers/" + encodeURIComponent(name) + "/usage");
      state.usage[name] = {loading: false, data: data, error: ""};
    } catch (err) {
      state.usage[name] = {loading: false, data: null, error: err.message};
    }
    renderProviders();
  }

  function ensureUsageLoaded() {
    state.providers.forEach(function (p) {
      if (p.token_plan && !state.usage[p.name]) loadUsage(p.name);
    });
  }

  function renderProviders() {
    var list = state.providers;
    $("provider-count").textContent = String(list.length);
    $("empty-providers").hidden = list.length > 0;
    var box = $("providers");
    if (!list.length) {
      box.innerHTML = "";
      return;
    }
    box.innerHTML = list.map(function (p, i) {
      var typeLabel = p.api_type === "anthropic" ? "Anthropic" : "OpenAI 兼容";
      var models = Array.isArray(p.models) ? p.models : [];
      var modelVendors = p.model_vendors || {};
      var modelMeta = p.model_meta || {};
      var modelsHtml;
      if (models.length) {
        modelsHtml = '<div class="chips">' + models.map(function (m) {
          var override = modelVendors[m] && modelVendors[m] !== (p.vendor || "auto");
          var summary = metaSummary(modelMeta[m]);
          var suffix = [];
          if (override) suffix.push(vendorLabel(modelVendors[m]));
          if (summary) suffix.push(summary);
          return '<span class="chip mono">' + esc(m) +
            (suffix.length ? ' <span class="muted">· ' + esc(suffix.join(" · ")) + '</span>' : '') +
            '</span>';
        }).join("") + '</div>';
      } else {
        var note = list.length === 1
          ? "接受任意模型（唯一厂商）"
          : "仅支持 " + esc(p.name) + "/模型 显式路由";
        modelsHtml = '<div class="muted small">' + note + '</div>';
      }
      var keyBadge = p.has_api_key
        ? '<span class="badge good">Key 已设置</span>'
        : '<span class="badge warn">未设置 Key</span>';
      var tokenBadge = p.token_plan ? '<span class="badge good">百炼 Token Plan</span>' : '';
      var billingBadge = p.billing
        ? '<span class="badge">' + esc(billingLabel(p.billing)) + '</span>'
        : '';
      var vendorBadge = p.vendor && p.vendor !== "auto"
        ? '<span class="badge">' + esc(vendorLabel(p.vendor)) + '</span>'
        : '<span class="badge">自动识别厂商</span>';
      var consoleURL = p.console_url || BAILIAN_CONSOLE_URL;
      var consoleLink = p.token_plan
        ? '<a class="btn small" href="' + esc(consoleURL) + '" target="_blank" rel="noopener noreferrer">百炼后台 ↗</a>'
        : '';
      return '<article class="provider-card">' +
        '<div class="provider-top">' +
          '<div class="provider-name mono">' + esc(p.name) + '</div>' +
          '<div class="badges">' + tokenBadge + billingBadge + '<span class="badge">' + typeLabel + '</span>' + vendorBadge + keyBadge + '</div>' +
        '</div>' +
        '<div class="provider-url mono" title="' + esc(p.base_url) + '">' + esc(p.base_url) + '</div>' +
        '<div class="provider-models"><div class="mini-label">模型</div>' + modelsHtml + '</div>' +
        '<div class="card-actions">' +
          '<button class="btn small" type="button" data-action="edit" data-index="' + i + '">编辑</button>' +
          consoleLink +
          '<button class="btn small danger" type="button" data-action="delete" data-index="' + i + '">删除</button>' +
        '</div>' +
        (p.token_plan ? renderUsagePanel(p, i) : '') +
      '</article>';
    }).join("");
  }

  async function loadProviders() {
    try {
      applyData(await api("/api/providers"));
    } catch (err) {
      $("providersError").hidden = false;
      $("providersError").textContent = "加载厂商配置失败：" + err.message;
    }
  }

  var modelState = { selected: [], options: [], vendors: {}, meta: {}, loading: false, seq: 0 };

  function normalizeModels(list) {
    var out = [];
    (Array.isArray(list) ? list : []).forEach(function (item) {
      var model = String(item == null ? "" : item).trim();
      if (model && out.indexOf(model) === -1) out.push(model);
    });
    return out;
  }

  function parseModelInput(raw) {
    return normalizeModels(String(raw || "").split(/[\n,]+/));
  }

  function setModelsStatus(message, isError) {
    var el = $("models-status");
    el.textContent = message || "";
    el.className = "hint" + (isError ? " model-hint-error" : "");
  }

  function setPickerOpen(open) {
    $("model-picker-menu").hidden = !open;
    $("model-picker-toggle").setAttribute("aria-expanded", open ? "true" : "false");
  }

  function renderModelOptions() {
    var optionsEl = $("model-picker-options");
    optionsEl.innerHTML = "";
    if (!modelState.options.length) {
      var empty = document.createElement("div");
      empty.className = "model-option-empty";
      empty.textContent = "暂无模型，请先点击“获取模型”";
      optionsEl.appendChild(empty);
      return;
    }
    modelState.options.forEach(function (model) {
      var label = document.createElement("label");
      label.className = "model-option";
      var checkbox = document.createElement("input");
      checkbox.type = "checkbox";
      checkbox.value = model;
      checkbox.checked = modelState.selected.indexOf(model) !== -1;
      var text = document.createElement("span");
      text.className = "mono";
      text.textContent = model;
      label.appendChild(checkbox);
      label.appendChild(text);
      optionsEl.appendChild(label);
    });
  }

  function renderModelSelection() {
    $("model-picker-label").textContent = modelState.selected.length
      ? "已选择 " + modelState.selected.length + " 个模型"
      : "选择模型";
    var chipsEl = $("selected-models");
    chipsEl.innerHTML = "";
    var defaultVendor = $("p-vendor").value || "auto";
    modelState.selected.forEach(function (model) {
      var chip = document.createElement("span");
      chip.className = "chip model-chip";
      var text = document.createElement("span");
      text.className = "mono";
      text.textContent = model;
      var select = document.createElement("select");
      select.setAttribute("aria-label", model + " 的厂商");
      select.title = "该模型的厂商，覆盖默认厂商";
      select.innerHTML = vendorOptionsHtml(modelState.vendors[model] || defaultVendor);
      select.addEventListener("change", function () {
        if (select.value === defaultVendor) delete modelState.vendors[model];
        else modelState.vendors[model] = select.value;
      });
      var remove = document.createElement("button");
      remove.type = "button";
      remove.setAttribute("aria-label", "移除模型 " + model);
      remove.textContent = "×";
      remove.addEventListener("click", function () {
        modelState.selected = modelState.selected.filter(function (m) { return m !== model; });
        delete modelState.vendors[model];
        delete modelState.meta[model];
        renderModelOptions();
        renderModelSelection();
      });
      chip.appendChild(text);
      chip.appendChild(select);
      chip.appendChild(remove);
      chipsEl.appendChild(chip);
    });
    renderModelMetaEditor();
  }

  function cloneModelMeta(raw) {
    var out = {};
    Object.keys(raw || {}).forEach(function (model) {
      var src = raw[model];
      if (!src || typeof src !== "object") return;
      var meta = {};
      if (src.billing) meta.billing = String(src.billing);
      if (Array.isArray(src.capabilities) && src.capabilities.length) {
        meta.capabilities = src.capabilities.map(String);
      }
      ["context_window", "quality", "cost", "priority"].forEach(function (key) {
        var n = Number(src[key]);
        if (n > 0) meta[key] = Math.floor(n);
      });
      if (Object.keys(meta).length) out[model] = meta;
    });
    return out;
  }

  function renderModelMetaEditor() {
    var box = $("model-meta-editor");
    if (!box) return;
    if (!modelState.selected.length) {
      box.innerHTML = "";
      return;
    }
    box.innerHTML = modelState.selected.map(function (model) {
      var meta = modelState.meta[model] || {};
      var caps = Array.isArray(meta.capabilities) ? meta.capabilities : [];
      var summary = metaSummary(meta) || "未标记";
      var capsHtml = CAPABILITIES.map(function (item) {
        var checked = caps.indexOf(item.value) !== -1 ? " checked" : "";
        return '<label><input type="checkbox" data-model="' + esc(model) + '" data-cap="' + esc(item.value) + '"' + checked + '>' +
          esc(item.label) + '</label>';
      }).join("");
      var open = summary === "未标记" ? "" : " open";
      return '<details class="model-meta"' + open + '>' +
        '<summary><span class="mono">' + esc(model) + '</span><span class="muted meta-summary">' + esc(summary) + '</span></summary>' +
        '<div class="model-meta-body">' +
          '<div class="model-meta-grid">' +
            '<div class="field"><label>模型类型</label><select class="input" data-model="' + esc(model) + '" data-meta-field="billing">' +
              billingOptionsHtml(meta.billing) + '</select></div>' +
            '<div class="field"><label>上下文窗口</label><input class="input mono" type="number" min="0" step="1024" placeholder="如 128000" data-model="' + esc(model) + '" data-meta-field="context_window" value="' + esc(meta.context_window || "") + '"></div>' +
            '<div class="field"><label>质量 0-5</label><input class="input mono" type="number" min="0" max="5" step="1" placeholder="0" data-model="' + esc(model) + '" data-meta-field="quality" value="' + esc(meta.quality || "") + '"></div>' +
            '<div class="field"><label>成本 0-5</label><input class="input mono" type="number" min="0" max="5" step="1" placeholder="0" data-model="' + esc(model) + '" data-meta-field="cost" value="' + esc(meta.cost || "") + '"></div>' +
            '<div class="field"><label>优先级 0-100</label><input class="input mono" type="number" min="0" max="100" step="1" placeholder="0" data-model="' + esc(model) + '" data-meta-field="priority" value="' + esc(meta.priority || "") + '"></div>' +
          '</div>' +
          '<div class="meta-caps"><span class="muted small">能力</span>' + capsHtml + '</div>' +
        '</div>' +
      '</details>';
    }).join("");
  }

  function updateModelMeta(target) {
    if (!target || !target.getAttribute) return;
    var model = target.getAttribute("data-model");
    if (!model || modelState.selected.indexOf(model) === -1) return;
    var meta = Object.assign({}, modelState.meta[model] || {});
    if (target.hasAttribute("data-cap")) {
      var cap = target.getAttribute("data-cap");
      var caps = Array.isArray(meta.capabilities) ? meta.capabilities.slice() : [];
      if (target.checked) {
        if (caps.indexOf(cap) === -1) caps.push(cap);
      } else {
        caps = caps.filter(function (item) { return item !== cap; });
      }
      caps = CAPABILITIES.map(function (item) { return item.value; }).filter(function (value) {
        return caps.indexOf(value) !== -1;
      });
      if (caps.length) meta.capabilities = caps;
      else delete meta.capabilities;
    } else {
      var field = target.getAttribute("data-meta-field");
      if (!field) return;
      if (field === "billing") {
        if (target.value) meta.billing = target.value;
        else delete meta.billing;
      } else {
        var n = parseInt(target.value, 10);
        if (!isNaN(n) && n > 0) meta[field] = n;
        else delete meta[field];
      }
    }
    if (Object.keys(meta).length) modelState.meta[model] = meta;
    else delete modelState.meta[model];
    var details = target.closest ? target.closest(".model-meta") : null;
    if (details) {
      var summaryEl = details.querySelector(".meta-summary");
      if (summaryEl) summaryEl.textContent = metaSummary(meta) || "未标记";
    }
  }

  function payloadModelMeta(models) {
    var out = {};
    models.forEach(function (model) {
      var meta = modelState.meta[model];
      if (!meta) return;
      var clean = {};
      if (meta.billing) clean.billing = meta.billing;
      if (Array.isArray(meta.capabilities) && meta.capabilities.length) {
        clean.capabilities = CAPABILITIES.map(function (item) { return item.value; }).filter(function (value) {
          return meta.capabilities.indexOf(value) !== -1;
        });
      }
      ["context_window", "quality", "cost", "priority"].forEach(function (key) {
        var n = Number(meta[key]);
        if (n > 0) clean[key] = Math.floor(n);
      });
      if (Object.keys(clean).length) out[model] = clean;
    });
    return out;
  }

  function renderModelPicker() {
    renderModelOptions();
    renderModelSelection();
  }

  function addManualModels() {
    var input = $("p-model-manual");
    var models = parseModelInput(input.value);
    if (!models.length) return;
    models.forEach(function (model) {
      if (modelState.options.indexOf(model) === -1) modelState.options.push(model);
      if (modelState.selected.indexOf(model) === -1) modelState.selected.push(model);
    });
    input.value = "";
    renderModelPicker();
    setModelsStatus("", false);
  }

  async function fetchModels() {
    if (modelState.loading) return;
    var baseURL = $("p-base-url").value.trim();
    if (!baseURL) {
      setModelsStatus("请先填写 Base URL", true);
      $("p-base-url").focus();
      return;
    }
    var seq = modelState.seq;
    modelState.loading = true;
    var btn = $("fetch-models");
    btn.disabled = true;
    btn.textContent = "获取中…";
    setModelsStatus("正在从上游获取模型…", false);
    try {
      var data = await api("/api/providers/models", {
        method: "POST",
        headers: {"Content-Type": "application/json"},
        body: JSON.stringify({
          name: state.editing || "",
          base_url: baseURL,
          api_type: $("p-api-type").value,
          api_key: $("p-api-key").value.trim()
        })
      });
      if (seq !== modelState.seq) return;
      var fetched = normalizeModels(data && data.models);
      modelState.options = normalizeModels(fetched.concat(modelState.selected));
      renderModelPicker();
      if (fetched.length) {
        setModelsStatus("已获取 " + fetched.length + " 个模型，请在下拉中选择", false);
        setPickerOpen(true);
      } else {
        setModelsStatus("上游没有返回可用模型", true);
      }
    } catch (err) {
      if (seq === modelState.seq) setModelsStatus("获取模型失败：" + err.message, true);
    } finally {
      if (seq === modelState.seq) {
        modelState.loading = false;
        btn.disabled = false;
        btn.textContent = "获取模型";
      }
    }
  }

  function showFormError(message) {
    $("form-error").textContent = message;
    $("form-error").hidden = false;
  }

  function syncTokenPlanUI(forceDetected) {
    var bar = $("token-plan-bar");
    var base = $("p-base-url").value.trim();
    var detected = !!forceDetected ||
      isBailianTokenPlanKey($("p-api-key").value) ||
      isBailianTokenPlanURL(base);
    bar.hidden = !detected;
    if (!detected) return;
    if (!$("p-billing").value) $("p-billing").value = "postpaid";
    $("token-plan-fill").hidden = base === BAILIAN_TOKEN_PLAN_URL;
    $("token-plan-console-modal").href = BAILIAN_CONSOLE_URL;
  }

  function applyTokenPlanBaseURL() {
    $("p-base-url").value = BAILIAN_TOKEN_PLAN_URL;
    $("p-api-type").value = "openai";
    $("p-vendor").value = "bailian";
    syncTokenPlanUI(true);
    renderModelSelection();
    setModelsStatus("已填入百炼 Token Plan 兼容地址", false);
  }

  function openModal(provider) {
    state.editing = provider ? provider.name : null;
    var editing = !!provider;
    $("modal-title").textContent = editing ? "编辑厂商" : "添加厂商";
    $("modal-sub").textContent = editing ? "更新 " + provider.name + " 的配置" : "配置一个显式转发的模型后端";
    $("p-name").value = editing ? provider.name : "";
    $("p-api-type").value = editing ? (provider.api_type || "openai") : "openai";
    $("p-base-url").value = editing ? (provider.base_url || "") : "";
    $("p-vendor").value = editing ? (provider.vendor || "auto") : "auto";
    $("p-billing").value = editing ? (provider.billing || "") : "";
    $("p-api-key").value = "";
    $("p-api-key").placeholder = editing
      ? (provider.has_api_key ? "留空保持当前 Key" : "未设置；填写以添加")
      : "sk-...";
    $("key-hint").textContent = editing
      ? (provider.has_api_key ? "已保存 Key；留空保持不变，填写则覆盖。" : "当前未保存 Key；填写后保存。")
      : "可选。Key 只保存在本机配置文件中，页面不会回显。";
    $("clear-key-row").hidden = !(editing && provider.has_api_key);
    $("p-clear-key").checked = false;
    modelState.seq += 1;
    modelState.loading = false;
    modelState.selected = editing && Array.isArray(provider.models) ? normalizeModels(provider.models) : [];
    modelState.options = modelState.selected.slice();
    modelState.vendors = editing && provider.model_vendors ? Object.assign({}, provider.model_vendors) : {};
    modelState.meta = editing && provider.model_meta ? cloneModelMeta(provider.model_meta) : {};
    $("fetch-models").disabled = false;
    $("fetch-models").textContent = "获取模型";
    $("p-model-manual").value = "";
    setPickerOpen(false);
    renderModelPicker();
    setModelsStatus("", false);
    syncTokenPlanUI(editing && !!provider.token_plan);
    $("form-error").hidden = true;
    $("form-error").textContent = "";
    $("modal").hidden = false;
    document.body.classList.add("modal-open");
    setTimeout(function () { $("p-name").focus(); }, 0);
  }

  function closeModal() {
    modelState.seq += 1;
    modelState.loading = false;
    setPickerOpen(false);
    $("modal").hidden = true;
    document.body.classList.remove("modal-open");
    state.editing = null;
  }

  async function deleteProvider(provider) {
    if (!window.confirm('删除厂商 "' + provider.name + '"？\n删除后使用该厂商的模型将无法转发。')) return;
    try {
      applyData(await api("/api/providers/" + encodeURIComponent(provider.name), {method: "DELETE"}));
      toast("已删除厂商 " + provider.name, "ok");
    } catch (err) {
      toast(err.message, "error");
    }
  }

  $("providers").addEventListener("click", function (ev) {
    var btn = ev.target.closest("button[data-action]");
    if (!btn) return;
    var provider = state.providers[Number(btn.getAttribute("data-index"))];
    if (!provider) return;
    var action = btn.getAttribute("data-action");
    if (action === "edit") openModal(provider);
    else if (action === "usage") loadUsage(provider.name);
    else deleteProvider(provider);
  });

  document.querySelectorAll(".add-provider-btn").forEach(function (btn) {
    btn.addEventListener("click", function () { openModal(null); });
  });
  document.querySelectorAll("[data-close]").forEach(function (el) {
    el.addEventListener("click", closeModal);
  });
  $("fetch-models").addEventListener("click", fetchModels);
  $("token-plan-fill").addEventListener("click", applyTokenPlanBaseURL);
  $("p-api-key").addEventListener("input", function () {
    var key = $("p-api-key").value.trim();
    var base = $("p-base-url").value.trim();
    if (isBailianTokenPlanKey(key)) {
      if (!base) {
        $("p-base-url").value = BAILIAN_TOKEN_PLAN_URL;
        $("p-api-type").value = "openai";
        if ($("p-vendor").value === "auto") {
          $("p-vendor").value = "bailian";
          renderModelSelection();
        }
        setModelsStatus("已识别百炼 Token Plan，填入默认兼容地址", false);
      }
      syncTokenPlanUI(true);
    } else {
      syncTokenPlanUI(false);
    }
  });
  $("p-base-url").addEventListener("input", function () {
    if (isBailianTokenPlanURL($("p-base-url").value)) $("p-api-type").value = "openai";
    syncTokenPlanUI(false);
  });
  $("p-vendor").addEventListener("change", function () {
    renderModelSelection();
  });
  $("model-meta-editor").addEventListener("input", function (ev) {
    updateModelMeta(ev.target);
  });
  $("model-meta-editor").addEventListener("change", function (ev) {
    updateModelMeta(ev.target);
  });
  $("model-picker-toggle").addEventListener("click", function () {
    setPickerOpen($("model-picker-menu").hidden);
  });
  $("model-picker-options").addEventListener("change", function (ev) {
    var target = ev.target;
    if (!target || target.type !== "checkbox") return;
    var model = target.value;
    if (target.checked) {
      if (modelState.selected.indexOf(model) === -1) modelState.selected.push(model);
    } else {
      modelState.selected = modelState.selected.filter(function (m) { return m !== model; });
      delete modelState.meta[model];
    }
    renderModelSelection();
  });
  $("add-model-manual").addEventListener("click", addManualModels);
  $("p-model-manual").addEventListener("keydown", function (ev) {
    if (ev.key === "Enter") {
      ev.preventDefault();
      addManualModels();
    }
  });
  document.addEventListener("click", function (ev) {
    if (!$("model-picker-menu").hidden && !(ev.target && ev.target.closest && ev.target.closest("#model-picker, #selected-models, .model-manual"))) {
      setPickerOpen(false);
    }
  });
  document.addEventListener("keydown", function (ev) {
    if (ev.key !== "Escape") return;
    if (!$("model-picker-menu").hidden) {
      setPickerOpen(false);
      $("model-picker-toggle").focus();
      return;
    }
    if (!$("modal").hidden) closeModal();
  });

  $("provider-form").addEventListener("submit", async function (ev) {
    ev.preventDefault();
    var name = $("p-name").value.trim();
    var baseURL = $("p-base-url").value.trim();
    if (!name) { showFormError("请填写厂商名称"); return; }
    if (!baseURL) { showFormError("请填写 Base URL"); return; }
    var models = normalizeModels(modelState.selected);
    var modelVendors = {};
    models.forEach(function (model) {
      if (modelState.vendors[model]) modelVendors[model] = modelState.vendors[model];
    });
    var payload = {
      name: name,
      base_url: baseURL,
      api_type: $("p-api-type").value,
      vendor: $("p-vendor").value,
      billing: $("p-billing").value,
      model_vendors: modelVendors,
      models: models,
      model_meta: payloadModelMeta(models)
    };
    var apiKey = $("p-api-key").value.trim();
    if (apiKey) payload.api_key = apiKey;
    else if (!$("clear-key-row").hidden && $("p-clear-key").checked) payload.api_key = "";
    var editing = state.editing;
    var saveBtn = $("provider-save");
    saveBtn.disabled = true;
    saveBtn.textContent = "保存中…";
    try {
      var data = await api(
        editing ? "/api/providers/" + encodeURIComponent(editing) : "/api/providers",
        {
          method: editing ? "PUT" : "POST",
          headers: {"Content-Type": "application/json"},
          body: JSON.stringify(payload)
        }
      );
      if (editing) delete state.usage[editing];
      delete state.usage[name];
      applyData(data);
      closeModal();
      toast(editing ? "已更新厂商 " + name : "已添加厂商 " + name, "ok");
    } catch (err) {
      showFormError(err.message);
    } finally {
      saveBtn.disabled = false;
      saveBtn.textContent = "保存厂商";
    }
  });

  $("default-model-form").addEventListener("submit", async function (ev) {
    ev.preventDefault();
    var btn = $("default-model-save");
    btn.disabled = true;
    btn.textContent = "保存中…";
    try {
      var data = await api("/api/default-model", {
        method: "PUT",
        headers: {"Content-Type": "application/json"},
        body: JSON.stringify({default_model: $("default-model").value.trim()})
      });
      applyData(data);
      toast("虚拟模型目标已保存", "ok");
    } catch (err) {
      toast(err.message, "error");
    } finally {
      btn.disabled = false;
      btn.textContent = "保存";
    }
  });

  $("auto-route").addEventListener("change", async function (ev) {
    var input = ev.target;
    var next = input.checked;
    input.disabled = true;
    try {
      var data = await api("/api/auto-route", {
        method: "PUT",
        headers: {"Content-Type": "application/json"},
        body: JSON.stringify({auto_route: next})
      });
      applyData(data);
      toast(next ? "已开启智能路由" : "已关闭智能路由", "ok");
    } catch (err) {
      input.checked = !next;
      toast(err.message, "error");
    } finally {
      input.disabled = false;
    }
  });

  function setTab(name) {
    document.querySelectorAll(".tab").forEach(function (btn) {
      var active = btn.getAttribute("data-tab") === name;
      btn.classList.toggle("active", active);
      btn.setAttribute("aria-selected", active ? "true" : "false");
    });
    $("tab-providers").hidden = name !== "providers";
    $("tab-observability").hidden = name !== "observability";
    if (name === "observability") refreshStats();
  }
  document.querySelectorAll(".tab").forEach(function (btn) {
    btn.addEventListener("click", function () { setTab(btn.getAttribute("data-tab")); });
  });

  function setOnline(online, message) {
    $("dot").className = "dot " + (online ? "ok" : "bad");
    $("liveText").textContent = online ? "在线" : "不可达";
    $("sub").textContent = message;
  }

  async function refreshStats() {
    try {
      var s = await api("/stats");
      setOnline(true, "运行时间 " + (s.uptime || "0s") + " · " + location.host + " · 每 2 秒刷新");
      $("t-requests").textContent = fmtInt(s.requests);
      $("t-compressed").textContent = fmtInt(s.compressed);
      $("t-saved").textContent = fmtBytes(s.bytes_saved);
      $("t-rate").textContent = ((Number(s.save_rate) || 0) * 100).toFixed(1) + "%";
      $("t-latency").textContent = fmtInt(s.avg_latency_ms) + " ms";
      $("t-resp").textContent = fmtBytes(s.resp_bytes);
      $("t-errors").textContent = fmtInt(s.errors);
      $("t-errors").className = "value" + (s.errors > 0 ? " bad" : "");
      $("t-upstream").textContent = fmtInt(s.upstream_errors);
      $("t-upstream").className = "value" + (s.upstream_errors > 0 ? " bad" : "");
      $("t-prompt").textContent = fmtInt(s.prompt_tokens);
      $("t-completion").textContent = fmtInt(s.completion_tokens);
      $("t-cached").textContent = fmtInt(s.cached_tokens);
      $("t-cache-rate").textContent = ((Number(s.cache_hit_rate) || 0) * 100).toFixed(1) + "%";

      var eps = s.by_endpoint || {};
      var keys = Object.keys(eps).sort();
      $("endpoints").innerHTML = keys.length ? keys.map(function (key) {
        var e = eps[key] || {};
        return '<tr>' +
          '<td class="mono">' + esc(key) + '</td>' +
          '<td>' + fmtInt(e.requests) + '</td>' +
          '<td>' + fmtInt(e.compressed) + '</td>' +
          '<td>' + fmtBytes(e.bytes_in) + '</td>' +
          '<td>' + fmtBytes(e.bytes_out) + '</td>' +
          '<td>' + pct(e.bytes_in, e.bytes_out) + '</td>' +
        '</tr>';
      }).join("") : '<tr><td colspan="6" class="muted">暂无数据</td></tr>';

      function renderTokenStats(id, data) {
        var stats = data || {};
        var keys = Object.keys(stats).sort();
        $(id).innerHTML = keys.length ? keys.map(function (key) {
          var t = stats[key] || {};
          return '<tr>' +
            '<td class="mono">' + esc(key) + '</td>' +
            '<td>' + fmtInt(t.requests) + '</td>' +
            '<td>' + fmtInt(t.prompt_tokens) + '</td>' +
            '<td>' + fmtInt(t.completion_tokens) + '</td>' +
            '<td>' + fmtInt(t.cached_tokens) + '</td>' +
            '<td>' + fmtInt(t.cache_write_tokens) + '</td>' +
            '<td>' + ((Number(t.cache_hit_rate) || 0) * 100).toFixed(1) + '%</td>' +
          '</tr>';
        }).join("") : '<tr><td colspan="7" class="muted">暂无数据</td></tr>';
      }
      renderTokenStats("vendors", s.by_vendor);
      renderTokenStats("models", s.by_model);

      var recent = Array.isArray(s.recent) ? s.recent.slice().reverse() : [];
      $("recent").innerHTML = recent.length ? recent.map(function (r) {
        var ok = r.status >= 200 && r.status < 400 && !r.error;
        return '<tr>' +
          '<td>' + esc(fmtTime(r.time)) + '</td>' +
          '<td class="mono">' + esc(r.endpoint) + '</td>' +
          '<td class="' + (ok ? "status-ok" : "status-bad") + '">' + esc(r.status) + '</td>' +
          '<td>' + fmtBytes(r.in_bytes) + '</td>' +
          '<td>' + fmtBytes(r.out_bytes) + '</td>' +
          '<td>' + fmtBytes(r.resp_bytes) + '</td>' +
          '<td>' + fmtInt(r.latency_ms) + ' ms</td>' +
          '<td class="muted">' + esc(r.error || (r.compressed ? "已压缩" : "")) + '</td>' +
        '</tr>';
      }).join("") : '<tr><td colspan="8" class="muted">暂无数据</td></tr>';
    } catch (err) {
      setOnline(false, "无法连接 Gateway：" + err.message);
    }
  }

  loadProviders();
  refreshStats();
  setInterval(refreshStats, 2000);
})();
</script>
</body>
</html>
`
