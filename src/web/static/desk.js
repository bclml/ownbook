"use strict";
// The Documents room: the list, and everything the editors share. An editor is
// in writer.js, sheet.js or records.js. Each one adds itself to "editors":
//   make()            the body of a new document
//   show(paper, root) draws it, and returns a function that gives the body now
// A body is { info: {...}, rows: [{ id, ... }] }. See src/desk/desk.go.

const deskKinds = {
  text: ["Text", "document"], sheet: ["Sheet", "sheet"], slides: ["Slides", "slides"], list: ["Checklist", "checklist"],
  journal: ["Journal", "journal"], logbook: ["Maintenance log", "wrench"], warranties: ["Warranties and renewals", "calendar"],
  parts: ["Spare parts and paint", "tag"], expenses: ["Expenses and mileage", "coins"], contacts: ["Contacts", "friends"], places: ["Places", "maps"], bill: ["Invoice or quote", "bill"],
};
const editors = {};
const newID = () => crypto.randomUUID().slice(0, 13);
const copyOf = (value) => JSON.parse(JSON.stringify(value));

// merge puts two people's changes to the same version together, row by row.
// Where both changed the same row, mine wins; the other is in the history.
function merge(base, mine, theirs) {
  const text = JSON.stringify;
  const index = (body) => new Map(body.rows.map((r) => [r.id, r]));
  const [b, m, t] = [index(base), index(mine), index(theirs)];
  const pick = (id) => {
    const changedHere = text(m.get(id)) !== text(b.get(id));
    return changedHere ? m.get(id) : t.get(id);
  };
  const rows = [];
  const placed = new Set();
  // New rows of mine go after the row they stood behind.
  const behind = new Map();
  let last = "";
  for (const r of mine.rows) {
    if (!t.has(r.id) && !b.has(r.id)) behind.set(last, [...behind.get(last) ?? [], r]);
    else last = r.id;
  }
  const place = (id) => { for (const r of behind.get(id) ?? []) { rows.push(r); placed.add(r.id); } };
  place("");
  for (const r of theirs.rows) {
    const now = pick(r.id);
    if (now) rows.push(now);
    place(r.id);
  }
  for (const r of mine.rows) {
    const deletedThere = b.has(r.id) && !t.has(r.id);
    if (deletedThere && text(r) !== text(b.get(r.id))) { rows.push(r); } // changed here: keep it
    if (!placed.has(r.id) && !b.has(r.id) && !t.has(r.id)) rows.push(r);
  }
  const info = { ...theirs.info };
  for (const [key, value] of Object.entries(mine.info)) if (text(value) !== text(base.info[key])) info[key] = value;
  return { info, rows };
}

let openPaper = null; // { owner, paper, base, read, timer, saving }

function deskState(text) { $("#desk-state").textContent = text; }

// changed is called by editors after every change. It saves a moment later.
function changed() {
  if (!openPaper) return;
  deskState("Not saved yet");
  clearTimeout(openPaper.timer);
  openPaper.timer = setTimeout(() => attempt(null, savePaper), 1500);
}

// quiet waits until a save that is under way has ended, so that what was typed
// during it isn't left out.
async function quiet(o) {
  while (o.saving) await new Promise((done) => setTimeout(done, 100));
}

async function savePaper() {
  const o = openPaper;
  if (!o) return;
  clearTimeout(o.timer);
  if (o.saving) { o.timer = setTimeout(() => attempt(null, savePaper), 500); return; }
  const body = copyOf(o.read());
  const title = $("#desk-title").value.trim();
  if (JSON.stringify([body, title]) === JSON.stringify([o.base, o.paper.title])) { deskState("Saved"); return; }
  o.saving = true;
  try {
    let send = { ...o.paper, title, body };
    for (let n = 0; ; n++) {
      const answer = await call("desk-save", { owner: o.owner, paper: send });
      if (!answer.newer) { await takePaper(o, answer.paper, body); break; }
      if (n > 5) throw new Error("Someone else keeps changing this. Try again in a moment.");
      const together = merge(o.base, body, answer.paper.body);
      send = { ...answer.paper, title: title === o.paper.title ? answer.paper.title : title, body: together };
    }
  } finally {
    o.saving = false;
  }
}

