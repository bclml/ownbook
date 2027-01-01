"use strict";
// Text, journals, slides and checklists.
//
// A text is stored as paragraphs, each with pieces that are plain, bold, italic,
// underlined or a link. It is never stored or shown as HTML, so a shared document
// can't carry anything that runs.

const blocks = { P: "p", DIV: "p", H1: "h1", H2: "h1", H3: "h2", H4: "h2", BLOCKQUOTE: "quote", PRE: "code", LI: "li" };
const tags = { p: "P", h1: "H2", h2: "H3", quote: "BLOCKQUOTE", code: "PRE", li: "LI", ol: "LI" };
const safeLink = (href) => /^(https?:|mailto:)/i.test(href) ? href : "";

// readPieces turns what the browser made of a paragraph into plain pieces.
function readPieces(node, style = {}, out = []) {
  for (const child of node.childNodes) {
    if (child.nodeType === Node.TEXT_NODE) {
      const piece = { text: child.data.replaceAll("\u00a0", " "), ...style };
      const last = out.at(-1);
      if (last && JSON.stringify({ ...last, text: "" }) === JSON.stringify({ ...piece, text: "" })) last.text += piece.text;
      else if (piece.text) out.push(piece);
    } else if (child.nodeName === "BR") out.push({ text: "\n", ...style });
    else if (child.nodeType === Node.ELEMENT_NODE) {
      const more = { ...style };
      if (/^(B|STRONG)$/.test(child.nodeName)) more.b = 1;
      if (/^(I|EM)$/.test(child.nodeName)) more.i = 1;
      if (child.nodeName === "U") more.u = 1;
      if (child.nodeName === "A" && safeLink(child.href)) more.href = child.href;
      readPieces(child, more, out);
    }
  }
  return out;
}

function drawPieces(pieces) {
  return (pieces ?? []).map(({ text, b, i, u, href }) => {
    let node = document.createTextNode(String(text));
    if (u) node = el("u", {}, node);
    if (i) node = el("i", {}, node);
    if (b) node = el("b", {}, node);
    if (href && safeLink(href)) node = el("a", { href: safeLink(href), target: "_blank", rel: "noreferrer noopener" }, node);
    return node;
  });
}

function readText(root) {
  const rows = [];
  const seen = new Set();
  const add = (node, kind) => {
    let id = node.dataset?.row;
    if (!id || seen.has(id)) { // the browser copies the mark when a paragraph is split
      id = newID();
      if (node.dataset) node.dataset.row = id;
    }
    seen.add(id);
    const pieces = readPieces(node.nodeType === Node.TEXT_NODE ? { childNodes: [node] } : node);
    if (pieces.at(-1)?.text.endsWith("\n")) pieces.at(-1).text = pieces.at(-1).text.slice(0, -1);
    rows.push({ id, kind, pieces: pieces.filter((p) => p.text) });
  };
  for (const node of root.childNodes) {
    if (/^(UL|OL)$/.test(node.nodeName)) for (const li of node.children) add(li, node.nodeName === "OL" ? "ol" : "li");
    else if (node.nodeType === Node.TEXT_NODE ? node.data.trim() : node.nodeType === Node.ELEMENT_NODE) add(node, blocks[node.nodeName] ?? "p");
  }
  return rows;
}

function drawText(rows) {
  const out = [];
  for (const r of rows) {
    const kind = r.kind in tags ? r.kind : "p";
    const node = el(tags[kind], {}, ...drawPieces(r.pieces));
    node.dataset.row = r.id;
    if (!r.pieces?.length) node.append(el("br"));
    if (kind !== "li" && kind !== "ol") { out.push(node); continue; }
    const list = kind === "ol" ? "OL" : "UL";
    if (out.at(-1)?.nodeName !== list) out.push(el(list));
    out.at(-1).append(node);
  }
  return out;
}

