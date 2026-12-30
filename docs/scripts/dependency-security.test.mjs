import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { test } from "node:test";

const require = createRequire(import.meta.url);
const braces = require("braces");

test("deep brace and parenthesis patterns fail with bounded explicit errors", () => {
  for (const [open, close] of [
    ["{", "}"],
    ["(", ")"],
  ]) {
    const pattern = open.repeat(4000) + "a,b" + close.repeat(4000);
    for (const method of ["parse", "compile", "expand", "stringify"]) {
      assert.throws(() => braces[method](pattern), {
        name: "SyntaxError",
        message: /safe nesting depth/,
      });
    }
  }
});

test("direct AST walkers reject excessive depth independently of parse", () => {
  const ast = { type: "root", nodes: [] };
  let node = ast;
  for (let i = 0; i < 1000; i++) {
    const child = { type: "brace", nodes: [], parent: node };
    node.nodes.push(child);
    node = child;
  }
  for (const method of ["compile", "expand", "stringify"]) {
    assert.throws(() => braces[method](ast), {
      name: "SyntaxError",
      message: /safe nesting depth/,
    });
  }
});

test("normal nested patterns, ranges and filesystem glob consumers remain compatible", () => {
  assert.deepEqual(braces.expand("a/{b,{c,d}}/{1..2}"), [
    "a/b/1",
    "a/b/2",
    "a/c/1",
    "a/c/2",
    "a/d/1",
    "a/d/2",
  ]);
  assert.equal(braces.compile("a/{b,c}/d"), "a/(b|c)/d");
  assert.deepEqual(
    require("micromatch")(
      ["src/a.js", "src/b.ts", "other/c.js"],
      "src/*.{js,ts}",
    ),
    ["src/a.js", "src/b.ts"],
  );
});

for (const entry of ["deepmerge/dist/cjs.js", "deepmerge/dist/umd.js"]) {
  test(`${entry} preserves prototypes with attacker-controlled own keys`, () => {
    const merge = require(entry);
    const payload = JSON.parse(
      '{"__proto__":{"poisoned":true},"nested":{"safe":1}}',
    );
    for (const target of [{}, Object.create(null), payload]) {
      const result = merge(target, payload);
      assert.equal(Object.getPrototypeOf(result), Object.prototype);
      assert.equal(result.poisoned, undefined);
      assert.equal({}.poisoned, undefined);
      assert.deepEqual(result.nested, { safe: 1 });
    }
    const symbol = Symbol("field");
    assert.deepEqual(merge({ a: [1] }, { a: [2], [symbol]: 3 }), {
      a: [1, 2],
      [symbol]: 3,
    });
    assert.deepEqual(merge({ a: { b: 1 } }, { a: { c: 2 } }), {
      a: { b: 1, c: 2 },
    });
  });
}

// Backports retain the two legacy API/module layouts used by Cheerio and renderkid.
for (const [label, dom, parser] of [
  ["domutils 3 CJS", require("domutils"), require("htmlparser2")],
  ["domutils 3 ESM", await import("../node_modules/domutils/lib/esm/index.js"), require("htmlparser2")],
  ["domutils 2 CJS", require("../node_modules/renderkid/node_modules/domutils"), require("../node_modules/renderkid/node_modules/htmlparser2")],
]) {
  test(`${label}: deep traversal, text extraction and positions remain stack-safe`, () => {
    const document = parser.parseDocument("<div>".repeat(15000) + "<p>hello<br>world</p><p>last</p>" + "</div>".repeat(15000));
    const paragraphs = dom.findAll(node => node.name === "p", document.children);
    assert.equal(paragraphs.length, 2);
    assert.equal(dom.findOne(node => node.name === "p", document.children), paragraphs[0]);
    assert.ok(dom.existsOne(node => node.name === "br", document.children));
    assert.equal(dom.find(node => node.name === "p", document.children, true, 1)[0], paragraphs[0]);
    assert.equal(dom.getText(document.children), "hello\nworldlast");
    assert.equal(dom.textContent(document), "helloworldlast");
    assert.equal(dom.innerText(document), "helloworldlast");
    assert.equal(dom.compareDocumentPosition(paragraphs[0], paragraphs[1]), 2);
    assert.deepEqual(dom.removeSubsets([...paragraphs, document.children[0], paragraphs[0]]), [document.children[0]]);
  });
  test(`${label}: shared ancestry, stable order, and outer feed items`, () => {
    const doc = parser.parseDocument("<div>" + "<i>x</i>".repeat(2000) + "</div>");
    const nodes = doc.children[0].children;
    assert.deepEqual(dom.removeSubsets([...nodes, ...nodes]), nodes);
    assert.deepEqual(dom.uniqueSort([...nodes].reverse()), nodes);
    const xml = parser.parseDocument("<rss><channel><item><title>Outer</title><item><media:content url='x'/></item></item></channel></rss>", { xmlMode: true });
    const feed = dom.getFeed(xml.children);
    assert.equal(feed.items.length, 1);
    assert.equal(feed.items[0].media.length, 1);
    assert.equal(feed.items[0].title, "Outer");
  });
}
for (const [label, parse5] of [
  ["parse5 CJS", require("parse5")],
  ["parse5 ESM", await import("parse5")],
]) {
  test(`${label}: isolated low surrogates are not combined; valid pairs survive`, () => {
    const input = "<a\uDC00\uDC00\uD83D\uDE00\uDFFF>";
    const errors = [];
    const fragment = parse5.parseFragment(input, { onParseError: error => errors.push(error.code) });
    assert.equal(fragment.childNodes[0].tagName, "a\uDC00\uDC00\uD83D\uDE00\uDFFF");
    assert.equal(errors.filter(code => code === "surrogate-in-input-stream").length, 3);
  });
}