// takePaper goes on from a saved version, and shows what others changed.
async function takePaper(o, paper, sent) {
  o.paper = paper;
  const before = o.base;
  o.base = copyOf(paper.body);
  if (openPaper !== o) return;
  const now = o.read();
  if (JSON.stringify(paper.body) !== JSON.stringify(sent)) {
    const at = document.activeElement?.closest("[data-row]")?.dataset;
    drawPaper(o, sent === undefined ? merge(before, now, paper.body) : merge(sent, now, paper.body));
    if (at) $(`#desk-body [data-row="${CSS.escape(at.row)}"]${at.field ? `[data-field="${CSS.escape(at.field)}"]` : ""}`)?.focus();
  }
  deskState("Saved");
}

function drawPaper(o, body) {
  if (document.activeElement !== $("#desk-title")) $("#desk-title").value = o.paper.title;
  const root = $("#desk-body");
  root.replaceChildren();
  root.className = "desk-" + o.paper.kind;
  o.read = editors[o.paper.kind].show(copyOf(body), root, o.paper);
}

// lookAgain shows other people's changes while a shared document is open.
setInterval(async () => {
  const o = openPaper;
  if (!o || o.saving || document.hidden || !(o.owner || o.paper.with?.length)) return;
  try {
    const paper = await call("desk-open", { owner: o.owner, id: o.paper.id });
    if (openPaper === o && !o.saving && paper.version > o.paper.version) await takePaper(o, paper);
  } catch { /* the friend's box is off; saving will say so */ }
}, 4000);

async function openDesk(id, owner = "") {
  await closeDesk();
  const paper = await call("desk-open", { owner, id });
  const o = openPaper = { owner, paper, base: copyOf(paper.body), read: () => paper.body, timer: 0, saving: false };
  drawPaper(o, paper.body);
  deskState(owner ? `On ${nameOf(owner)}'s box` : paper.with?.length ? `Shared with ${paper.with.map(nameOf).join(", ")}` : "Saved");
  $("#desk-list").hidden = true;
  $("#desk-open").hidden = false;
  $("#desk-own").hidden = Boolean(owner);
  $("#desk-earlier").replaceChildren();
  $("#desk-history").open = $("#desk-sharing").open = false;
  scrollTo(0, 0);
}

async function closeDesk() {
  const o = openPaper;
  if (o) {
    await quiet(o);
    await savePaper();
    clearTimeout(o.timer);
  }
  openPaper = null;
  $("#desk-body").replaceChildren();
  $("#desk-open").hidden = true;
  $("#desk-list").hidden = false;
}
$("#desk-close").onclick = (event) => attempt(event.target, async () => { await closeDesk(); await loadDesk(); });
$("#desk-title").oninput = () => changed();
addEventListener("beforeunload", (event) => { if (openPaper && $("#desk-state").textContent === "Not saved yet") { savePaper(); event.preventDefault(); } });

function paperRow(p, owner = "") {
  const [kind, picture] = deskKinds[p.kind];
  const button = el("button", { type: "button", className: "paper" }, icon(picture), el("span", { className: "grow" }, el("b", { textContent: p.title || "No title" }),
    el("small", {}, kind, ", ", when(p.changed), owner ? `, from ${nameOf(owner)}` : p.with?.length ? ", shared" : "")));
  button.onclick = () => attempt(button, () => openDesk(p.id, owner));
  return el("li", {}, button);
}

let papers = [];
async function loadDesk() {
  papers = await call("desk", {});
  drawPapers();
  drawDue(await call("desk-dates", {}));
  const shared = await call("desk-shared", {});
  $("#desk-theirs").hidden = !shared.length;
  $("#desk-theirs-list").replaceChildren(...shared.map((p) => paperRow(p, p.owner)));
}
function drawPapers() {
  const words = $("#desk-find").value.trim().toLowerCase();
  const found = papers.filter((p) => !words || `${p.title} ${deskKinds[p.kind][0]}`.toLowerCase().includes(words));
  $("#desk-papers").replaceChildren(...found.map((p) => paperRow(p)));
  $("#desk-none").hidden = found.length > 0;
}
$("#desk-find").oninput = drawPapers;

