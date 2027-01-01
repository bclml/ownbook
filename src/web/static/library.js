"use strict";
// The library shows everything together: photos, videos and documents from every
// computer and every imported archive.
const kindNames = { "": "All", photo: "Photos", video: "Videos", document: "Documents", music: "Music", other: "Other files" };
const pageSize = 120;
let shelf = { kind: "", words: "", album: "", from: "", items: [], total: 0 };
let shelfAsked = 0;

const fileAddress = (item, save) => `/api/library/file?id=${encodeURIComponent(item.id)}${save ? "&save" : ""}`;
const sizeText = (n) => n < 1e6 ? `${Math.max(1, Math.round(n / 1e3))} KB` : n < 1e9 ? `${(n / 1e6).toFixed(1)} MB` : `${(n / 1e9).toFixed(1)} GB`;

// loadShelf asks for the first page, or for more of the same.
async function loadShelf(more = false) {
  const asked = ++shelfAsked;
  const { kind, words, album, from } = shelf;
  const query = new URLSearchParams({ kind, words, album, from, limit: pageSize, skip: more ? shelf.items.length : 0 });
  const found = await call("library?" + query);
  if (asked !== shelfAsked) return; // something else was chosen meanwhile
  shelf.items = more ? [...shelf.items, ...found.items] : found.items;
  shelf.total = found.total;
  drawShelfChoices(found);
  drawShelf(more ? found.items : null);
  drawMany();
}

// drawShelfChoices offers only the kinds, albums and computers that exist.
function drawShelfChoices(found) {
  const shownKinds = Object.entries(kindNames).filter(([kind]) => !kind || found.counts[kind] || kind === shelf.kind);
  $("#shelf-kinds").replaceChildren(...shownKinds.map(([kind, text]) =>
    el("label", {}, el("input", { type: "radio", name: "kind", value: kind, checked: kind === shelf.kind }), text)));
  const fill = (select, all, names, chosen) => {
    select.replaceChildren(el("option", { value: "", textContent: all }), ...names.map((n) => el("option", { value: n, textContent: n })));
    select.value = chosen;
    select.hidden = names.length < 2 && !chosen && select.id === "shelf-from" || names.length === 0;
  };
  fill($("#shelf-album"), "All albums", found.albums, shelf.album);
  fill($("#shelf-from"), "From everywhere", found.from, shelf.from);
  const empty = !Object.keys(found.counts).length;
  $("#shelf-find").hidden = $("#shelf-kinds").hidden = empty;
  const none = $("#shelf-empty");
  none.hidden = found.total > 0;
  none.className = empty ? "blank" : "";
  none.replaceChildren(...(empty ? [icon("library"), el("b", { textContent: "Your photos will show up here" }),
    el("span", { textContent: inApp ? "They appear while your phone is backing up." : "Link your phone in Settings, or choose folders in Backup." })] : ["Nothing matches."]));
}

const monthOf = (item) => new Date(item.date).toLocaleDateString([], { month: "long", year: "numeric" });

// drawShelf shows items under a heading for each month. Only new ones are added
// when there are more, so the place on the page is kept.
function drawShelf(added) {
  const root = $("#shelf");
  if (!added) root.replaceChildren();
  for (const item of added ?? shelf.items) {
    const month = monthOf(item);
    let group = root.lastElementChild;
    if (group?.dataset.month !== month) {
      group = el("section", {}, el("h2", { textContent: month }), el("div", { className: "tiles" }));
      group.dataset.month = month;
      root.append(group);
    }
    group.lastElementChild.append(tile(item));
  }
  $("#shelf-more").hidden = shelf.items.length >= shelf.total;
}

// tile is a square picture button for one item, also used when posting.
function tile(item) {
  const button = el("button", { type: "button", className: "tile", title: item.name });
  const plain = () => button.replaceChildren(icon(item.kind), el("span", { textContent: item.name }));
  if (item.kind === "photo") {
    const image = el("img", { loading: "lazy", alt: item.description || item.name, src: "/api/library/small?id=" + encodeURIComponent(item.id) });
    image.onerror = plain;
    button.append(image);
    if (item.versions?.length) button.append(el("span", { className: "stack", textContent: `${item.versions.length + 1}`, ariaLabel: `${item.versions.length + 1} copies` }));
  } else if (item.kind === "video" && item.id) {
    filmTile(button, item.name, "/api/library/small?id=" + encodeURIComponent(item.id), fileAddress(item), item.id);
  } else {
    plain();
  }
  button.onclick = () => openItem(item);
  return button;
}

