// The interactive figures of the guide. In the Markdown there is a
//
//	<div class="bart-demo" data-demo="index" data-octet="160" data-len="3" markdown>
//
// around a normal figure or a text. Its content is replaced here; without
// JavaScript, and on GitHub, it stays.
//
//   - index, heap: the base index, chapter 3, ART-Base-Index.md. They start
//     with the values of the figure they replace, so the text around fits.
//   - lookup: a lookup in the example trie, step by step, chapter 8,
//     A-Lookup-Step-by-Step.md.
//   - insert: a trie grows and shrinks, chapter 7, Path-Compression.md.
//   - txn: persistent updates and a transaction, chapter 10,
//     Persistence-and-Transactions.md.
//   - frozen: a lookup in the arrays of a frozen table, chapter 11,
//     Frozen-Tables.md.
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

  function picture(width, height) {
    const pic = svg("svg", { viewBox: `0 0 ${width} ${height}`, role: "img" });
    pic.style.maxWidth = width + "px";
    return pic;
  }

  // scroller lets a narrow screen scroll the picture, see extra.css. Safari
  // needs the tabindex to scroll with the keyboard; it is only set if there
  // is something to scroll, otherwise it would be a useless stop for Tab.
  function scroller(pic) {
    const div = document.createElement("div");
    div.className = "scroll";
    div.setAttribute("role", "group");
    div.setAttribute("aria-label", "figure");
    div.append(pic);
    new ResizeObserver(() => {
      if (div.scrollWidth > div.clientWidth) div.tabIndex = 0;
      else div.removeAttribute("tabindex");
    }).observe(div);
    return div;
  }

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

  // sliders builds a demo with a drawing for an octet and a prefix length
  function sliders(width, height, draw) {
    return (data) => {
      const form = document.createElement("form");
      form.addEventListener("submit", (e) => e.preventDefault());
      const octet = slider(form, "octet", 255, data.octet);
      const len = slider(form, "length", 8, data.len);
      const pic = picture(width, height);

      function update() {
        const o = Number(octet.input.value);
        const l = Number(len.input.value);
        octet.out.textContent = o;
        len.out.textContent = "/" + l;
        pic.replaceChildren();
        pic.setAttribute("aria-label", `The base index of ${masked(o, l)}/${l} is ${baseIndex(o, l)}`);
        draw(pic, o, l);
      }
      form.addEventListener("input", update);
      update();
      return [form, scroller(pic)];
    };
  }

  // The example trie of chapter 8, with the places of its parts in the
  // drawing. The prefixes are by base index, the slots by octet.
  const depth3 = {
    kind: "node", depth: 3, title: "depth 3, base 10.5.6.0/24", x: 280, y: 440, w: 285,
    prefixes: { 5: ["10.5.6.64/26", "dmz 1"], 6: ["10.5.6.128/26", "dmz 2"] },
    slots: {},
  };
  const depth2 = {
    kind: "node", depth: 2, title: "depth 2, base 10.1.0.0/16", x: 1, y: 330, w: 275,
    prefixes: { 1: ["10.1.0.0/16", "site A"], 129: ["10.1.2.0/23", "office"] },
    slots: { 7: { kind: "fringe", prefix: "10.1.7.0/24", value: "lab", x: 1, y: 470, w: 190 } },
  };
  const depth1 = {
    kind: "node", depth: 1, title: "depth 1, base 10.0.0.0/8", x: 180, y: 214, w: 480,
    prefixes: { 1: ["10.0.0.0/8", "core"] },
    slots: {
      1: depth2,
      5: { kind: "skip", prefix: "10.5.6.0/24", octets: [10, 5, 6], target: depth3, x: 310, y: 340, w: 190 },
      20: { kind: "leaf", prefix: "10.20.30.0/24", octets: [10, 20, 30], value: "branch", x: 620, y: 340, w: 200 },
    },
  };
  const root = {
    kind: "node", depth: 0, title: "root, depth 0", x: 300, y: 98, w: 240,
    prefixes: {}, slots: { 10: depth1 },
  };

  // match returns the index of the longest prefix of the node that covers
  // the octet, 0 if there is none: AndTop with the ancestors of the /7.
  function match(node, octet) {
    for (let i = baseIndex(octet, 7); i > 0; i >>= 1) {
      if (node.prefixes[i]) return i;
    }
    return 0;
  }

  // walk does the lookup of chapter 8 and returns its steps. A step has a
  // title and a text, the node n where the walk is, best, and what is visited
  // and found so far. "Here" in the texts is n.
  function walk(octets) {
    const steps = [];
    const path = []; // the parts of the trie visited so far
    const asked = []; // the nodes whose slot was read
    let n = root;
    let best = null; // {node, octet}

    const step = (title, text, more) =>
      steps.push({ title, text, n, best, path: [...path], asked: [...asked], ...more });

    const inside = (kid) => kid.octets.every((o, i) => o === octets[i]);

    // the last step: the longest match in a node
    function answer(title, node, octet) {
      const i = match(node, octet);
      const [prefix, value] = node.prefixes[i];
      step(title, `\`AndTop\` gives the index ${i}: ${prefix}, **${value}**. The box at the bottom right shows how.`,
        { n: node, found: [node, i], result: value, sum: { node, octet, i } });
    }

    path.push(n);
    for (;;) {
      const octet = octets[n.depth];
      const kid = n.slots[octet];
      asked.push(n);
      if (!kid) {
        step(`slot ${octet}, empty`, "The walk ends here.");
        break;
      }
      path.push(kid);
      if (kid.kind === "fringe") {
        step(`slot ${octet}, a fringe`, `It covers everything below the slot: **${kid.value}**. Nothing can be longer, done.`,
          { found: [kid], result: kid.value });
        return steps;
      }
      if (kid.kind === "leaf") {
        if (inside(kid)) {
          step(`slot ${octet}, a leaf`, `The address lies in ${kid.prefix}: **${kid.value}**. Nothing can be longer, done.`,
            { found: [kid], result: kid.value });
          return steps;
        }
        step(`slot ${octet}, a leaf`, `The address does not lie in ${kid.prefix}, and nothing else is below a leaf. The walk ends here.`);
        break;
      }

      if (kid.kind === "skip" && !inside(kid)) {
        step(`slot ${octet}, a skip edge`, `The address does not lie in ${kid.prefix}, and nothing else is below the skip edge. The walk ends here.`);
        break;
      }

      // leaving n downwards: does one of its prefixes cover the octet?
      let text = `No prefix here covers octet ${octet}.`;
      if (match(n, octet)) {
        best = { node: n, octet };
        text = `A prefix here covers octet ${octet}: remember this node as \`best\`.`;
      }
      if (kid.kind === "skip") {
        step(`slot ${octet}, a skip edge`, `The address lies in ${kid.prefix}. ${text} Jump to depth 3.`);
        n = kid.target;
      } else {
        step(`slot ${octet}, a node`, `${text} Go down.`);
        n = kid;
      }
      path.push(n);
    }

    const octet = octets[n.depth];
    if (match(n, octet)) {
      step("ask the last node first", `It is the deepest. A prefix here covers octet ${octet}, so the answer is in this node.`);
      answer("the longest match in this node", n, octet);
    } else if (best) {
      step("ask the last node first", `It is the deepest. No prefix here covers octet ${octet}, so the answer is in \`best\`.`);
      answer("the longest match in `best`", best.node, best.octet);
    } else {
      step("ask the last node first", `No prefix here covers octet ${octet}, and there is no \`best\`: **no match**.`,
        { result: "no match" });
    }
    return steps;
  }

  // drawSum: how AndTop finds the longest match, with the numbers
  function drawSum(g, { node, octet, i }) {
    const own = Object.keys(node.prefixes).map(Number);
    const ancestors = [];
    for (let a = baseIndex(octet, 7); a > 0; a >>= 1) ancestors.push(a);

    g.append(svg("rect", { x: 580, y: 414, width: 270, height: 174, rx: 4, class: "box gray" }));
    let y = 433;
    function row(name, numbers, rest) {
      g.append(svg("text", { x: 590, y: y, class: "small" }, name));
      const line = svg("text", { x: 590, y: y + 18, class: "mono" });
      numbers.forEach((n) => {
        const both = own.includes(n) && ancestors.includes(n);
        line.append(svg("tspan", both ? { class: "hit" } : {}, n), " ");
      });
      line.append(rest || "");
      g.append(line);
      y += 41;
    }
    row(`art.OctetToIdx(${octet})`, [ancestors[0]]);
    row("with its ancestors", ancestors);
    row("prefixes in the node", own);
    row("in both, the highest (AndTop)", [i], "= " + node.prefixes[i].join(" "));
  }

  // drawSlotContent draws a leaf, a fringe or a skip edge, 48 high
  function drawSlotContent(g, p, cls) {
    g.append(svg("rect", { x: p.x, y: p.y, width: p.w, height: 48, rx: 4, class: "box " + cls }));
    g.append(svg("text", { x: p.x + 8, y: p.y + 19, class: "small" }, p.kind === "skip" ? (p.fresh ? "new " : "") + "skip edge to depth " + p.target.depth : p.kind));
    g.append(svg("text", { x: p.x + 8, y: p.y + 38, class: "mono" }, p.prefix + (p.value ? " " + p.value : "")));
  }

  // drawNode draws a node with its two sparse arrays, prefixes and children:
  // only the entries in use. prefixCls and slotCls give their colors, below
  // is called for what is in a slot, with the point where its edge starts.
  function drawNode(g, p, cls, prefixCls, slotCls, below) {
    const idxs = Object.keys(p.prefixes).map(Number);
    const slotY = p.y + 26 + 18 * Math.max(1, idxs.length);
    const box = svg("rect", { x: p.x, y: p.y, width: p.w, height: slotY + 34 - p.y, rx: 4, class: "box " + cls });
    g.append(box, svg("text", { x: p.x + 8, y: p.y + 17, class: "small" }, p.title));

    const left = p.x + 80;
    g.append(svg("text", { x: p.x + 8, y: p.y + 36, class: "mono" }, "prefixes:"));
    if (idxs.length === 0) {
      g.append(svg("text", { x: left + 3, y: p.y + 36, class: "mono gray" }, "none"));
    }
    idxs.forEach((i, row) => {
      const y = p.y + 36 + 18 * row;
      const c = prefixCls(i);
      if (c !== "gray") g.append(svg("rect", { x: left, y: y - 14, width: p.w - 83, height: 18, rx: 3, class: "box " + c }));
      g.append(svg("text", { x: left + 3, y: y, class: "mono" + (c !== "gray" ? " " + c : "") }, `${i} = ${p.prefixes[i].join(" ")}`));
    });

    g.append(svg("text", { x: p.x + 8, y: slotY + 19, class: "mono" }, "children:"));
    const slots = Object.keys(p.slots).map(Number);
    if (slots.length === 0) {
      g.append(svg("text", { x: left + 3, y: slotY + 19, class: "mono gray" }, "none"));
      return;
    }
    const w = (p.w - 80) / slots.length;
    slots.forEach((o, i) => {
      const x = left + i * w;
      const c = slotCls(o);
      g.append(svg("rect", { x: x, y: slotY, width: w - 3, height: 28, rx: 3, class: "box " + c }));
      g.append(svg("text", { x: x + w / 2, y: slotY + 19, class: "mono mid " + (c !== "gray" ? c : "") }, o));
      below(p.slots[o], x + w / 2, slotY + 28);
    });
  }

  // drawTrie: the address, the state, and the trie with the way so far
  function drawTrie(g, octets, s) {
    const active = s.n.depth;
    const deepest = Math.max(...s.asked.map((node) => node.depth));
    const has = (part) => s.found && s.found[0] === part;
    const color = (part) => (has(part) && part.kind !== "node" ? "green" : part === s.n ? "yellow" : s.path.includes(part) ? "blue" : "gray");

    octets.forEach((o, i) => {
      const x = 300 + i * 62;
      const cls = i === active ? "yellow" : i < active ? "blue" : "gray";
      const skipped = i < deepest && !s.asked.some((node) => node.depth === i);
      g.append(svg("rect", { x: x, y: 8, width: 54, height: 34, rx: 4, class: "box " + cls + (skipped ? " dashed" : "") }));
      g.append(svg("text", { x: x + 27, y: 30, class: "mono mid " + cls }, o));
      g.append(svg("text", { x: x + 27, y: 58, class: "small mid" }, skipped ? "skipped" : "depth " + i));
    });
    g.append(svg("text", { x: 580, y: 20 }, "best: " + (s.best ? `depth ${s.best.node.depth}, octet ${s.best.octet}` : "none")));
    g.append(svg("text", { x: 580, y: 44, class: s.result ? "way" : "" }, "result: " + (s.result || "…")));

    const edges = svg("g", {});
    g.append(edges);
    function edge(x1, y1, kid) {
      const cls = s.path.includes(kid) ? "edge way" : "edge";
      edges.append(svg("line", { x1, y1, x2: kid.x + kid.w / 2, y2: kid.y, class: cls }));
    }

    function drawPart(p) {
      if (p.kind !== "node") {
        drawSlotContent(g, p, color(p));
        if (p.kind === "skip") {
          edge(p.x + p.w / 2, p.y + 48, p.target);
          drawPart(p.target);
        }
        return;
      }

      const chosen = (o) => s.asked.includes(p) && o === octets[p.depth];
      drawNode(g, p, color(p),
        (i) => (has(p) && s.found[1] === i ? "green" : "gray"),
        (o) => (chosen(o) ? (p === s.n ? "yellow" : "blue") : "gray"),
        (kid, x, y) => {
          edge(x, y, kid);
          drawPart(kid);
        });
      if (s.best && s.best.node === p) {
        g.append(svg("text", { x: p.x + p.w - 8, y: p.y + 17, class: "end way" }, "best"));
      }
    }
    if (s.sum) drawSum(g, s.sum);
    drawPart(root);
  }

  // html returns the nodes for a text with `code` and **bold**
  function html(text) {
    return text.split(/(`[^`]+`|\*\*[^*]+\*\*)/).map((part) => {
      const tag = part[0] === "`" ? "code" : part.startsWith("**") ? "strong" : null;
      if (!tag) return part;
      const e = document.createElement(tag);
      e.textContent = part.replace(/^[`*]+|[`*]+$/g, "");
      return e;
    });
  }

  // stepper builds a demo with a choice and the buttons Back and Next.
  // steps returns the steps for a choice, each with a title and a text, draw
  // draws one of them. With keep, a new choice stays at the same step. With
  // option there is a checkbox as well, its state is the second argument of
  // steps.
  function stepper(name, choices, height, keep, steps, draw, option) {
    const form = document.createElement("form");
    const label = document.createElement("label");
    const list = document.createElement("select");
    const back = document.createElement("button");
    const next = document.createElement("button");
    const note = document.createElement("div");
    const pic = picture(860, height);
    let all, pos = 0;

    for (const c of choices) list.append(new Option(c, c));
    label.append(name + " ", list);
    back.type = next.type = "button";
    back.textContent = "Back";
    note.className = "note";
    note.setAttribute("aria-live", "polite");
    form.append(label);
    const box = document.createElement("input");
    box.type = "checkbox";
    if (option) {
      const label = document.createElement("label");
      label.append(box, option);
      form.append(label);
    }
    form.append(back, next);

    function show() {
      const s = all[pos];
      back.setAttribute("aria-disabled", pos === 0); // disabled would lose the focus
      next.textContent = pos === all.length - 1 ? "Again" : "Next";
      const title = document.createElement("strong");
      const text = document.createElement("p");
      title.append(`Step ${pos + 1} of ${all.length}: `, ...html(s.title));
      text.append(...html(s.text));
      note.replaceChildren(title, text);
      pic.replaceChildren();
      pic.setAttribute("aria-label", `${name} ${list.value}, step ${pos + 1} of ${all.length}`);
      draw(pic, list.value, s);
    }
    function choose() {
      all = steps(list.value, box.checked);
      pos = keep ? Math.min(pos, all.length - 1) : 0;
      show();
    }

    list.addEventListener("change", choose);
    box.addEventListener("change", choose);
    back.addEventListener("click", () => {
      if (pos === 0) return;
      pos--;
      show();
    });
    next.addEventListener("click", () => {
      pos = (pos + 1) % all.length;
      show();
    });
    choose();
    return [form, note, scroller(pic)];
  }

  // lookup builds the demo of chapter 8, with the addresses in data-ips
  function lookup(data) {
    const octets = (ip) => ip.split(".").map(Number);
    return stepper("address", data.ips.split(" "), 590, false,
      (ip) => walk(octets(ip)), (g, ip, s) => drawTrie(g, octets(ip), s));
  }

  // The prefixes of the demo in chapter 7, in the order of the inserts, with
  // what happens on insert and on delete.
  const inserts = [
    ["10.1.7.9/32",
      "Slot 10 of the root is empty: the prefix is stored right there, as a **leaf**. No nodes for the octets below.",
      "The leaf is gone. Only the root may be left without an entry."],
    ["10.1.7.10/32",
      "Slot 10 holds a leaf. The two prefixes share 10.1.7 and part at depth 3: one new node there, and a **skip edge** to it. At this depth both are fringes.",
      "The node at depth 3 has only one fringe left and is removed, with the skip edge to it. The fringe becomes a **leaf** in slot 10 of the root."],
    ["10.5.4.0/22",
      "The prefix leaves the path of the skip edge at depth 1: a new node there. The **old skip edge** moves into its slot 1, unchanged, the new prefix is a leaf in slot 5.",
      "The node at depth 1 has only the skip edge left and is removed. The **skip edge** moves up into slot 10 of the root, unchanged."],
    ["10.0.0.0/8",
      "The prefix ends where the node at depth 1 begins: it goes into the **prefix table** of this node, with the index 1. Without the node it would be a fringe in the root.",
      "The node at depth 1 still has two entries. Nothing else changes."],
    ["10.1.3.0/24",
      "The prefix leaves the path of the skip edge at depth 2, directly above its target: a new node there, and nothing is left to skip. The **skip edge is gone**.",
      "The node at depth 2 has only the node below it left and is removed. A **skip edge** takes its place."],
    ["10.5.6.0/24",
      "Slot 5 holds the leaf 10.5.4.0/22, and the new prefix lies inside it: a new node at depth 2. The old leaf goes into its **prefix table**, the new prefix is a fringe.",
      "The node at depth 2 has only the prefix 10.5.4.0/22 left and is removed. The prefix becomes a **leaf** in slot 5 of the node at depth 1."],
  ];

  // Where the parts are drawn: the center for a depth, the row, and a prefix.
  // A leaf, a fringe or a skip edge is one row below its node.
  const centers = {
    "0 0.0.0.0/0": 390, "1 10.0.0.0/8": 430, "2 10.1.0.0/16": 230, "2 10.5.0.0/16": 700, "3 10.1.7.0/24": 335,
    "1 10.1.7.9/32": 430, "4 10.1.7.9/32": 240, "4 10.1.7.10/32": 430, "2 10.5.4.0/22": 700, "3 10.1.3.0/24": 90,
    "3 10.5.6.0/24": 740, "1 10.1.7.0/24": 430, "2 10.1.7.0/24": 335,
  };
  function place(part, row, prefix, w) {
    return Object.assign(part, { x: centers[`${row} ${prefix}`] - w / 2, y: 40 + row * 114, w });
  }

  // build returns the node at a depth for some prefixes below the same slot.
  // The trie depends only on the prefixes, not on the order of the inserts.
  function build(prefixes, depth) {
    const octets = (p) => p.split("/")[0].split(".").map(Number);
    const bits = (p) => Number(p.split("/")[1]);
    const base = octets(prefixes[0] || "0.0.0.0/0").map((o, i) => (i < depth ? o : 0)).join(".") + "/" + 8 * depth;
    const title = depth === 0 ? "root, depth 0" : `depth ${depth}, base ${base}`;
    const node = place({ kind: "node", depth, base, title, prefixes: {}, slots: {} }, depth, base, 290);

    const below = {};
    for (const p of prefixes) {
      const octet = octets(p)[depth];
      const len = bits(p) - 8 * depth;
      if (len < 8) node.prefixes[baseIndex(octet, len)] = [p];
      else (below[octet] ||= []).push(p);
    }
    for (const octet in below) {
      const group = below[octet];
      if (group.length === 1) {
        const kind = bits(group[0]) === 8 * (depth + 1) ? "fringe" : "leaf";
        node.slots[octet] = place({ kind, prefix: group[0] }, depth + 1, group[0], 160);
        continue;
      }
      // the first depth where they part or where one of them ends
      let d = depth + 1;
      const parted = () => new Set(group.map((p) => (bits(p) < 8 * (d + 1) ? p : octets(p)[d]))).size > 1;
      while (!parted()) d++;
      const kid = build(group, d);
      node.slots[octet] = d === depth + 1 ? kid :
        place({ kind: "skip", prefix: kid.base, target: kid }, depth + 1, kid.base, 180);
    }
    return node;
  }

  // parts lists the parts of a trie by name, with the place where each hangs
  function parts(node) {
    const found = {};
    const add = (name, where) => (found[name] = where);
    (function visit(n) {
      for (const i in n.prefixes) add(n.prefixes[i][0], "prefix of " + n.base);
      for (const o in n.slots) {
        const kid = n.slots[o];
        const where = "slot of " + n.base;
        if (kid.kind === "node") add("node " + kid.base, where);
        else if (kid.kind === "skip") {
          add("skip " + kid.prefix, where);
          add("node " + kid.prefix, "skip edge");
        } else add(kid.prefix, kid.kind + " of " + n.base);
        if (kid.slots || kid.target) visit(kid.target || kid);
      }
    })(node);
    return found;
  }

  // legend explains the colors, each with a text and its width
  function legend(g, colors) {
    let x = 1;
    for (const [cls, text, w] of colors) {
      g.append(svg("rect", { x: x, y: 5, width: 14, height: 14, rx: 3, class: "box " + cls }));
      g.append(svg("text", { x: x + 21, y: 16, class: "small" }, text));
      x += w;
    }
  }

  // drawGrowth draws the trie of now, colored by what is different in was
  function drawGrowth(g, was, now) {
    const old = parts(was);
    const cur = parts(now);
    const color = (name) => {
      if (!(name in cur) || old[name] === cur[name]) return "gray";
      if (name in old) return "blue";
      return /^\d/.test(name) ? "green" : "yellow";
    };
    const nameOf = (p) => (p.kind === "node" ? "node " + p.base : p.kind === "skip" ? "skip " + p.prefix : p.prefix);

    legend(g, [["green", "the new prefix", 125], ["yellow", "a new node or skip edge", 185], ["blue", "moved", 0]]);
    const names = Object.keys(cur);
    const count = (test) => names.filter(test).length;
    const [nodes, skips] = [1 + count((n) => n.startsWith("node ")), count((n) => n.startsWith("skip "))];
    const [leaves, fringes] = ["leaf", "fringe"].map((kind) => count((n) => cur[n].startsWith(kind)));
    g.append(svg("text", { x: 859, y: 16, class: "mono end" },
      `prefixes ${count((n) => /^\d/.test(n))} · nodes ${nodes} · skips ${skips} · leaves ${leaves} · fringes ${fringes}`));

    const edges = svg("g", {});
    g.append(edges);
    const edge = (x1, y1, kid, cls) =>
      edges.append(svg("line", { x1, y1, x2: kid.x + kid.w / 2, y2: kid.y, class: cls === "gray" ? "edge" : "edge " + cls }));

    (function draw(p) {
      if (p.kind !== "node") {
        drawSlotContent(g, p, color(nameOf(p)));
        if (p.kind === "skip") {
          edge(p.x + p.w / 2, p.y + 48, p.target, color(nameOf(p)));
          draw(p.target);
        }
        return;
      }
      drawNode(g, p, color(nameOf(p)),
        (i) => color(p.prefixes[i][0]),
        (o) => color(nameOf(p.slots[o])),
        (kid, x, y) => {
          edge(x, y, kid, color(nameOf(kid)));
          draw(kid);
        });
    })(now);
  }

  // insert builds the demo of chapter 7: a trie grows and shrinks
  function insert() {
    const form = document.createElement("form");
    const del = document.createElement("button");
    const ins = document.createElement("button");
    const note = document.createElement("div");
    const pic = picture(860, 546);
    const trie = (n) => build(inserts.slice(0, n).map(([p]) => p), 0);

    form.className = "wide";
    del.type = ins.type = "button";
    note.className = "note";
    note.setAttribute("aria-live", "polite");
    form.append(del, ins);

    let pos = 0; // the number of prefixes in the trie
    function show(was, title, text) {
      del.setAttribute("aria-disabled", pos === 0); // disabled would lose the focus
      del.textContent = pos === 0 ? "Delete" : "Delete " + inserts[pos - 1][0];
      ins.textContent = pos === inserts.length ? "Start again" : "Insert " + inserts[pos][0];
      const strong = document.createElement("strong");
      const p = document.createElement("p");
      strong.append(title);
      p.append(...html(text));
      note.replaceChildren(strong, p);
      pic.replaceChildren();
      pic.setAttribute("aria-label", `The trie with ${pos} of ${inserts.length} prefixes`);
      drawGrowth(pic, trie(was), trie(pos));
    }
    const start = () => show(pos = 0, "An empty table", "Only the root, without an entry.");

    del.addEventListener("click", () => {
      if (pos === 0) return;
      pos--;
      show(pos + 1, "Delete " + inserts[pos][0], inserts[pos][2]);
    });
    ins.addEventListener("click", () => {
      if (pos === inserts.length) return start();
      pos++;
      show(pos - 1, "Insert " + inserts[pos - 1][0], inserts[pos - 1][1]);
    });
    start();
    return [form, note, scroller(pic)];
  }

  // The demo of chapter 10: four updates of the example trie of chapter 8, as
  // persistent updates and as one transaction. copies are the depths of the
  // nodes that are copied, inPlace of those changed without a copy; taken
  // from BART, by comparing the pointers before and after each update.
  const persistent = "persistent updates";
  const transaction = "one transaction";
  const updates = [
    {
      title: "Insert 10.1.9.0/24, guest",
      change: (t) => (t.nodes[2].slots[9] = { kind: "fringe", prefix: "guest" }),
      green: "guest",
      [persistent]: { copies: [0, 1, 2], text: "The path is copied: the root and the nodes at depth 1 and 2. The node at depth 3 is shared with version 1. The copies are **version 2**." },
      [transaction]: { copies: [0, 1, 2], text: "The path is copied, the same three nodes as with a persistent update. But the copies **belong to the transaction**, nobody else sees them." },
    },
    {
      title: "Insert 10.1.8.0/24, voice",
      change: (t) => (t.nodes[2].slots[8] = { kind: "fringe", prefix: "voice" }),
      green: "voice",
      [persistent]: { copies: [0, 1, 2], text: "The same path is copied **again**: a reader may still use version 2. The new copies are **version 3**." },
      [transaction]: { copies: [], inPlace: [2], text: "All nodes on the path already belong to the transaction. The node at depth 2 is changed **in place**, nothing is copied." },
    },
    {
      title: "Insert 10.5.6.192/26, dmz 3",
      change: (t) => (t.nodes[3].prefixes[7] = ["10.5.6.192/26", "dmz 3"]),
      green: 7,
      [persistent]: { copies: [0, 1, 3], text: "Now the path leads to depth 3, through a new skip edge to the copy. The root and the node at depth 1 are copied **for the third time**: version 4." },
      [transaction]: { copies: [3], inPlace: [1], text: "Only the node at depth 3 is still the one of version 1: **one copy**. The node at depth 1 is changed in place, its slot 5 gets a new skip edge to the copy." },
    },
    {
      title: "Delete 10.1.7.0/24, lab",
      change: (t) => delete t.nodes[2].slots[7],
      [persistent]: { copies: [0, 1, 2], text: "Three copies again. **Version 5** has all four updates, for 12 copied nodes. The versions in between may never have had a reader." },
      [transaction]: { copies: [], inPlace: [2], text: "Changed **in place** again, nothing is copied." },
    },
  ];

  // versions returns the steps for one of the two ways
  function versions(way) {
    const step = (n, title, text, version) => ({ n, title, text, version });
    const steps = [step(0, "version 1", way === persistent ?
      "The example trie of chapter 8, readers use it. Four updates follow, each one makes a new version." :
      "The example trie of chapter 8, readers use it. Four updates follow, collected for one new version.", 1)];
    updates.forEach((u, i) => steps.push(step(i + 1, u.title, u[way].text, way === persistent ? i + 2 : 1)));
    if (way === transaction) {
      steps.push(step(4, "Commit", "Now readers can get **version 2**, with all four updates: 4 copied nodes instead of 12. Nobody saw a half-done batch.", 2));
      steps[5].done = true;
    }
    return steps;
  }

  // drawVersions draws the trie after n updates, and behind each node its
  // older versions
  function drawVersions(g, way, { n, version, done }) {
    const trie = structuredClone(root);
    const one = trie.slots[10];
    const nodes = [trie, one, one.slots[1], one.slots[5].target];
    nodes[2].slots[7] = { kind: "fringe", prefix: "lab" };
    updates.slice(0, n).forEach((u) => u.change({ nodes }));
    Object.values(nodes[2].slots).forEach((kid, i) => Object.assign(kid, { x: 1 + i * 92, y: 470, w: 86 }));

    const now = n > 0 && !done ? updates[n - 1] : null;
    const copied = now ? now[way].copies : [];
    const color = (p) => (copied.includes(p.depth) ? "yellow" : now && (now[way].inPlace || []).includes(p.depth) ? "blue" : "gray");

    legend(g, [["yellow", "a node copied now", 145], ["blue", "a node changed in place", 175], ["green", "the new prefix", 0]]);
    g.append(svg("rect", { x: 1, y: 30, width: 14, height: 14, rx: 3, class: "box old" }));
    g.append(svg("text", { x: 22, y: 41, class: "small" }, "behind a node: its older versions"));
    g.append(svg("text", { x: 1, y: 72 }, "readers see: "));
    g.append(svg("text", { x: 86, y: 72, class: "way" }, "version " + version));

    // the copies per update, for both ways
    const cols = [[persistent, "persistent", 745], [transaction, "transaction", 850]];
    g.append(svg("text", { x: 590, y: 16, class: "small" }, "copied nodes"));
    for (const [w, name, x] of cols) {
      g.append(svg("text", { x, y: 16, class: "end" + (w === way ? " way" : " small") }, name));
    }
    updates.slice(0, n).forEach((u, i) => {
      g.append(svg("text", { x: 590, y: 38 + i * 20, class: "small" }, "update " + (i + 1)));
      for (const [w, , x] of cols) g.append(svg("text", { x, y: 38 + i * 20, class: "mono end" }, u[w].copies.length));
    });
    g.append(svg("line", { x1: 590, y1: 105, x2: 850, y2: 105, class: "rule" }));
    g.append(svg("text", { x: 590, y: 123, class: "small" }, "together"));
    for (const [w, , x] of cols) {
      const sum = updates.slice(0, n).reduce((all, u) => all + u[w].copies.length, 0);
      g.append(svg("text", { x, y: 123, class: "mono end" + (w === way ? " way" : "") }, sum));
    }

    const behind = svg("g", {});
    const edges = svg("g", {});
    g.append(behind, edges);
    const edge = (x1, y1, kid, cls) =>
      edges.append(svg("line", { x1, y1, x2: kid.x + kid.w / 2, y2: kid.y, class: cls === "gray" ? "edge" : "edge " + cls }));

    // a node has no prefix, a delete no green
    const slotColor = (kid) => (now && kid.prefix && now.green === kid.prefix ? "green" : "gray");
    // the way to the copies
    const wayColor = (kid) => {
      const target = kid.kind === "skip" ? kid.target : kid;
      return copied.includes(target.depth) ? "yellow" : slotColor(kid);
    };

    (function draw(p) {
      if (p.kind !== "node") {
        // only nodes are yellow: a skip edge to a copy is new, but no node
        if (p.kind === "skip") p.fresh = copied.includes(3);
        drawSlotContent(g, p, slotColor(p));
        if (p.kind === "skip") {
          edge(p.x + p.w / 2, p.y + 48, p.target, wayColor(p));
          draw(p.target);
        }
        return;
      }
      const older = updates.slice(0, n).filter((u) => u[way].copies.includes(p.depth)).length;
      const height = 60 + 18 * Math.max(1, Object.keys(p.prefixes).length);
      for (let i = older; i > 0; i--) {
        behind.append(svg("rect", { x: p.x + 5 * i, y: p.y - 5 * i, width: p.w, height, rx: 4, class: "box old" }));
      }
      drawNode(g, p, color(p),
        (i) => (p.depth === 3 && now && now.green === i ? "green" : "gray"),
        (o) => slotColor(p.slots[o]),
        (kid, x, y) => {
          edge(x, y, kid, wayColor(kid));
          draw(kid);
        });
    })(trie);
  }

  // txn builds the demo of chapter 10
  function txn() {
    return stepper("four updates as", [persistent, transaction], 560, true, versions, drawVersions);
  }

  // The arrays of the example table, frozen, as in the dump of chapter 11.
  // The kinds of a slot entry are node, skip, leaf and fringe with an index;
  // above and fallback are an index into values, null for none.
  const frozen = {
    nodes: [
      { depth: 0, slots: [10], slotIdx: [0, 1, 1, 1], prefixes: [], pfxIdx: [0, 0, 0, 0], above: null },
      { depth: 1, slots: [1, 5, 20], slotIdx: [1, 4, 4, 4], prefixes: [1], pfxIdx: [0, 1, 1, 1], above: null },
      { depth: 2, slots: [7], slotIdx: [4, 5, 5, 5], prefixes: [1, 129], pfxIdx: [1, 2, 2, 3], above: 0 },
      { depth: 3, slots: [], slotIdx: [5, 5, 5, 5], prefixes: [5, 6], pfxIdx: [4, 6, 6, 6], above: 0 },
    ],
    entries: [["node", 1], ["node", 2], ["skip", 0], ["leaf", 0], ["fringe", 3]],
    values: ["core", "site A", "office", "lab", "dmz 1", "dmz 2"],
    leaves: [{ prefix: "10.20.30.0/24", octets: [10, 20, 30], value: "branch" }],
    skips: [{ prefix: "10.5.6.0/24", octets: [10, 5, 6], node: 3 }],
    // the runs of equal neighbors in dir and fallback: the last key, what
    // the entry is, and the fallback
    dir: [
      ["9.255", "miss", 0, null], ["10.0", "value", 0, null], ["10.1", "node", 2, 0], ["10.4", "value", 0, null],
      ["10.5", "skip", 0, 0], ["10.19", "value", 0, null], ["10.20", "leaf", 0, 0], ["10.255", "value", 0, null],
      ["255.255", "miss", 0, null],
    ],
  };
  const letter = { node: "n#", skip: "s#", leaf: "l#", fringe: "v#", value: "v#" };
  const nameOfEntry = ([kind, i]) => (kind === "miss" ? "miss" : `${kind} ${letter[kind]}${i}`);

  // rankOf is the index of a bit in a sparse array of a node: the index of its
  // word plus the number of bits below it in this word
  function rankOf(bits, idx, bit) {
    const word = bit >> 6;
    const below = bits.filter((b) => b >> 6 === word && b < bit).length;
    return { word, below, at: idx[word] + below };
  }

  // walkFrozen does Frozen.Lookup and returns its steps. A step has the parts
  // it reads, by name: n#0, e#0, v#0, l#0, s#0, d#0 for a run in dir, f#0 in
  // fallback; the fields of the node it uses; the arrows between parts; and
  // the octets it uses, from one to before another.
  function walkFrozen(ip, direct) {
    const octets = ip.split(".").map(Number);
    const steps = [];
    const seen = [];
    let n = 0;
    let d = 0;

    function step(title, text, reads, more) {
      steps.push({ title, text, reads, seen: [...seen], octets, direct, used: [d, d + 1], fields: [], arrows: [], ...more });
      seen.push(...reads);
    }
    const inside = (part) => part.octets.every((o, i) => o === octets[i]);
    const value = (v) => `**${frozen.values[v]}**`;

    if (direct) {
      const key = octets[0] * 256 + octets[1];
      const last = ([end]) => end.split(".").reduce((all, o) => all * 256 + Number(o), 0);
      const run = frozen.dir.findIndex((e) => key <= last(e));
      const [, kind, i, fallback] = frozen.dir[run];
      const from = "d#" + run;
      const to = letter[kind] + i;
      const title = `\`dir[${octets[0]}.${octets[1]}]\`, `;
      const both = { used: [0, 2], arrows: [[from, to]] };
      const checked = (part) => ({ ...both, used: [0, part.octets.length] });
      const orElse = (part) => {
        step(title + "a " + (kind === "skip" ? "skip edge" : kind), `The address does not lie in ${part.prefix}.`, [from, to], checked(part));
        step(`\`fallback[${octets[0]}.${octets[1]}]\``, `The longest match in the root and at depth 1, for the same key: \`v#${fallback}\`, ${value(fallback)}. No node is read.`,
          ["f#" + run, "v#" + fallback], { used: [0, 2], arrows: [["f#" + run, "v#" + fallback]], result: frozen.values[fallback] });
        return steps;
      };

      if (kind === "miss") {
        step(title + "a miss", "**No match**, after one access.", [from], { used: [0, 2], result: "no match" });
        return steps;
      }
      if (kind === "value") {
        step(title + "a value", `The first two octets already decide: \`v#${i}\`, ${value(i)}. No node is read.`, [from, to], { ...both, result: frozen.values[i] });
        return steps;
      }
      if (kind === "leaf") {
        const leaf = frozen.leaves[i];
        if (!inside(leaf)) return orElse(leaf);
        step(title + "a leaf", `The address lies in ${leaf.prefix}: **${leaf.value}**. No node is read.`, [from, to], { ...checked(leaf), result: leaf.value });
        return steps;
      }
      if (kind === "skip") {
        const skip = frozen.skips[i];
        if (!inside(skip)) return orElse(skip);
        n = skip.node;
        step(title + "a skip edge", `The address lies in ${skip.prefix}: start at its target, \`n#${n}\` at depth ${skip.octets.length}. The root and the node at depth 1 are not read.`,
          [from, to], { ...checked(skip), arrows: [[from, to], [to, "n#" + n]] });
        d = skip.octets.length;
      } else {
        n = i;
        step(title + "a node", `Start at \`n#${n}\`, depth 2. The root and the node at depth 1 are not read.`, [from], both);
        d = 2;
      }
    }

    for (;;) {
      const node = frozen.nodes[n];
      const here = "n#" + n;
      const octet = octets[d];
      const title = `\`${here}\`, slot ${octet}, `;
      if (!node.slots.includes(octet)) {
        step(title + "empty", `The bit ${octet} in \`slots\` is not set. The descent ends in this node.`, [here], { fields: ["slots"] });
        break;
      }
      const { word, below, at } = rankOf(node.slots, node.slotIdx, octet);
      const [kind, i] = frozen.entries[at];
      const find = `\`slotIdx[${word}]\` = ${node.slotIdx[word]}, plus ${below} ${below === 1 ? "bit" : "bits"} below ${octet}: \`e#${at}\`, the ${kind === "skip" ? "skip edge" : kind} \`${letter[kind]}${i}\`. `;
      const entry = "e#" + at;
      const to = letter[kind] + i;
      const more = { fields: ["slots", "slotIdx"], arrows: [[here, entry], [entry, to]] };
      if (kind === "node") {
        step(title + "a node", find + "One level deeper.", [here, entry], more);
        n = i;
        d++;
      } else if (kind === "fringe") {
        step(title + "a fringe", find + `No longer prefix can match: ${value(i)}.`, [here, entry, to], { ...more, result: frozen.values[i] });
        return steps;
      } else if (kind === "leaf") {
        const leaf = frozen.leaves[i];
        more.used = [0, leaf.octets.length];
        if (inside(leaf)) {
          step(title + "a leaf", find + `The address lies in ${leaf.prefix}: **${leaf.value}**.`, [here, entry, to], { ...more, result: leaf.value });
          return steps;
        }
        step(title + "a leaf", find + `The address does not lie in ${leaf.prefix}. The descent ends in this node.`, [here, entry, to], more);
        break;
      } else {
        const skip = frozen.skips[i];
        more.used = [0, skip.octets.length];
        if (!inside(skip)) {
          step(title + "a skip edge", find + `The address does not lie in ${skip.prefix}. The descent ends in this node.`, [here, entry, to], more);
          break;
        }
        step(title + "a skip edge", find + `The address lies in ${skip.prefix}: go on at its target.`, [here, entry, to],
          { ...more, arrows: [...more.arrows, [to, "n#" + skip.node]] });
        n = skip.node;
        d = skip.octets.length;
      }
    }

    // the descent has ended in n
    const node = frozen.nodes[n];
    const here = "n#" + n;
    const octet = octets[d];
    if (node.prefixes.length > 0) {
      const own = {};
      for (const i of node.prefixes) own[i] = true;
      const top = match({ prefixes: own }, octet);
      if (top) {
        const { word, below, at } = rankOf(node.prefixes, node.pfxIdx, top);
        step(`the prefixes of \`${here}\``, `\`AndTop\` gives the index ${top} for octet ${octet}. \`pfxIdx[${word}]\` = ${node.pfxIdx[word]}, plus ${below} ${below === 1 ? "bit" : "bits"} below ${top}: \`v#${at}\`, ${value(at)}.`,
          [here, "v#" + at], { fields: ["npfx", "prefixes", "pfxIdx"], arrows: [[here, "v#" + at]], result: frozen.values[at] });
        return steps;
      }
      step(`the prefixes of \`${here}\``, `None of them covers octet ${octet}. The answer is above this node.`, [here], { fields: ["npfx", "prefixes"] });
    }
    if (node.above === null) {
      step(`the match above \`${here}\``, "There is none: **no match**.", [here], { fields: ["npfx", "above"], result: "no match" });
    } else {
      step(`the match above \`${here}\``, `It is stored in the node: \`v#${node.above}\`, ${value(node.above)}. No other node is read again.`,
        [here, "v#" + node.above], { fields: ["above"], arrows: [[here, "v#" + node.above]], result: frozen.values[node.above] });
    }
    return steps;
  }

  // drawArrays draws the address and the arrays, with what a step reads
  function drawArrays(g, ip, s) {
    const color = (name) => {
      const kind = s.reads.includes(name) ? "yellow" : s.seen.includes(name) ? "blue" : "gray";
      return s.result && s.reads[s.reads.length - 1] === name && /^[vl]/.test(name) ? "green" : kind;
    };

    s.octets.forEach((o, i) => {
      const cls = i < s.used[0] ? "blue" : i < s.used[1] ? "yellow" : "gray";
      g.append(svg("rect", { x: 80 + i * 62, y: 8, width: 54, height: 34, rx: 4, class: "box " + cls }));
      g.append(svg("text", { x: 107 + i * 62, y: 30, class: "mono mid " + cls }, o));
    });
    g.append(svg("text", { x: 350, y: 30, class: s.result ? "way" : "" }, "result: " + (s.result || "…")));
    let x = 560;
    for (const [cls, text, w] of [["yellow", "read now", 95], ["blue", "read before", 105], ["green", "the result", 0]]) {
      g.append(svg("rect", { x, y: 18, width: 14, height: 14, rx: 3, class: "box " + cls }));
      g.append(svg("text", { x: x + 21, y: 29, class: "small" }, text));
      x += w;
    }

    const arrows = svg("g", {}); // behind the parts
    g.append(arrows);
    const at = {}; // the parts by name

    // cell draws a part with its name above
    function cell(name, x, y, w, text, label, h) {
      const cls = color(name);
      at[name] = { x, y, w, h: h || 28 };
      g.append(svg("rect", { x, y, width: w, height: h || 28, rx: 3, class: "box " + cls }));
      if (text !== undefined) g.append(svg("text", { x: x + w / 2, y: y + 19, class: "mono mid" }, text));
      if (label) g.append(svg("text", { x: x + w / 2, y: y - 5, class: "small mid" }, label));
    }
    const title = (y, text) => g.append(svg("text", { x: 1, y, class: "mono" }, text));

    if (s.direct) {
      title(92, "dir");
      title(124, "fallback");
      let first = "0.0";
      frozen.dir.forEach(([last, kind, i, fallback], run) => {
        const x = 80 + run * 87;
        const label = first === last ? first : `${first}..${last}`;
        cell("d#" + run, x, 73, 79, nameOfEntry([kind, i]), label);
        cell("f#" + run, x, 105, 79, fallback === null ? "–" : "v#" + fallback);
        const [a, b] = last.split(".").map(Number);
        first = b === 255 ? `${a + 1}.0` : `${a}.${b + 1}`;
      });
    } else {
      title(92, "dir");
      g.append(svg("text", { x: 80, y: 92, class: "gray" }, "none, the table has fewer than 1,024 prefixes: a lookup starts at the root, n#0"));
    }

    title(184, "nodes");
    frozen.nodes.forEach((node, i) => {
      const x = 80 + i * 196;
      const name = "n#" + i;
      cell(name, x, 165, 190, undefined, undefined, 150);
      g.append(svg("text", { x: x + 8, y: 183, class: "mono blue" }, name));
      g.append(svg("text", { x: x + 182, y: 183, class: "small end" }, i === 0 ? "root" : "depth " + node.depth));
      const list = (l) => (l.length ? l.join(" ") : "none");
      const rows = {
        slots: list(node.slots), slotIdx: list(node.slotIdx), npfx: node.prefixes.length,
        prefixes: list(node.prefixes), pfxIdx: list(node.pfxIdx), above: node.above === null ? "none" : "v#" + node.above,
      };
      Object.keys(rows).forEach((field, row) => {
        const y = 204 + row * 20;
        const hit = s.reads.includes(name) && s.fields.includes(field);
        g.append(svg("text", { x: x + 8, y, class: "mono" + (hit ? " blue" : " gray") }, field));
        g.append(svg("text", { x: x + 84, y, class: "mono" + (hit ? " blue" : " gray") }, rows[field]));
      });
    });

    title(374, "entries");
    frozen.entries.forEach((e, i) => cell("e#" + i, 80 + i * 110, 355, 104, nameOfEntry(e), "e#" + i));
    g.append(svg("text", { x: 238, y: 444, class: "mono" }, "leaves"));
    const leaf = frozen.leaves[0];
    cell("l#0", 300, 425, 184, `${leaf.prefix} ${leaf.value}`, "l#0");
    g.append(svg("text", { x: 602, y: 444, class: "mono" }, "skips"));
    const skip = frozen.skips[0];
    cell("s#0", 668, 425, 190, `${skip.prefix} n#${skip.node}`, "s#0");
    title(514, "values");
    frozen.values.forEach((v, i) => cell("v#" + i, 80 + i * 110, 495, 104, v, "v#" + i));

    const head = svg("marker", { id: "bart-arrow", viewBox: "0 0 10 10", refX: 9, refY: 5, markerWidth: 6, markerHeight: 6, orient: "auto" });
    head.append(svg("path", { d: "M0,0 L10,5 L0,10 z", class: "head" }));
    arrows.append(head);
    for (const [from, to] of s.arrows) {
      const [a, b] = [at[from], at[to]];
      const down = b.y > a.y;
      // a skip edge has one arrow in and one out, beside its name
      const start = [a.x + a.w * (from === "s#0" ? 0.7 : 0.5), down ? a.y + a.h : a.y];
      const end = [b.x + b.w * (to === "s#0" ? 0.3 : from === "s#0" ? 0.7 : 0.5),
        down ? b.y - (b.h === 28 && to !== "s#0" ? 18 : 1) : b.y + b.h + 1];
      // out of dir in the gap beside fallback, it is not read
      const way = from[0] !== "d" ? [start, end] :
        [[a.x + a.w, a.y + 14], [a.x + a.w + 4, a.y + 14], [a.x + a.w + 4, a.y + 66], end];
      arrows.append(svg("polyline", {
        points: way.map((p) => p.join(",")).join(" "),
        class: "edge way", "marker-end": "url(#bart-arrow)",
      }));
    }
  }

  // frozenLookup builds the demo of chapter 11, with the addresses in data-ips
  function frozenLookup(data) {
    return stepper("address", data.ips.split(" "), 526, false, walkFrozen, drawArrays, "direct pointing");
  }

  const demos = {
    index: sliders(760, 254, drawIndex),
    heap: sliders(860, 504, drawHeap),
    lookup: lookup,
    insert: insert,
    txn: txn,
    frozen: frozenLookup,
  };

  document.querySelectorAll(".bart-demo").forEach((div) => {
    // built first, so that the content stays if something fails
    const build = demos[div.dataset.demo];
    if (build) div.replaceChildren(...build(div.dataset));
  });
})();
