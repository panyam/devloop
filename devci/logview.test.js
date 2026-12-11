const test = require("node:test");
const assert = require("node:assert");
const { logRows } = require("./logview.js");

test("numbers lines from 1 and links each", () => {
  assert.strictEqual(logRows("a\nb\n", "make-test"),
    '<div class="ln" id="make-test:L1"><a href="#make-test:L1">1</a><span>a</span></div>' +
    '<div class="ln" id="make-test:L2"><a href="#make-test:L2">2</a><span>b</span></div>');
});

test("colours become classes and reset closes them", () => {
  assert.match(logRows("\x1b[31mFAIL\x1b[0m ok", "s"), /<span><span class="a-fg1">FAIL<\/span> ok<\/span>/);
  assert.match(logRows("\x1b[1;92mPASS\x1b[0m", "s"), /<span class="a-b a-fg10">PASS<\/span>/);
});

test("a colour carries to the next line until reset", () => {
  const html = logRows("\x1b[33mone\ntwo\x1b[0m\nthree", "s");
  assert.match(html, /L2[^]*<span class="a-fg3">two<\/span>/);
  assert.match(html, /L3[^]*<span>three<\/span>/);
});

test("escapes HTML and drops other escape sequences", () => {
  assert.match(logRows("<b>&\x1b[2K\x1b]0;title\x07x", "s"), /<span>&lt;b&gt;&amp;x<\/span>/);
});

test("a carriage return keeps what follows it", () => {
  assert.match(logRows("10%\r50%\r100%\r\n", "s"), /<span>100%<\/span>/);
});

test("escapes the anchor", () => {
  assert.match(logRows("x", 'a"b'), /id="a&quot;b:L1"/);
});

test("rendering in chunks with one state matches rendering at once", () => {
  const text = "one\n\x1b[33mtwo\nthree\x1b[0m\nfour\n";
  const state = {};
  const chunks = ["one\n\x1b[33mtwo\n", "three\x1b[0m\n", "four\n"].map(c => logRows(c, "s", state)).join("");
  assert.strictEqual(chunks, logRows(text, "s"));
});