let openedItem = null;
// openItem shows one of your own items large. Friends' posts never come here.
function openItem(item, address = fileAddress(item)) {
  openedItem = item;
  $("#viewer-drop").hidden = true;
  $("#viewer-save").hidden = false;
  const into = $("#viewer-album");
  $("#viewer-album-box").hidden = !item.id || !shared.length;
  into.replaceChildren(el("option", { value: "", textContent: "Choose" }), ...shared.map((a) => el("option", { value: a.id, textContent: a.name })));
  const stage = $("#viewer-stage");
  const plain = () => stage.replaceChildren(icon(item.kind), el("p", { textContent: "This can't be shown here. Save it to open it." }));
  if (item.kind === "photo") {
    const image = el("img", { alt: item.description || item.name, src: address });
    image.onerror = plain;
    stage.replaceChildren(image);
  } else if (item.kind === "video" || item.kind === "music") {
    const player = el(item.kind === "video" ? "video" : "audio", { controls: true, autoplay: true, src: address });
    // Some browsers don't know every kind of video. The box may have a copy they do.
    player.onerror = item.kind === "video" && item.id ? () => { player.onerror = plain; player.src = "/api/library/play?id=" + encodeURIComponent(item.id); } : plain;
    stage.replaceChildren(player);
  } else {
    plain();
  }
  $("#viewer-name").textContent = item.name;
  $("#viewer-about").textContent = item.description ?? "";
  const facts = [new Date(item.date).toLocaleString([], { dateStyle: "long", timeStyle: "short" }), sizeText(item.size), "from " + item.from.join(", ")];
  if (item.linked) facts.push("stays on that server, not copied");
  if (item.albums?.length) facts.push("in " + item.albums.join(", "));
  $("#viewer-facts").textContent = facts.join(" · ");
  const copies = item.versions ?? [];
  $("#viewer-versions").hidden = !copies.length;
  $("#viewer-versions .tiles").replaceChildren(...copies.map((v) => {
    const t = tile({ ...item, ...v, versions: [] });
    t.title = `${v.name}, ${v.width} × ${v.height}, ${sizeText(v.size)}, from ${v.from.join(", ")}`;
    return t;
  }));
  $("#viewer-share").hidden = !shareable(item);
  drawDosGive(item);
  $("#viewer-guest").hidden = !item.id || isYoung();
  $("#viewer-channel").hidden = item.kind !== "video";
  $("#viewer-save").href = fileAddress(item, true);
  const kinds = { video: ["mp4", "mp3"], music: ["mp3", "m4a", "wav"], photo: ["jpg", "png"] }[item.kind] ?? [], change = $("#viewer-change");
  change.hidden = !item.id || !kinds.length;
  change.replaceChildren(el("option", { value: "", textContent: "Save as…" }), ...kinds.map((k) => el("option", { value: k, textContent: k.toUpperCase() })));
  change.onchange = () => { const to = change.value; change.value = ""; if (to) attempt(change, () => saveAs(item, to)); };
  const pdf = $("#viewer-pdf");
  pdf.hidden = !item.id || !isPDF(item);
  pdf.onclick = () => attempt(pdf, () => openPDF(item));
  const read = $("#viewer-read");
  read.hidden = !item.id || !["photo", "document"].includes(item.kind);
  read.onclick = () => attempt(read, async () => {
    const { text } = await call("library-text", { id: item.id });
    if (!text.trim()) throw new Error("No text was found in it.");
    await navigator.clipboard.writeText(text);
    notice("The text is copied. Paste it where you want it.");
  });
  const at = shelf.items.indexOf(item);
  $("#viewer-back").disabled = at <= 0;
  $("#viewer-next").disabled = at < 0 || at >= shelf.items.length - 1;
  if (!$("#viewer").open) $("#viewer").showModal();
}
// saveAs asks the box for another kind of file, which can take a while.
async function saveAs(item, to) {
  notice("Your box is making the file. Big videos take a while.");
  const res = await fetch("/api/library/change?" + new URLSearchParams({ id: item.id, to }));
  if (!res.ok) throw new Error((await res.json()).error);
  const link = el("a", { href: URL.createObjectURL(await res.blob()), download: item.name.replace(/\.[^.]+$/, "") + "." + to });
  link.click();
  setTimeout(() => URL.revokeObjectURL(link.href), 60000);
}

