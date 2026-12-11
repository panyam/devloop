// logRows renders a log as HTML rows, one per line, numbered from 1. Each number links to
// #<anchor>:L<n> and each row has that id. SGR colour and weight codes become a-* classes,
// other escape sequences are dropped, and a carriage return keeps only what follows it, as a
// terminal would show a progress line. To render a log in chunks of whole lines, pass the same
// state object to each call: it carries the line count and the open colour to the next chunk.
function logRows(text, anchor, state = {}) {
  const esc = s => s.replace(/[&<>"]/g, c => ({"&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;"})[c]);
  const lines = text.replace(/\n$/, "").split("\n");
  state.n = state.n || 0;
  let style = state.style || {};
  const html = lines.map(line => {
    const n = ++state.n, id = anchor + ":L" + n;
    line = line.replace(/\r+$/, "");
    if (line.includes("\r")) line = line.slice(line.lastIndexOf("\r") + 1);
    let html = "", open = false;
    const span = () => {
      const cls = Object.values(style).filter(Boolean).join(" ");
      if (open) html += "</span>";
      open = !!cls;
      if (cls) html += '<span class="' + cls + '">';
    };
    span();
    const parts = line.split(/(\x1b\[[0-9;?]*[A-Za-z]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\))/);
    for (const p of parts) {
      const m = /^\x1b\[([0-9;]*)m$/.exec(p);
      if (m) {
        for (const c of (m[1] || "0").split(";").map(Number)) {
          if (c === 0) style = {};
          else if (c === 1) style.weight = "a-b";
          else if (c === 2) style.weight = "a-dim";
          else if (c === 22) style.weight = "";
          else if ((c >= 30 && c <= 37) || (c >= 90 && c <= 97)) style.fg = "a-fg" + (c % 10 + (c >= 90 ? 8 : 0));
          else if (c === 39) style.fg = "";
          else if ((c >= 40 && c <= 47) || (c >= 100 && c <= 107)) style.bg = "a-bg" + (c % 10 + (c >= 100 ? 8 : 0));
          else if (c === 49) style.bg = "";
        }
        span();
      } else if (!p.startsWith("\x1b")) {
        html += esc(p);
      }
    }
    if (open) html += "</span>";
    return '<div class="ln" id="' + esc(id) + '"><a href="#' + esc(id) + '">' + n + "</a><span>" + html + "</span></div>";
  }).join("");
  state.style = style;
  return html;
}
if (typeof module !== "undefined") module.exports = { logRows };
