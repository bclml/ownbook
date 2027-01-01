"use strict";
// The Search room: one box for everything of this person's own, the web pages
// they read, and the ones friends offer.

const hitNames = { paper: "Document", post: "Post", message: "Chat", mail: "Mail", listing: "Shop" };
const inWindow = () => sessionStorage.getItem("window") === "1";
let findTimer, findTurn = 0;

function foundPage(f) {
  const row = el("li", {}), what = el("span", { className: "grow" });
  const link = el("a", { href: f.url, target: "_blank", rel: "noreferrer noopener", textContent: f.title || f.url });
  what.append(link, el("br"), el("span", { className: "small", textContent: [new URL(f.url).hostname, f.person && `from ${f.person}`, f.last && !neverHappened(f.last) && `read ${new Date(f.last).toLocaleDateString()}`].filter(Boolean).join(" · ") }), el("br"), el("span", { className: "text", textContent: f.piece }));
  row.append(what);
  if (f.owner) return row;
  const tools = el("span", { className: "tools" });
  if (f.copy) tools.append(el("a", { className: "button", href: "/api/pages-read?id=" + encodeURIComponent(f.id), target: "_blank", textContent: "My copy" }));
  const flip = (name, change) => { const b = el("button", { type: "button", className: "quiet", textContent: name }); b.onclick = () => attempt(b, async () => { await change(); await runFind(); }); return b; };
  tools.append(flip(f.saved ? "Saved ✓" : "Save", async () => {
    if (!f.saved && !f.copy) await call("pages-save", { url: f.url });
    else await call("pages-set", { id: f.id, saved: !f.saved, shared: f.shared });
  }), flip(f.shared ? "Offered to friends ✓" : "Offer to friends", () => call("pages-set", { id: f.id, saved: f.saved, shared: !f.shared })), flip("Forget", () => call("pages-forget", { id: f.id })));
  row.append(tools);
  return row;
}

function goTo(hit) {
  if (hit.kind === "paper") { location.hash = "desk"; attempt(null, () => openDesk(hit.id)); return; }
  if (hit.kind === "message") { openChat = others(hit.people).sort(); }
  location.hash = { post: "news", message: "chat", mail: "letters", listing: "shop" }[hit.kind];
}

async function runFind() {
  const words = $("#find-words").value.trim(), turn = ++findTurn;
  const [mine, files, web, inBooks] = await Promise.all([
    words ? call("find", { words }) : [], words ? call("library?" + new URLSearchParams({ words, limit: 12 })) : { items: [] }, call("pages-find", { words }), words ? call("books-find", { words }) : [],
  ]);
  if (turn !== findTurn) return; // someone typed on
  $("#find-mine").replaceChildren(...mine.map((h) => {
    const go = el("button", { type: "button", className: "row-link" }, el("b", { textContent: h.title || (h.people ?? []).map(nameOf).join(", ") }), el("span", { className: "small", textContent: ` ${hitNames[h.kind]}${h.time && !neverHappened(h.time) ? ", " + new Date(h.time).toLocaleDateString() : ""}` }), el("br"), h.piece);
    go.onclick = () => goTo(h);
    return el("li", {}, go);
  }));
  $("#find-files").replaceChildren(...files.items.map((item) => { const t = tile(item); t.onclick = () => openItem(item); return t; }));
  $("#find-web").replaceChildren(...web.map(foundPage));
  $("#find-books").replaceChildren(...inBooks.map((f) => el("li", {}, el("a", { href: `/api/book/${f.book}/${f.url.split("/").map(encodeURIComponent).join("/")}`, target: "_blank", textContent: f.title }), el("span", { className: "small", textContent: ` ${f.book}` }))));
  for (const [box, all] of [["#find-books-box", inBooks], ["#find-mine-box", mine], ["#find-files-box", files.items], ["#find-web-box", web]]) $(box).hidden = !all.length;
  $("#find-none").hidden = !words || mine.length + files.items.length + web.length + inBooks.length > 0;
  $("#find-friends").hidden = !words;
  $("#find-theirs").replaceChildren();
}
$("#find-words").oninput = () => { clearTimeout(findTimer); findTimer = setTimeout(() => attempt(null, runFind), 250); };
$("#find-friends").onclick = (event) => attempt(event.target, async () => {
  const all = await call("pages-find", { words: $("#find-words").value, friends: true });
  $("#find-theirs").replaceChildren(...all.map(foundPage));
  if (!all.length) notice("No friend who is online offers a page with these words.");
});
onSubmit("#find-save", async (form, { url }) => {
  await call("pages-save", { url });
  form.reset();
  notice("The page is saved on your box.");
  await runFind();
});

async function loadFind() {
  const [rules, win] = await Promise.all([call("pages-rules", {}), call("window", {}).catch(() => null)]);
  const form = $("#find-rules");
  form.elements.on.checked = !rules.off;
  form.elements.copies.checked = !rules.noCopy;
  form.elements.room.value = Math.round(rules.room / 2 ** 30 * 10) / 10;
  form.elements.blocked.value = rules.blocked.join("\n");
  $("#window-box").hidden = !win?.found;
  $("#window-default").hidden = !win?.default;
  if (win) $("#window-always").checked = win.always;
  await Promise.all([runFind(), loadBooks()]);
}
onSubmit("#find-rules", async (form, v) => {
  await call("pages-rules-set", { off: !v.on, noCopy: !v.copies, room: Math.round(Number(v.room) * 2 ** 30), blocked: v.blocked.split("\n").map((l) => l.trim()).filter(Boolean) });
  notice("Saved.");
});
for (const [id, hours] of [["#forget-hour", 1], ["#forget-all", 0]]) {
  $(id).onclick = (event) => {
    if (!hours && !confirm("Forget every page you read? Pages you saved or offer to friends stay.")) return;
    attempt(event.target, async () => { await call("pages-forget", { id: "", since: hours ? new Date(Date.now() - hours * 3600000).toISOString() : "0001-01-01T00:00:00Z" }); await runFind(); });
  };
}
$("#window-open").onclick = (event) => attempt(event.target, () => call("window-open", { url: "" }));
$("#window-default button").onclick = (event) => attempt(event.target, () => call("window-default", {}));
$("#window-always").onchange = (event) => attempt(event.target, () => call("window-always", { on: event.target.checked }));

// The page in YourBook's own window says whose reading it is.
if (location.hash === "#window") {
  sessionStorage.setItem("window", "1");
  history.replaceState(null, "", "/");
}
let windowOf = "";
function claimWindow() {
  const me = page.ready ? page.me ?? "" : "";
  if (!inWindow() || me === windowOf) return;
  windowOf = me;
  call("window-mine", { on: Boolean(me) }).catch(() => { windowOf = "?"; });
}
