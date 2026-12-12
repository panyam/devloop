const test = require("node:test");
const assert = require("node:assert");
const { timelineHTML, fmtDur } = require("./timeline.js");

const at = s => new Date(1e9 + s * 1000).toISOString();

test("a bar starts at the step's start and spans its time, out of the whole run", () => {
  const html = timelineHTML([
    {name: "lint", passed: true, started: at(0), ended: at(25)},
    {name: "test", passed: false, started: at(25), ended: at(100)},
  ], Date.parse(at(0)), Date.parse(at(100)));
  assert.match(html, /tl-name">lint<[^]*class="tl-bar passed" style="left:0%;width:25%"[^]*tl-dur">25s</);
  assert.match(html, /tl-name">test<[^]*class="tl-bar failed" style="left:25%;width:75%"[^]*tl-dur">1m15s</);
});

test("a running step's bar reaches now", () => {
  const html = timelineHTML([{name: "test", running: true, started: at(50)}], Date.parse(at(0)), Date.parse(at(200)));
  assert.match(html, /class="tl-bar running" style="left:25%;width:75%"[^]*tl-dur">2m30s</);
});

test("a run with no times draws nothing, and steps with none are left out", () => {
  assert.strictEqual(timelineHTML([{name: "a", passed: true}], 0, 1000), "");
  assert.doesNotMatch(timelineHTML([{name: "a", passed: true}, {name: "b", passed: true, started: at(0), ended: at(1)}], Date.parse(at(0)), Date.parse(at(1))), /tl-name">a</);
});

test("a step too short to see still gets a sliver, and names are escaped", () => {
  const html = timelineHTML([{name: "<x>", passed: true, started: at(0), ended: at(0)}], Date.parse(at(0)), Date.parse(at(1000)));
  assert.match(html, /width:0.3%/);
  assert.match(html, /&lt;x&gt;/);
});

test("fmtDur", () => {
  assert.deepStrictEqual([0, 499, 500, 1950, 59000, 59600, 3723000].map(fmtDur), ["0s", "0s", "1s", "2s", "59s", "1m0s", "62m3s"]);
});
