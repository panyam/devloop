// timelineHTML draws the run's steps as a waterfall: one row per step that has a start time,
// with a bar from its start to its end, as a share of the run from start to end (both in ms).
// A running step's bar reaches end. It returns "" when no step has a start time.
function timelineHTML(steps, start, end) {
  const esc = s => s.replace(/[&<>"]/g, c => ({"&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;"})[c]);
  const timed = (steps || []).filter(s => s.started);
  if (!timed.length) return "";
  const total = Math.max(end - start, 1), pct = ms => +(ms / total * 100).toFixed(1);
  return timed.map(s => {
    const from = Date.parse(s.started), to = s.ended ? Date.parse(s.ended) : end;
    const cls = s.running ? "running" : s.passed ? "passed" : "failed";
    return '<div class="tl-row"><span class="tl-name">' + esc(s.name) + '</span><span class="tl-track"><span class="tl-bar ' + cls +
      '" style="left:' + pct(from - start) + "%;width:" + Math.max(pct(to - from), 0.3) + '%" title="' + esc(s.name) + ": " +
      fmtDur(from - start) + " to " + fmtDur(to - start) + '"></span></span><span class="tl-dur">' + fmtDur(to - from) + "</span></div>";
  }).join("");
}

// fmtDur writes ms as 42s or 2m30s, rounded down to the second.
function fmtDur(ms) {
  const s = Math.floor(ms / 1000);
  return s < 60 ? s + "s" : Math.floor(s / 60) + "m" + (s % 60) + "s";
}
if (typeof module !== "undefined") module.exports = { timelineHTML, fmtDur };