// writing is a place to type with a bar of buttons above it.
function writing(rows, label) {
  const area = el("div", { className: "writing", contentEditable: "true", role: "textbox", ariaLabel: label, ariaMultiLine: "true", spellcheck: true }, ...drawText(rows));
  if (!rows.length) area.append(el("p", {}, el("br")));
  area.oninput = changed;
  area.onpaste = (event) => { // only the words, not the look of another site
    event.preventDefault();
    document.execCommand("insertText", false, event.clipboardData.getData("text/plain"));
  };
  const button = (text, title, command, value) => {
    const b = el("button", { type: "button", textContent: text, title, ariaLabel: title });
    b.onmousedown = (event) => event.preventDefault(); // or the chosen words are lost
    b.onclick = () => {
      area.focus();
      if (command !== "createLink") { document.execCommand(command, false, value); changed(); return; }
      const to = safeLink(prompt("Web address", "https://") ?? "");
      if (to) { document.execCommand(command, false, to); changed(); }
    };
    return b;
  };
  const bar = el("div", { className: "bar", role: "toolbar", ariaLabel: "Formatting" },
    button("Title", "Big heading", "formatBlock", "H2"), button("Heading", "Small heading", "formatBlock", "H3"), button("Text", "Normal text", "formatBlock", "P"),
    button("B", "Bold", "bold"), button("I", "Italic", "italic"), button("U", "Underline", "underline"),
    button("• List", "List with dots", "insertUnorderedList"), button("1. List", "Numbered list", "insertOrderedList"),
    button("Quote", "Quote", "formatBlock", "BLOCKQUOTE"), button("Link", "Link", "createLink"), button("Undo", "Undo", "undo"));
  document.execCommand("defaultParagraphSeparator", false, "p");
  return { nodes: [bar, area], read: () => readText(area) };
}

const escapeText = (text) => String(text).replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c]);
function textFile(rows, title) {
  const holder = el("div", {}, ...drawText(rows));
  for (const node of holder.querySelectorAll("[data-row]")) delete node.dataset.row;
  return { end: "html", type: "text/html", text: `<!DOCTYPE html>\n<meta charset="utf-8">\n<title>${escapeText(title)}</title>\n<h1>${escapeText(title)}</h1>\n${holder.innerHTML}\n` };
}

editors.text = {
  make: () => ({ info: {}, rows: [] }),
  show(body, root) {
    const w = writing(body.rows, "Text");
    root.append(...w.nodes);
    return () => ({ info: body.info, rows: w.read() });
  },
  file: (body, title) => textFile(body.rows, title),
};

const today = () => new Date(Date.now() - new Date().getTimezoneOffset() * 60_000).toISOString().slice(0, 10);

// A journal has a page per day, the newest on top.
editors.journal = {
  make: () => ({ info: {}, rows: [] }),
  show(body, root) {
    const pages = [];
    const list = el("div");
    const add = (r, first) => {
      const w = writing(r.text ?? [], `Journal, ${r.day}`);
      const day = el("input", { type: "date", value: r.day, ariaLabel: "Day", oninput: changed });
      const page = { id: r.id, day, w };
      const remove = el("button", { type: "button", className: "quiet danger", textContent: "Delete this page" });
      const box = el("article", { className: "day" }, day, ...w.nodes, remove);
      remove.onclick = () => { if (confirm("Delete this page?")) { pages.splice(pages.indexOf(page), 1); box.remove(); changed(); } };
      first ? list.prepend(box) : list.append(box);
      first ? pages.unshift(page) : pages.push(page);
      return w;
    };
    const start = el("button", { type: "button", className: "go", textContent: "New page" });
    start.onclick = () => { add({ id: newID(), day: today() }, true).nodes[1].focus(); changed(); };
    for (const r of body.rows) add(r);
    root.append(start, list);
    return () => ({ info: body.info, rows: pages.map((p) => ({ id: p.id, day: p.day.value, text: p.w.read() })) });
  },
  file: (body, title) => textFile(body.rows.flatMap((r) => [{ id: r.id, kind: "h1", pieces: [{ text: r.day }] }, ...r.text ?? []]), title),
};

editors.list = {
  make: () => ({ info: {}, rows: [{ id: newID(), text: "", done: false }] }),
  show(body, root) {
    const list = el("ul", { className: "plain ticks" });
    const add = (r, after) => {
      const tick = el("input", { type: "checkbox", checked: Boolean(r.done), ariaLabel: "Done", onchange: changed });
      const text = el("input", { value: r.text ?? "", ariaLabel: "Item", maxLength: 500, oninput: changed });
      text.dataset.row = r.id;
      const li = el("li", {}, tick, text);
      text.onkeydown = (event) => {
        if (event.key === "Enter") { event.preventDefault(); add({ id: newID() }, li).focus(); changed(); }
        if (event.key === "Backspace" && !text.value && list.children.length > 1) {
          event.preventDefault();
          (li.previousElementSibling ?? li.nextElementSibling).querySelector("[data-row]").focus();
          li.remove();
          changed();
        }
      };
      after ? after.after(li) : list.append(li);
      return text;
    };
    for (const r of body.rows) add(r);
    const more = el("button", { type: "button", textContent: "Add an item" });
    more.onclick = () => { add({ id: newID() }).focus(); changed(); };
    const clear = el("button", { type: "button", className: "quiet", textContent: "Remove what is done" });
    clear.onclick = () => { for (const li of [...list.children]) if ($("[type=checkbox]", li).checked) li.remove(); changed(); };
    root.append(list, more, clear);
    return () => ({ info: body.info, rows: [...list.children].map((li) => ({ id: $("[data-row]", li).dataset.row, text: $("[data-row]", li).value, done: $("[type=checkbox]", li).checked })) });
  },
  file: (body) => ({ end: "txt", type: "text/plain", text: body.rows.map((r) => `[${r.done ? "x" : " "}] ${r.text}`).join("\r\n") + "\r\n" }),
};

