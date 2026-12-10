const RUN = document.body.dataset.run;
const log = document.getElementById("log"), state = document.getElementById("state");
const es = new EventSource("/runs/" + RUN + "/log");
// Lines arrive one event each, and are appended as one text node per frame: adding them to
// textContent one by one re-copies the whole log each time, which stalls on a long log.
let lines = [], queued = false;
const flush = () => {
  queued = false;
  if (!lines.length) return;
  log.append(document.createTextNode(lines.join("\n") + "\n"));
  lines = [];
  log.scrollTop = log.scrollHeight;
};
es.onmessage = e => { lines.push(e.data); if (!queued) { queued = true; requestAnimationFrame(flush); } };
// A running page reloads when the run finishes, so the steps and artifacts show in full.
es.addEventListener("done", e => { es.close(); flush(); if (state.textContent !== e.data) location.reload(); });
// Heavy checks: the release workflows, dispatched on the run's branch without a release.
const heavy = document.getElementById("heavy");
const h = s => String(s).replace(/[&<>"]/g, c => ({"&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;"})[c]);
fetch("/runs/" + RUN + "/heavy").then(async r => {
  if (!r.ok) { heavy.innerHTML = "<p>" + h(await r.text()) + "</p>"; return; }
  const d = await r.json(), ws = d.workflows || [];
  if (!ws.length) { heavy.innerHTML = "<p>No workflow here runs on a release and by hand.</p>"; return; }
  heavy.innerHTML = "<p>A release runs these. This button runs them on <code>" + h(d.branch) + "</code> without one. Their results show under GitHub checks.</p>" +
    (d.moved ? '<p class="failed"><code>' + h(d.branch) + "</code> is at <code>" + h(d.head.slice(0, 12)) + "</code> now, so they would run that commit, not this run's.</p>" : "") +
    ws.map(w => '<label><input type="checkbox" value="' + h(w.file) + '"' + (w.publishes ? "" : " checked") + "> " + h(w.name) +
      " <code>" + h(w.file) + "</code>" + (w.publishes ? ' <span class="failed">deploys or publishes</span>' : "") + "</label><br>").join("") +
    '<p><button id="run-heavy">Run on ' + h(d.branch) + '</button> <span id="heavy-result"></span></p>';
  document.getElementById("run-heavy").onclick = async () => {
    const files = [...heavy.querySelectorAll("input:checked")].map(i => i.value), out = document.getElementById("heavy-result");
    out.textContent = "Starting…";
    const res = await fetch("/runs/" + RUN + "/heavy", {method: "POST", headers: {"Content-Type": "application/json"}, body: JSON.stringify({workflows: files})});
    const body = await res.json();
    out.textContent = (body.started && body.started.length ? "Started " + body.started.join(", ") + ". " : "") + (body.error || "Reload in a minute for their results.");
  };
});
const op = document.getElementById("open-pr");
if (op) op.onclick = async () => {
  op.disabled = true;
  const res = await fetch("/runs/" + RUN + "/open-pr", {method: "POST", headers: {"Content-Type": "application/json"}, body: "{}"});
  const body = await res.json();
  document.getElementById("open-pr-result").innerHTML = body.url ? 'Opened <a href="' + body.url + '">#' + body.number + "</a>." : h(body.error);
  if (!body.url) op.disabled = false;
};
const rr = document.getElementById("rerun");
if (rr) rr.onclick = async () => {
  const res = await fetch("/runs/" + RUN + "/rerun", {method: "POST", headers: {"Content-Type": "application/json"}, body: "{}"});
  const body = await res.json();
  if (body.id) location.href = "/runs/" + body.id;
  else document.getElementById("rerun-result").textContent = body.error;
};
const hl = document.getElementById("heavy-local");
if (hl) hl.onclick = async () => {
  const out = document.getElementById("heavy-local-result");
  const res = await fetch("/runs/" + RUN + "/heavy-local", {method: "POST", headers: {"Content-Type": "application/json"}, body: "{}"});
  const body = await res.json();
  out.innerHTML = body.error ? h(body.error) : 'Queued <a href="/runs/' + body.id + '">run #' + body.id + "</a>.";
};
// Failed steps show their log's last 40 lines.
for (const pre of document.querySelectorAll("pre.tail")) {
  fetch(pre.dataset.log).then(r => r.text()).then(t => { pre.textContent = t.trimEnd().split("\n").slice(-40).join("\n"); pre.scrollTop = pre.scrollHeight; });
}
// While it runs, the step table follows /steps.
if (!document.body.dataset.done) {
  const steps = document.getElementById("steps");
  const esc = s => s.replace(/[&<>"]/g, c => ({"&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;"})[c]);
  const poll = setInterval(() => fetch("/runs/" + RUN + "/steps").then(r => r.json()).then(list => {
    steps.innerHTML = "<tr><th>Step</th><th>Result</th><th>Details</th></tr>" + (list || []).map(s =>
      "<tr><td>" + (s.log ? '<a href="/runs/' + RUN + '/files/' + esc(s.log) + '">' + esc(s.name) + "</a>" : esc(s.name)) +
      '</td><td class="' + (s.passed ? "passed" : "failed") + '">' + (s.passed ? "pass" : "FAIL") +
      "</td><td>" + esc(s.details || "") + "</td></tr>").join("");
  }), 3000);
  es.addEventListener("done", () => clearInterval(poll));
}