$("#desk-new").replaceChildren(...Object.entries(deskKinds).map(([kind, [name, picture]]) => {
  const button = el("button", { type: "button" }, icon(picture), name);
  button.onclick = () => attempt(button, async () => {
    const { paper } = await call("desk-save", { owner: "", paper: { kind, title: name, body: editors[kind].make() } });
    await openDesk(paper.id);
    $("#desk-title").select();
  });
  return button;
}));

// What is due soon, from maintenance logs and warranties.
function drawDue(books) {
  const soon = Date.now() + 30 * 86400e3;
  const due = books.flatMap((p) => p.body.rows.filter((r) => r.due && !r.done && Date.parse(r.due) < soon).map((r) => ({ p, r }))).sort((a, b) => a.r.due.localeCompare(b.r.due));
  $("#desk-due").hidden = !due.length;
  $("#desk-due-list").replaceChildren(...due.slice(0, 20).map(({ p, r }) => {
    const late = Date.parse(r.due) < Date.now();
    const go = el("button", { type: "button", className: "quiet", textContent: p.title });
    go.onclick = () => attempt(go, () => openDesk(p.id));
    return el("li", { className: late ? "bad" : "" }, `${r.next || r.name || r.what || "Something"}: ${dated(r.due)}${late ? " (late)" : ""} `, go);
  }));
}

$("#desk-delete").onclick = (event) => {
  if (!confirm(`Delete "${openPaper.paper.title}" and its earlier versions?`)) return;
  attempt(event.target, async () => {
    await quiet(openPaper);
    const { id } = openPaper.paper;
    clearTimeout(openPaper.timer);
    openPaper = null;
    await call("desk-delete", { id });
    await closeDesk();
    await loadDesk();
  });
};
$("#desk-history").ontoggle = () => {
  if ($("#desk-history").open) attempt(null, async () => {
    const { paper } = openPaper;
    const all = await call("desk-earlier", { id: paper.id });
    $("#desk-earlier").replaceChildren(...(all.length ? all.map((p) => {
      const back = el("button", { type: "button", textContent: "Go back to this" });
      back.onclick = () => attempt(back, async () => {
        await quiet(openPaper);
        await savePaper();
        openPaper.paper = await call("desk-back", { id: paper.id, version: p.version });
        openPaper.base = copyOf(openPaper.paper.body);
        drawPaper(openPaper, openPaper.base);
        $("#desk-history").open = false;
      });
      return el("li", {}, when(p.changed), " ", back);
    }) : [el("li", { textContent: "No earlier versions yet." })]));
  });
};
$("#desk-sharing").ontoggle = () => {
  if (!$("#desk-sharing").open) return;
  const friends = page.friends.filter((f) => f.switches.papers);
  $("#desk-people").replaceChildren(...friends.map((f) => checkbox(f.name, "with", f.id, openPaper.paper.with?.includes(f.id))));
  $("#desk-people-none").hidden = friends.length > 0;
};
$("#desk-people").onchange = () => attempt(null, async () => {
  await quiet(openPaper);
  await savePaper();
  const o = openPaper;
  await call("desk-share", { id: o.paper.id, with: ticked($("#desk-people")) });
  o.paper = await call("desk-open", { owner: "", id: o.paper.id });
  o.base = copyOf(o.paper.body);
  deskState(o.paper.with?.length ? `Shared with ${o.paper.with.map(nameOf).join(", ")}` : "Only you");
});

// saveFile hands a file to the browser's downloads.
function saveFile(name, type, text) {
  const link = el("a", { href: URL.createObjectURL(new Blob([text], { type })), download: name.replace(/[\\/:*?"<>|]/g, " ").trim() || "document" });
  link.click();
  setTimeout(() => URL.revokeObjectURL(link.href), 60_000);
}
$("#desk-export").onclick = () => {
  const { paper, read } = openPaper;
  const { end, type, text } = editors[paper.kind].file(read(), $("#desk-title").value);
  saveFile(`${$("#desk-title").value}.${end}`, type, text);
};
$("#desk-print").onclick = () => {
  document.title = $("#desk-title").value; // the name of the PDF, if they make one
  print();
};