// turn moves to the next or previous item in the viewer.
function turn(by) {
  const at = shelf.items.indexOf(openedItem); // not there for an album's or a found item
  const next = at < 0 ? null : shelf.items[at + by];
  if (next) openItem(next);
}
$("#viewer-back").onclick = () => turn(-1);
$("#viewer-next").onclick = () => turn(1);
$("#viewer-close").onclick = () => $("#viewer").close();
$("#viewer").onclose = () => $("#viewer-stage").replaceChildren(); // stops a video
$("#viewer").onkeydown = (event) => {
  if (event.target.matches("video, audio")) return;
  if (event.key === "ArrowLeft") turn(-1);
  if (event.key === "ArrowRight") turn(1);
};

$("#viewer-guest").onclick = () => { $("#viewer").close(); guestFor([openedItem]); };
$("#viewer-share").onclick = () => attempt(null, async () => {
  attachTo("post");
  attach(openedItem);
  $("#viewer").close();
  location.hash = "news";
  $("#post-body").focus();
});

const narrow = (change) => { Object.assign(shelf, change); attempt(null, () => loadShelf()); };
$("#shelf-kinds").onchange = (event) => narrow({ kind: event.target.value });
$("#shelf-album").onchange = (event) => narrow({ album: event.target.value });
$("#shelf-from").onchange = (event) => narrow({ from: event.target.value });
let shelfTyping;
$("#shelf-words").oninput = (event) => {
  clearTimeout(shelfTyping);
  shelfTyping = setTimeout(() => narrow({ words: event.target.value.trim() }), 250);
};
$("#shelf-more").onclick = (event) => attempt(event.target, () => loadShelf(true));

// drawServers lists folders that are shown but not copied, and network drives
// that could be.
function drawServers() {
  const shown = page.status.servers ?? [];
  $("#servers").replaceChildren(...shown.map((s) => {
    const remove = el("button", { type: "button", className: "quiet danger", textContent: "Stop showing" });
    remove.onclick = () => attempt(remove, async () => { await call("server-remove", { folder: s.folder }); await refresh(); await loadShelf(); });
    const pause = el("button", { type: "button", className: "quiet", textContent: s.paused ? "Carry on" : "Pause" });
    pause.onclick = () => attempt(pause, async () => { await call("server-pause", { folder: s.folder, paused: !s.paused }); await refresh(); });
    let state = s.paused ? `${countFiles(s.files)}. Paused` : s.busy ? `${countFiles(s.files)} so far. Looking…` : countFiles(s.files);
    if (s.problem && !s.busy) state += `. ${s.files ? "Showing what was there before: " : ""}${s.problem}`;
    else if (s.skipped) state += `. ${s.skipped} couldn't be read`;
    return el("li", {}, el("span", { title: s.folder }, el("b", { textContent: s.name }), " ", el("small", { textContent: state })), pause, remove);
  }));
  if (shown.length) {
    const again = el("button", { type: "button", className: "quiet", textContent: "Look again" });
    again.onclick = () => attempt(again, async () => { await call("server-look", {}); await new Promise((done) => setTimeout(done, 700)); await refresh(); });
    $("#servers").append(el("li", {}, again));
  }
  const same = (a, b) => a.replace(/[\\/]+$/, "").toLowerCase() === b.replace(/[\\/]+$/, "").toLowerCase();
  $("#network").replaceChildren(...(places.network ?? []).filter((n) => !shown.some((s) => same(s.folder, n.path))).map((n) => {
    const button = el("button", { type: "button", title: n.path }, icon("drive"), n.name);
    button.onclick = () => showServer(button, n.path, n.name);
    return button;
  }));
}
const showServer = (button, folder, name = "") => attempt(button, async () => { await call("server-add", { folder, name }); await refresh(); });
onSubmit("#add-server", async (form, { folder }) => {
  await call("server-add", { folder: folder.trim().replace(/^"|"$/g, "") });
  form.reset();
  await refresh();
});

