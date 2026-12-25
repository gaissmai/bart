// Interactive versions of two figures of chapter 3, ART-Base-Index.md.
//
// A figure stands in the Markdown as usual, wrapped in
//
//	<div class="bart-demo" data-demo="index" data-octet="160" data-len="3" markdown>
//
// and is replaced here by a drawing of the same kind with two sliders. It
// starts with the values of the figure, so the text around it fits. Without
// JavaScript, and on GitHub, the figure stays.
(function () {
  "use strict";

  // the formula of the chapter, ART's baseIndex with a stride of 8
  const baseIndex = (octet, len) => (1 << len) | (octet >> (8 - len));

  const bin = (n, width) => n.toString(2).padStart(width, "0");
  const masked = (octet, len) => (octet >> (8 - len)) << (8 - len);

  // svg returns an element with attributes and, optionally, a text
  function svg(name, attrs, text) {
    const e = document.createElementNS("http://www.w3.org/2000/svg", name);
    for (const k in attrs) e.setAttribute(k, attrs[k]);
    if (text !== undefined) e.textContent = text;
    return e;
  }

  // drawIndex: the formula bit by bit, one row per step
  function drawIndex(g, octet, len) {
    const idx = baseIndex(octet, len);
    const bits = octet >> (8 - len);
    const x = (bit) => 130 + (8 - bit) * 34;

    for (let bit = 8; bit >= 0; bit--) {
      g.append(svg("text", { x: x(bit) + 15, y: 20, class: "small mid" }, bit));
    }

    // cls gives the class of the box for a bit, null for no box
    function row(y, name, value, cls, note) {
      g.append(svg("text", { x: 0, y: y + 22 }, name));
      for (let bit = 8; bit >= 0; bit--) {
        const c = cls(bit);
        if (c === null) continue;
        g.append(svg("rect", { x: x(bit), y: y, width: 30, height: 34, rx: 4, class: "box " + c }));
        g.append(svg("text", { x: x(bit) + 15, y: y + 22, class: "mono mid " + c }, (value >> bit) & 1));
      }
      g.append(svg("text", { x: 450, y: y + 22 }, note));
    }

    const b = len === 0 ? "" : bin(bits, len) + "₂ = ";
    row(30, `octet ${octet}`, octet, (bit) => (bit === 8 ? null : bit >= 8 - len ? "blue" : "gray"),
      `${["no bit", "the first bit"][len] || `the first ${len} bits`}: the prefix ${masked(octet, len)}/${len}`);
    row(90, "prefix bits", bits, (bit) => (bit < len ? "blue" : "gray"),
      `${octet} >> (8-${len}) = ${b}${bits}`);
    row(150, "1 << len", 1 << len, (bit) => (bit === len ? "yellow" : "gray"),
      `1 << ${len} = ${bin(1 << len, 1)}₂ = ${1 << len}`);
    row(210, "index", idx, (bit) => (bit === len ? "yellow" : bit < len ? "green" : "gray"),
      `${1 << len} | ${bits} = ${bin(idx, 1)}₂ = ${idx}`);
  }

  // drawHeap: the octet in binary, and below it the way from the root to the
  // index: each bit of the prefix is one step
  function drawHeap(g, octet, len) {
    const idx = baseIndex(octet, len);
    const y = (depth) => 114 + depth * 46;

    // the octet, centered above the root, with a mark behind the prefix
    g.append(svg("text", { x: 0, y: 46 }, `octet ${octet}`));
    for (let n = 0; n < 8; n++) {
      const cls = n < len ? "blue" : "gray";
      g.append(svg("rect", { x: 166 + n * 34, y: 24, width: 30, height: 34, rx: 4, class: "box " + cls }));
      g.append(svg("text", { x: 181 + n * 34, y: 46, class: "mono mid " + cls }, (octet >> (7 - n)) & 1));
    }
    const mark = 164 + len * 34;
    g.append(svg("line", { x1: mark, y1: 18, x2: mark, y2: 64, class: "edge way" }));
    g.append(svg("text", { x: mark, y: 13, class: "mid way" }, "/" + len));
    g.append(svg("text", { x: 460, y: 46 }, `${masked(octet, len)}/${len}` +
      (len === 0 ? ", no step" : ` = ${bin(octet >> (8 - len), len)}₂/${len}, ${len} ${len === 1 ? "step" : "steps"}`)));

    g.append(svg("text", { x: 640, y: 88, class: "small" }, "prefix"));
    g.append(svg("text", { x: 720, y: 88, class: "small" }, "index"));

    const nodes = svg("g", {}); // above the edges
    function node(cx, depth, i, cls) {
      nodes.append(svg("circle", { cx: cx, cy: y(depth), r: 15, class: "box " + cls }));
      nodes.append(svg("text", { x: cx, y: y(depth) + 4.5, class: "small mid " + cls }, i));
    }

    let cx = 300;
    for (let depth = 0; depth <= len; depth++) {
      const i = idx >> (len - depth);
      if (depth > 0) {
        const right = i & 1;
        const from = cx;
        cx += right ? 34 : -34;
        const other = 2 * from - cx;
        g.append(svg("line", { x1: from, y1: y(depth - 1), x2: other, y2: y(depth), class: "edge" }));
        g.append(svg("line", { x1: from, y1: y(depth - 1), x2: cx, y2: y(depth), class: "edge way" }));
        node(other, depth, i ^ 1, "gray dashed");
        nodes.append(svg("text", {
          x: (from + cx) / 2 + (right ? 9 : -9), y: y(depth) - 24, class: "mid way",
        }, right));
      }
      node(cx, depth, i, depth === len ? "green" : depth === 0 ? "yellow" : "blue");
      g.append(svg("text", { x: 640, y: y(depth) + 5, class: "mono" }, `${masked(octet, depth)}/${depth}`));
      g.append(svg("text", { x: 720, y: y(depth) + 5, class: "mono" }, `${i} = ${bin(i, 1)}₂`));
    }
    g.append(nodes);
  }

  const demos = {
    index: { width: 760, height: 254, draw: drawIndex },
    heap: { width: 860, height: 504, draw: drawHeap },
  };

  function slider(form, name, max, value) {
    const label = document.createElement("label");
    const input = document.createElement("input");
    const out = document.createElement("output");
    input.type = "range";
    input.min = 0;
    input.max = max;
    input.value = value;
    label.append(name + " ", input, out);
    form.append(label);
    return { input, out };
  }

  document.querySelectorAll(".bart-demo").forEach((div) => {
    const demo = demos[div.dataset.demo];
    if (!demo) return;

    const form = document.createElement("form");
    form.addEventListener("submit", (e) => e.preventDefault());
    const octet = slider(form, "octet", 255, div.dataset.octet);
    const len = slider(form, "length", 8, div.dataset.len);
    const pic = svg("svg", { viewBox: `0 0 ${demo.width} ${demo.height}`, role: "img" });
    pic.style.maxWidth = demo.width + "px";

    function update() {
      const o = Number(octet.input.value);
      const l = Number(len.input.value);
      octet.out.textContent = o;
      len.out.textContent = "/" + l;
      pic.replaceChildren();
      pic.setAttribute("aria-label", `The base index of ${masked(o, l)}/${l} is ${baseIndex(o, l)}`);
      demo.draw(pic, o, l);
    }
    form.addEventListener("input", update);
    update();

    // last, so that the figure stays if something fails above
    div.replaceChildren(form, pic);
  });
})();
