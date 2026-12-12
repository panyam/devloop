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
// Panes: the hash picks one. #summary, #output, or a step's name with an optional :L<n> line.
const panes = {summary: document.getElementById("pane-summary"), output: document.getElementById("pane-output"), step: document.getElementById("pane-step")};
const stepLog = document.getElementById("step-log"), logs = {};
const navLinks = () => [...document.querySelectorAll("#side a[data-pane]")];
// A running step's pane follows its log: lines arrive one event each and are added once per
// frame. The page stays at the bottom while it was there.
let following = null;
const unfollow = () => { if (following) following.close(); following = null; };
const atBottom = () => innerHeight + scrollY >= document.documentElement.scrollHeight - 8;
const follow = (name, url) => {
  const src = new EventSource(url), state = {};
  let lines = [], queued = false;
  following = src;
  stepLog.innerHTML = "";
  const flush = () => {
    queued = false;
    if (!lines.length || stepLog.dataset.step !== name) return;
    const bottom = atBottom();
    stepLog.insertAdjacentHTML("beforeend", logRows(lines.join("\n"), name, state));
    lines = [];
    if (bottom) scrollTo(0, document.documentElement.scrollHeight);
  };
  src.onmessage = e => { lines.push(e.data); if (!queued) { queued = true; requestAnimationFrame(flush); } };
  src.addEventListener("done", () => {
    src.close(); flush();
    if (following === src) following = null;
    delete logs[name];
    if (!state.n) stepLog.innerHTML = '<p class="note">The log is empty.</p>';
  });
};
const show = async hash => {
  unfollow();
  const [name, line] = decodeURIComponent(hash.replace(/^#/, "")).split(":L");
  const link = navLinks().find(a => a.dataset.pane === "step" ? a.dataset.step === name : a.dataset.pane === name);
  const pane = link ? link.dataset.pane : "summary";
  for (const [k, el] of Object.entries(panes)) el.hidden = k !== pane;
  for (const a of navLinks()) a.classList.toggle("on", a === link || (!link && a.dataset.pane === "summary"));
  if (pane === "output") log.scrollTop = log.scrollHeight;
  if (pane !== "step") return;
  document.getElementById("step-name").textContent = name;
  document.getElementById("step-details").textContent = link.dataset.details || "";
  const raw = document.getElementById("step-raw"), file = link.dataset.log;
  raw.hidden = !file;
  if (!file) {
    stepLog.innerHTML = '<p class="note">This step has no log. ci.sh writes one to <code>$LOCAL_CI_ARTIFACTS/' + h(name) + ".log</code>.</p>";
    return;
  }
  raw.href = "/runs/" + RUN + "/files/" + file;
  stepLog.dataset.step = name;
  if (link.classList.contains("running")) { follow(name, raw.href); return; }
  stepLog.innerHTML = '<p class="note">Loading…</p>';
  logs[name] = logs[name] || fetch(raw.href).then(r => r.ok ? r.text() : Promise.reject(r.statusText));
  try {
    const text = await logs[name];
    if (stepLog.dataset.step !== name) return;
    stepLog.innerHTML = text ? logRows(text, name) : '<p class="note">The log is empty.</p>';
  } catch (e) {
    stepLog.innerHTML = '<p class="note">Could not read ' + h(file) + ": " + h(String(e)) + "</p>";
    return;
  }
  if (line) {
    const row = document.getElementById(name + ":L" + line);
    if (row) { row.classList.add("hl"); row.scrollIntoView({block: "center"}); }
  } else if (link.classList.contains("failed") && stepLog.lastElementChild) {
    // A failure usually shows at the end, as the old page's last 40 lines did.
    stepLog.lastElementChild.scrollIntoView({block: "end"});
  }
};
addEventListener("hashchange", () => show(location.hash));
// With no hash, a failed run opens on its first failed step, and a running run on its running step.
const firstFailed = document.querySelector('#side a[data-pane="step"].failed');
const firstRunning = () => document.querySelector('#side a[data-pane="step"].running');
show(location.hash || (state.className === "failed" && firstFailed ? "#" + firstFailed.dataset.step :
  !document.body.dataset.done && firstRunning() ? "#" + firstRunning().dataset.step : "#summary"));
// The timeline: a finished run's ends at its finish, a running run's at now. A page opened
// while the run was queued has no start, so it starts at the first step's.
const timeline = document.getElementById("timeline"), body = document.body.dataset;
const drawTimeline = list => {
  const firsts = (list || []).filter(s => s.started).map(s => Date.parse(s.started));
  const start = +body.started || Math.min(...firsts), end = +body.finished || Date.now();
  timeline.innerHTML = timelineHTML(list, start, end);
  document.getElementById("timeline-wrap").hidden = !timeline.innerHTML;
};
if (body.done) fetch("/runs/" + RUN + "/steps").then(r => r.json()).then(drawTimeline);
// A step's time: ci.sh's own, else from its times, counting up while it runs.
const dur = s => s.duration || (s.started && (s.ended || s.running) ? fmtDur((s.ended ? Date.parse(s.ended) : Date.now()) - Date.parse(s.started)) : "");
const median = s => s.median_of ? fmtDur(s.median_ms) + " of " + s.median_of : "";
// While it runs, the step table follows /steps.
if (!document.body.dataset.done) {
  const steps = document.getElementById("steps");
  const esc = s => s.replace(/[&<>"]/g, c => ({"&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;"})[c]);
  const nav = document.getElementById("step-nav");
  const result = s => s.running ? "running" : s.passed ? "passed" : "failed";
  const tick = () => fetch("/runs/" + RUN + "/steps").then(r => r.json()).then(list => {
    list = list || [];
    drawTimeline(list);
    steps.innerHTML = "<tr><th>Step</th><th>Result</th><th>Details</th><th>Median</th><th>Log</th></tr>" + list.map(s =>
      '<tr><td><a href="#' + esc(s.name) + '">' + esc(s.name) + "</a>" +
      '</td><td class="' + result(s) + '">' + {running: "running", passed: "pass", failed: "FAIL"}[result(s)] +
      "</td><td>" + esc(s.details || "") + '</td><td class="median">' + median(s) + "</td><td>" +
      (s.log ? '<a href="/runs/' + RUN + '/files/' + esc(s.log) + '">' + esc(s.log) + "</a>" : "") + "</td></tr>").join("");
    const current = decodeURIComponent(location.hash.replace(/^#/, "")).split(":L")[0];
    nav.innerHTML = list.length ? list.map(s =>
      '<a href="#' + esc(s.name) + '" data-pane="step" data-step="' + esc(s.name) + '" data-log="' + esc(s.log || "") +
      '" data-details="' + esc(s.details || "") + '" class="' + result(s) + (s.name === current ? " on" : "") + '" title="' + esc(s.name) + '"><span class="mark">' +
      {running: "●", passed: "✓", failed: "✗"}[result(s)] + '</span><span class="nm">' + esc(s.name) + '</span><span class="dur"' + (s.median_of ? ' title="median ' + median(s) + ' runs"' : "") + ">" + esc(dur(s)) + "</span></a>").join("") : '<p class="none">No steps yet.</p>';
    // With no hash, the page shows whichever step is running, so it moves on when a step ends.
    const run = firstRunning();
    if (!location.hash && run && stepLog.dataset.step !== run.dataset.step) show("#" + run.dataset.step);
    else if (!location.hash && !panes.step.hidden) for (const a of nav.querySelectorAll("a")) a.classList.toggle("on", a.dataset.step === stepLog.dataset.step);
  });
  tick();
  const poll = setInterval(tick, 3000);
  es.addEventListener("done", () => clearInterval(poll));
}