// Bringing in archives.
function drawArchives() {
  const list = places.archives ?? [];
  $("#archives").replaceChildren(...list.map((a) => {
    const size = sizeText(a.size) + (a.paths.length > 1 ? ` in ${a.paths.length} parts` : "");
    const button = el("button", { type: "button", title: a.name }, icon("archive"), a.site || a.name, el("small", { textContent: a.site ? `${size}, ${new Date(a.time).toLocaleDateString()}` : size }));
    button.onclick = () => bringIn(button, a.paths);
    return button;
  }));
  $("#archives-none").hidden = list.length > 0;
}
const bringIn = (button, paths) => attempt(button, async () => {
  await call("import", { paths });
  shown = "";
  await refresh();
});
onSubmit("#import-path", async (form, { path }) => {
  await call("import", { paths: [path.trim().replace(/^"|"$/g, "")] });
  form.reset();
  shown = "";
  await refresh();
});
$("#archives-again").onclick = (event) => attempt(event.target, async () => {
  places = await call("places?name=" + encodeURIComponent(page.status.name));
  drawArchives();
});

// drawImport shows how an import is going, then what it found.
function drawImport() {
  const { busy, imported } = backupState();
  const out = $("#import-result");
  for (const button of document.querySelectorAll("#archives button, #import-path button")) button.disabled = busy;
  if (busy) {
    out.textContent = "Working… You can keep using YourBook.";
    $("#import-problems").replaceChildren();
    return;
  }
  if (!imported) return void (out.textContent = "");
  if (imported.error) {
    out.textContent = "The import failed: " + imported.error;
  } else {
    const counts = Object.entries(kindNames).filter(([k]) => imported.counts?.[k]).map(([k, name]) => `${imported.counts[k]} ${imported.counts[k] === 1 && k !== "music" ? name.toLowerCase().replace(/s$/, "") : name.toLowerCase()}`);
    const old = imported.files - imported.new;
    out.textContent = `Brought in from ${imported.site}: ${counts.join(", ") || "no files to show"}.` + (old ? ` You already had ${old === 1 ? "1 of them" : old + " of them"}.` : "");
  }
  const more = imported.more ? [`and ${imported.more} more`] : [];
  $("#import-problems").replaceChildren(...[...imported.problems ?? [], ...more].map((p) => el("li", { textContent: p })));
}

// Servers at home: find them, sign in if needed, then pick a folder.
let signingIn = "";
function pickShare(server, { folders, password }) {
  signingIn = server.address;
  $("#server-signin").hidden = !password;
  $("#server-signin-name").textContent = server.name;
  const list = $("#servers-found");
  if (password) return;
  const shown = new Set((page.status.servers ?? []).map((s) => s.folder.toLowerCase()));
  list.replaceChildren(el("p", { textContent: folders?.length ? `Choose a folder on ${server.name}.` : `${server.name} shares no folders.` }), ...(folders ?? []).filter((f) => !shown.has(f.toLowerCase())).map((f) => {
    const button = el("button", { type: "button", textContent: f.split("\\").pop() });
    button.onclick = () => showServer(button, f, `${f.split("\\").pop()} on ${server.name}`.slice(0, 60)).then(() => button.remove());
    return button;
  }));
}
$("#server-find").onclick = (event) => attempt(event.target, async () => {
  $("#server-signin").hidden = true;
  const found = await call("server-find", {});
  $("#servers-found").replaceChildren(...found.map((s) => {
    const button = el("button", { type: "button" }, s.name, s.name === s.address ? "" : el("small", { textContent: s.address }));
    button.onclick = () => attempt(button, async () => pickShare(s, await call("server-shares", { server: s.address })));
    return button;
  }));
  if (!found.length) $("#servers-found").append(el("p", { textContent: "No servers were found. Check that they are on." }));
});
onSubmit("#server-signin", async (form, { user, password }) => {
  const name = $("#server-signin-name").textContent;
  const answer = await call("server-signin", { server: signingIn, user, password });
  form.reset();
  pickShare({ name, address: signingIn }, answer);
});