// Slides: a title and text on each card. The picture comes from the library.
editors.slides = {
  make: () => ({ info: { look: "dark" }, rows: [{ id: newID(), title: "", text: [] }] }),
  show(body, root) {
    const cards = [];
    const list = el("ol", { className: "plain slides" });
    const look = el("select", { ariaLabel: "Look", onchange: changed }, ...[["dark", "Dark"], ["light", "Light"], ["warm", "Warm"]].map(([value, textContent]) => el("option", { value, textContent })));
    look.value = body.info.look ?? "dark";
    const add = (r, after) => {
      const title = el("input", { value: r.title ?? "", placeholder: "Title of this slide", ariaLabel: "Title of this slide", maxLength: 200, oninput: changed });
      title.dataset.row = r.id;
      const w = writing(r.text ?? [], "Text of this slide");
      const slide = { id: r.id, title, w, item: r.item ?? "" };
      const picture = el("button", { type: "button", textContent: slide.item ? "Change the picture" : "Add a picture" });
      picture.onclick = () => pickOne((item) => { slide.item = item?.id ?? ""; picture.textContent = slide.item ? "Change the picture" : "Add a picture"; changed(); });
      const move = (by) => { const to = cards.indexOf(slide) + by; if (to < 0 || to >= cards.length) return; const other = cards[to]; cards[to] = slide; cards[to - by] = other; by < 0 ? other.box.before(slide.box) : other.box.after(slide.box); changed(); };
      const button = (textContent, onclick, className = "quiet") => el("button", { type: "button", textContent, onclick, className });
      slide.box = el("li", {}, title, ...w.nodes, picture, button("Up", () => move(-1)), button("Down", () => move(1)),
        button("Delete", () => { if (cards.length > 1) { cards.splice(cards.indexOf(slide), 1); slide.box.remove(); changed(); } }, "quiet danger"));
      const at = after ? cards.indexOf(after) + 1 : cards.length;
      after ? after.box.after(slide.box) : list.append(slide.box);
      cards.splice(at, 0, slide);
      return title;
    };
    for (const r of body.rows) add(r);
    const more = el("button", { type: "button", textContent: "Add a slide" });
    more.onclick = () => { add({ id: newID() }).focus(); changed(); };
    const read = () => ({ info: { ...body.info, look: look.value }, rows: cards.map((c) => ({ id: c.id, title: c.title.value, text: c.w.read(), item: c.item })) });
    const play = el("button", { type: "button", className: "go", textContent: "Show full screen" });
    play.onclick = () => showSlides(read());
    root.append(play, el("label", {}, "Look ", look), list, more);
    return read;
  },
  file: (body, title) => textFile(body.rows.flatMap((r) => [{ id: r.id, kind: "h1", pieces: [{ text: r.title }] }, ...r.text ?? []]), title),
};

function showSlides(body) {
  const stage = $("#stage");
  let n = 0;
  const draw = () => {
    const r = body.rows[n];
    const inner = el("div", { className: "slide" }, el("h1", { textContent: r.title }), el("div", { className: "slide-text" }, ...drawText(r.text)));
    if (r.item) inner.append(el("img", { src: "/api/library/file?id=" + encodeURIComponent(r.item), alt: "" }));
    stage.replaceChildren(inner, el("p", { className: "slide-number", textContent: `${n + 1} / ${body.rows.length}` }));
  };
  const go = (by) => { n = Math.min(body.rows.length - 1, Math.max(0, n + by)); draw(); };
  stage.className = ["dark", "light", "warm"].includes(body.info.look) ? body.info.look : "dark";
  stage.onclick = (event) => go(event.clientX < innerWidth / 3 ? -1 : 1);
  stage.onkeydown = (event) => {
    if (["ArrowRight", "ArrowDown", "PageDown", " ", "Enter"].includes(event.key)) { event.preventDefault(); go(1); }
    if (["ArrowLeft", "ArrowUp", "PageUp"].includes(event.key)) { event.preventDefault(); go(-1); }
  };
  draw();
  stage.showModal();
  stage.requestFullscreen?.().catch(() => {}); // it also works in a window
  stage.onclose = () => { if (document.fullscreenElement) document.exitFullscreen(); };
}
document.addEventListener("fullscreenchange", () => { if (!document.fullscreenElement && $("#stage").open) $("#stage").close(); });
