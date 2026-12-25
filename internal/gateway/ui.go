package gateway

// dashboardHTML is a self-contained observability page for the gateway.
// It polls /stats every 2s and renders counters, a simple bar chart of
// per-endpoint bytes, and the recent-requests table. No external assets.
const dashboardHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Silphium Gateway</title>
<style>
  :root { --bg:#0f1115; --panel:#171a21; --border:#262b36; --fg:#e6e8ee; --muted:#8b93a7;
          --accent:#6ea8fe; --good:#4ade80; --bad:#f87171; --warn:#fbbf24; }
  * { box-sizing: border-box; }
  body { margin:0; font:14px/1.5 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;
         background:var(--bg); color:var(--fg); padding:24px; }
  h1 { font-size:18px; margin:0 0 4px; font-weight:600; }
  .sub { color:var(--muted); font-size:12px; margin-bottom:20px; }
  .tiles { display:grid; grid-template-columns:repeat(auto-fit,minmax(150px,1fr)); gap:12px; margin-bottom:20px; }
  .tile { background:var(--panel); border:1px solid var(--border); border-radius:10px; padding:14px 16px; }
  .tile .label { color:var(--muted); font-size:11px; text-transform:uppercase; letter-spacing:.05em; }
  .tile .value { font-size:24px; font-weight:600; margin-top:4px; font-variant-numeric:tabular-nums; }
  .tile .value.good { color:var(--good); }
  .panel { background:var(--panel); border:1px solid var(--border); border-radius:10px; padding:16px; margin-bottom:16px; }
  .panel h2 { font-size:13px; margin:0 0 12px; color:var(--muted); font-weight:600; text-transform:uppercase; letter-spacing:.05em; }
  table { width:100%; border-collapse:collapse; font-variant-numeric:tabular-nums; }
  th, td { text-align:left; padding:6px 8px; border-bottom:1px solid var(--border); font-size:12px; }
  th { color:var(--muted); font-weight:500; }
  .num { text-align:right; }
  .bar { height:8px; background:var(--border); border-radius:4px; overflow:hidden; min-width:60px; }
  .bar > span { display:block; height:100%; background:var(--accent); }
  .ok { color:var(--good); } .err { color:var(--bad); } .warn { color:var(--warn); }
  .empty { color:var(--muted); font-style:italic; padding:8px 0; }
  .dot { display:inline-block; width:8px; height:8px; border-radius:50%; background:var(--good); margin-right:6px; }
  .dot.down { background:var(--bad); }
</style>
</head>
<body>
<h1><span id="dot" class="dot"></span>Silphium Gateway</h1>
<div class="sub" id="sub">connecting…</div>

<div class="tiles">
  <div class="tile"><div class="label">Requests</div><div class="value" id="requests">–</div></div>
  <div class="tile"><div class="label">Compressed</div><div class="value good" id="compressed">–</div></div>
  <div class="tile"><div class="label">Bytes saved</div><div class="value good" id="saved">–</div></div>
  <div class="tile"><div class="label">Save rate</div><div class="value" id="rate">–</div></div>
  <div class="tile"><div class="label">Avg latency</div><div class="value" id="latency">–</div></div>
  <div class="tile"><div class="label">Resp bytes</div><div class="value" id="respbytes">–</div></div>
  <div class="tile"><div class="label">Errors</div><div class="value" id="errors">–</div></div>
  <div class="tile"><div class="label">Upstream errors</div><div class="value" id="upstream_errors">–</div></div>
</div>

<div class="panel">
  <h2>By endpoint</h2>
  <table>
    <thead><tr><th>Endpoint</th><th class="num">Requests</th><th class="num">Compressed</th>
      <th class="num">In</th><th class="num">Out</th><th>Reduction</th></tr></thead>
    <tbody id="endpoints"><tr><td colspan="6" class="empty">No requests yet</td></tr></tbody>
  </table>
</div>

<div class="panel">
  <h2>Recent requests</h2>
  <table>
    <thead><tr><th>#</th><th>Time</th><th>Endpoint</th><th class="num">Status</th>
      <th class="num">In</th><th class="num">Out</th><th class="num">Resp</th><th class="num">Latency</th></tr></thead>
    <tbody id="recent"><tr><td colspan="8" class="empty">No requests yet</td></tr></tbody>
  </table>
</div>

<script>
function fmtBytes(n) {
  if (n === undefined || n === null) return "–";
  if (n < 1024) return n + " B";
  if (n < 1024*1024) return (n/1024).toFixed(1) + " KB";
  return (n/1024/1024).toFixed(2) + " MB";
}
function esc(s) {
  return String(s).replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
}
async function refresh() {
  try {
    const r = await fetch("/stats", {cache: "no-store"});
    const s = await r.json();
    document.getElementById("dot").className = "dot";
    document.getElementById("sub").textContent = "uptime " + s.uptime + " · gateway :20188 · auto-refresh 2s";
    document.getElementById("requests").textContent = s.requests;
    document.getElementById("compressed").textContent = s.compressed;
    document.getElementById("saved").textContent = fmtBytes(s.bytes_saved);
    document.getElementById("rate").textContent = (s.save_rate*100).toFixed(1) + "%";
    document.getElementById("latency").textContent = s.avg_latency_ms + " ms";
    document.getElementById("respbytes").textContent = fmtBytes(s.resp_bytes);
    document.getElementById("errors").textContent = s.errors;
    document.getElementById("upstream_errors").textContent = s.upstream_errors;

    const epBody = document.getElementById("endpoints");
    const eps = Object.entries(s.by_endpoint || {});
    if (eps.length === 0) {
      epBody.innerHTML = '<tr><td colspan="6" class="empty">No requests yet</td></tr>';
    } else {
      epBody.innerHTML = eps.map(([name, e]) => {
        const red = e.bytes_in > 0 ? (1 - e.bytes_out/e.bytes_in) : 0;
        const pct = Math.max(0, Math.min(100, red*100));
        return '<tr><td>' + esc(name) + '</td>' +
          '<td class="num">' + e.requests + '</td>' +
          '<td class="num">' + e.compressed + '</td>' +
          '<td class="num">' + fmtBytes(e.bytes_in) + '</td>' +
          '<td class="num">' + fmtBytes(e.bytes_out) + '</td>' +
          '<td><div style="display:flex;align-items:center;gap:8px"><div class="bar" style="flex:1"><span style="width:' + pct + '%"></span></div>' +
          '<span>' + pct.toFixed(0) + '%</span></div></td></tr>';
      }).join("");
    }

    const recBody = document.getElementById("recent");
    const rec = (s.recent || []).slice().reverse();
    if (rec.length === 0) {
      recBody.innerHTML = '<tr><td colspan="8" class="empty">No requests yet</td></tr>';
    } else {
      recBody.innerHTML = rec.map(x => {
        const ok = x.status >= 200 && x.status < 300 && !x.error;
        return '<tr>' +
          '<td>' + x.seq + '</td>' +
          '<td>' + new Date(x.time).toLocaleTimeString() + '</td>' +
          '<td>' + esc(x.endpoint) + '</td>' +
          '<td class="num ' + (ok ? 'ok' : 'err') + '">' + (x.error ? esc(x.error) : x.status) + '</td>' +
          '<td class="num">' + fmtBytes(x.in_bytes) + '</td>' +
          '<td class="num">' + fmtBytes(x.out_bytes) + '</td>' +
          '<td class="num">' + fmtBytes(x.resp_bytes) + '</td>' +
          '<td class="num">' + x.latency_ms + ' ms</td></tr>';
      }).join("");
    }
  } catch (e) {
    document.getElementById("dot").className = "dot down";
    document.getElementById("sub").textContent = "gateway unreachable: " + e;
  }
}
refresh();
setInterval(refresh, 2000);
</script>
</body>
</html>
`
