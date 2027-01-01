"use strict";
// Changing PDFs, and giving many files another kind. The originals stay as they
// are; what comes out is a new file in the library.

let pdfNow = null; // { item, info, parts, marks, page, picture }
const isPDF = (item) => item.kind === "document" && /\.pdf$/i.test(item.name);

async function openPDF(item) {
  const info = await call("pdf", { id: item.id });
  pdfNow = { item, info, parts: [{ id: item.id, name: item.name, pages: "" }], marks: [], page: 0, picture: null };
  $("#viewer").close();
  $("#pdf-title").textContent = item.name;
  $("#pdf-form").reset();
  $("#pdf-form").elements.name.value = item.name.replace(/\.pdf$/i, "") + " changed";
  $("#pdf-fields").replaceChildren(...info.fields.map((f) => {
    let input;
    if (f.kind === "tick" && (f.choices ?? []).length < 2) input = el("input", { type: "checkbox", checked: Boolean(f.value), value: f.choices?.[0] ?? "Yes" });
    else if (f.choices?.length) { input = el("select", {}, el("option", { value: "" }), ...f.choices.map((c) => el("option", { value: c, textContent: c }))); input.value = f.value; }
    else input = el("input", { value: f.value, maxLength: 4000 });
    input.dataset.field = f.name;
    return el("label", { className: input.type === "checkbox" ? "tick" : "" }, input.type === "checkbox" ? input : "", f.name.split(".").pop(), input.type === "checkbox" ? "" : input);
  }));
  $("#pdf-fill").hidden = !info.fields.length;
  drawPDFParts();
  await showPDFPage(0);
  $("#pdf").showModal();
}

function drawPDFParts() {
  $("#pdf-parts").replaceChildren(...pdfNow.parts.map((p, n) => {
    const pages = el("input", { value: p.pages, placeholder: "All pages", ariaLabel: `Pages of ${p.name}`, maxLength: 200 });
    pages.oninput = () => { p.pages = pages.value; };
    const out = el("button", { type: "button", className: "quiet", textContent: "Take out", hidden: n === 0 });
    out.onclick = () => { pdfNow.parts.splice(n, 1); drawPDFParts(); };
    return el("li", {}, el("span", { className: "grow", textContent: p.name }), pages, out);
  }));
}
$("#pdf-more").oninput = (event) => attempt(null, async () => {
  const words = event.target.value.trim();
  const found = words ? (await call("library?" + new URLSearchParams({ kind: "document", words, limit: 60 }))).items.filter(isPDF).slice(0, 12) : [];
  $("#pdf-found").replaceChildren(...found.map((i) => {
    const b = el("button", { type: "button", className: "row-link", textContent: i.name });
    b.onclick = () => { pdfNow.parts.push({ id: i.id, name: i.name, pages: "" }); drawPDFParts(); $("#pdf-more").value = ""; $("#pdf-found").replaceChildren(); };
    return el("li", {}, b);
  }));
});

// The page is drawn on a canvas, with what will be put on it.
async function showPDFPage(n) {
  const p = pdfNow;
  const at = p.page = Math.max(0, Math.min(p.info.pages - 1, n));
  p.picture = null;
  if (p.info.shows) {
    const image = new Image();
    image.src = "/api/pdf-page?" + new URLSearchParams({ id: p.item.id, page: p.page });
    await image.decode().then(() => { if (p.page === at) p.picture = image; }).catch(() => {});
    if (p.page !== at) return; // turned on meanwhile
  }
  if (pdfNow === p) drawPDFPage();
}
function drawPDFPage(extra) {
  const p = pdfNow, canvas = $("#pdf-page"), draw = canvas.getContext("2d");
  canvas.width = p.picture?.naturalWidth ?? 850;
  canvas.height = p.picture?.naturalHeight ?? 1100;
  draw.fillStyle = "#fff";
  draw.fillRect(0, 0, canvas.width, canvas.height);
  if (p.picture) draw.drawImage(p.picture, 0, 0);
  for (const m of [...p.marks.filter((m) => m.page === p.page), ...(extra ? [extra] : [])]) {
    const x = m.x * canvas.width, y = m.y * canvas.height, w = m.width * canvas.width, h = m.height * canvas.height;
    draw.globalAlpha = m.kind === "highlight" ? 0.4 : 1;
    draw.fillStyle = m.kind === "highlight" ? "#ffe94d" : "#000";
    draw.strokeStyle = m.kind === "box" ? "#d81b1b" : "#3b82f6";
    draw.lineWidth = 2;
    if (m.kind === "highlight") draw.fillRect(x, y, w, h);
    else if (m.kind === "text") { const size = m.size * canvas.height / 792; draw.font = `${size}px Helvetica, Arial, sans-serif`; m.text.split("\n").forEach((line, i) => draw.fillText(line, x, y + size * (0.95 + 1.2 * i))); }
    else { draw.strokeRect(x, y, w, h); if (m.kind === "picture") { draw.font = "18px sans-serif"; draw.fillText("Signature", x + 6, y + 22); } }
    draw.globalAlpha = 1;
  }
  $("#pdf-where").textContent = `Page ${p.page + 1} of ${p.info.pages}${p.picture ? "" : ". This box can't draw the page, because the free program Poppler isn't installed. You can still place things on it"}`;
  $("#pdf-undo").disabled = !p.marks.length;
}
$("#pdf-back").onclick = () => showPDFPage(pdfNow.page - 1);
$("#pdf-next").onclick = () => showPDFPage(pdfNow.page + 1);
$("#pdf-undo").onclick = () => { pdfNow.marks.pop(); drawPDFPage(); };

let dragFrom = null;
const placeOn = (event) => { const r = $("#pdf-page").getBoundingClientRect(); return { x: Math.max(0, Math.min(1, (event.clientX - r.left) / r.width)), y: Math.max(0, Math.min(1, (event.clientY - r.top) / r.height)) }; };
const draggedMark = (to) => ({ page: pdfNow.page, kind: $("#pdf-tool").value, x: Math.min(dragFrom.x, to.x), y: Math.min(dragFrom.y, to.y), width: Math.abs(to.x - dragFrom.x), height: Math.abs(to.y - dragFrom.y) });
$("#pdf-page").onpointerdown = (event) => { dragFrom = placeOn(event); event.target.setPointerCapture(event.pointerId); };
$("#pdf-page").onpointermove = (event) => { if (dragFrom && $("#pdf-tool").value !== "text") drawPDFPage(draggedMark(placeOn(event))); };
$("#pdf-page").onpointercancel = () => { dragFrom = null; drawPDFPage(); };
$("#pdf-page").onpointerup = (event) => attempt(null, async () => {
  if (!dragFrom) return;
  const m = draggedMark(placeOn(event));
  dragFrom = null;
  if (m.kind === "text") {
    const text = prompt("What should it say?", "");
    if (text) pdfNow.marks.push({ ...m, width: 0, height: 0, text, size: Number($("#pdf-size").value) || 12 });
  } else {
    if (m.width < 0.01 || m.height < 0.004) {
      if (m.kind !== "picture") return drawPDFPage();
      Object.assign(m, { width: Math.min(0.28, 1 - m.x), height: Math.min(0.06, 1 - m.y) });
    }
    if (m.kind === "picture" && !pdfNow.info.signed) { await drawSignature(); if (!pdfNow.info.signed) return drawPDFPage(); }
    pdfNow.marks.push(m);
  }
  drawPDFPage();
});

// drawSignature lets someone sign with a finger, pen or mouse.
function drawSignature() {
  const pad = $("#sign-pad"), draw = pad.getContext("2d");
  let last = null, inked = false;
  draw.clearRect(0, 0, pad.width, pad.height);
  draw.lineWidth = 4;
  draw.lineCap = "round";
  draw.strokeStyle = "#10204a";
  const at = (event) => { const r = pad.getBoundingClientRect(); return [(event.clientX - r.left) * pad.width / r.width, (event.clientY - r.top) * pad.height / r.height]; };
  pad.onpointerdown = (event) => { last = at(event); pad.setPointerCapture(event.pointerId); };
  pad.onpointermove = (event) => { if (!last) return; const to = at(event); draw.beginPath(); draw.moveTo(...last); draw.lineTo(...to); draw.stroke(); last = to; inked = true; };
  pad.onpointerup = () => { last = null; };
  $("#sign").showModal();
  return new Promise((resolve) => {
    $("#sign").onclose = resolve;
    $("#sign-close").onclick = () => $("#sign").close();
    $("#sign-again").onclick = () => { draw.clearRect(0, 0, pad.width, pad.height); inked = false; };
    $("#sign-save").onclick = (event) => attempt(event.target, async () => {
      if (!inked) throw new Error("Sign in the box first.");
      await call("pdf-sign", { picture: pad.toDataURL("image/png").split(",")[1] });
      if (pdfNow) pdfNow.info.signed = true;
      $("#sign").close();
    });
  });
}
$("#pdf-sign").onclick = () => drawSignature();

onSubmit("#pdf-form", async (form, { name, turn }) => {
  const fill = {};
  for (const input of document.querySelectorAll("#pdf-fields [data-field]")) fill[input.dataset.field] = input.type === "checkbox" ? (input.checked ? input.value : "") : input.value;
  const { id } = await call("pdf-make", { parts: pdfNow.parts.map(({ id, pages }) => ({ id, pages })), turn: Number(turn), fill, marks: pdfNow.marks, name });
  $("#pdf").close();
  notice("The new PDF is in your library.");
  await loadShelf();
  open(fileAddress({ id }), "_blank", "noopener");
});
$("#pdf-close").onclick = () => $("#pdf").close();

// Many files at once: everything that the library shows now.
const manyKinds = { video: ["mp4", "mp3"], music: ["mp3", "m4a", "wav"], photo: ["jpg", "png"] };
function drawMany() {
  const kinds = manyKinds[shelf.kind];
  $("#many").hidden = !shelf.total || !kinds && isYoung();
  $("#many-guest").hidden = isYoung();
  $("#many-kinds").hidden = !kinds;
  if (!kinds) return;
  $("#many-to").replaceChildren(...kinds.map((k) => el("option", { value: k, textContent: k.toUpperCase() })));
  $("#many-go").textContent = `Make copies of all ${shelf.total}`;
}
$("#many-go").onclick = (event) => attempt(event.target, async () => {
  const to = $("#many-to").value, ids = [];
  for (let skip = 0; ids.length < Math.min(shelf.total, 2000); skip += 500) {
    const { items } = await call("library?" + new URLSearchParams({ kind: shelf.kind, words: shelf.words, album: shelf.album, from: shelf.from, skip, limit: 500 }));
    if (!items.length) break;
    ids.push(...items.filter((i) => !i.name.toLowerCase().endsWith("." + to)).map((i) => i.id));
  }
  if (!ids.length) throw new Error("They all are that kind already.");
  if (!confirm(`Make ${ids.length} new files? The originals stay. This needs room, and can take hours for videos.`)) return;
  await call("library-batch", { ids: ids.slice(0, 2000), to });
  await followMany();
});
async function followMany(stop = false) {
  const n = await call("library-batch-now", { stop });
  $("#many-state").textContent = !n.all ? "" : `${n.busy ? "Working" : "Finished"}: ${n.done} of ${n.all}${n.problems ? `. ${n.problems} didn't work: ${n.last}` : ""}`;
  $("#many-stop").hidden = !n.busy;
  if (n.busy && roomNow() === "library") setTimeout(() => followMany().catch(() => {}), 2000);
}
$("#many-stop").onclick = (event) => attempt(event.target, () => followMany(true));

// Links for people without YourBook. They work at home in any browser, and
// everywhere else in Tor Browser, because there is no central server.
const isYoung = () => Boolean(page.people.find((p) => p.id === page.person)?.adult);
let guestItems = [];
function guestFor(items) {
  guestItems = items;
  $("#guest-form").reset();
  $("#guest-form").hidden = false;
  $("#guest-made").hidden = true;
  $("#guest-what").textContent = `${countFiles(items.length)}. Photos and videos go without the place where they were taken. Your box must be on when someone looks, and anyone with the link can look.`;
  $("#guest").showModal();
}
function guestWays(l) {
  const way = (title, address, note) => {
    const box = el("div", {}, el("b", { textContent: title }), el("p", { className: "small", textContent: note }));
    if (!address) return box;
    const copy = el("button", { type: "button", textContent: "Copy" });
    copy.onclick = () => attempt(copy, async () => { if (!await copyText(address)) throw new Error("Select the link and copy it."); notice("Copied."); });
    box.append(el("input", { readOnly: true, value: address, ariaLabel: title }), copy);
    return box;
  };
  return [way("On your home network", l.home, l.home ? "For a visitor on your Wi-Fi, in any browser." : "This computer has no home network now."),
    way("From anywhere", l.tor, l.tor ? "They open it in Tor Browser, which is free, from torproject.org. It can take a minute the first time." : "This needs the free Tor program next to YourBook.")];
}
onSubmit("#guest-form", async (form, { title, hours }) => {
  const link = await call("guest-link", { ids: guestItems.map((i) => i.id), title, hours: Number(hours) });
  form.hidden = true;
  $("#guest-made").replaceChildren(...guestWays(link));
  $("#guest-made").hidden = false;
  await loadGuests();
});
$("#guest-close").onclick = () => $("#guest").close();
$("#many-guest").onclick = (event) => attempt(event.target, async () => {
  if (shelf.total > 200) throw new Error("A link can hold 200 files. Choose an album, or search first.");
  guestFor((await call("library?" + new URLSearchParams({ kind: shelf.kind, words: shelf.words, album: shelf.album, from: shelf.from, limit: 200 }))).items);
});
async function loadGuests() {
  const links = await call("guests", {});
  $("#guest-links").hidden = !links.length;
  $("#guest-list").replaceChildren(...links.map((l) => {
    const stop = el("button", { type: "button", className: "quiet danger", textContent: "Stop it now" });
    stop.onclick = () => attempt(stop, async () => { await call("guest-stop", { id: l.id }); await loadGuests(); });
    return el("li", {}, el("details", {}, el("summary", { textContent: `${l.title}, ${countFiles(l.files.length)}, until ${new Date(l.until).toLocaleString()}, opened ${l.opened} times` }), ...guestWays(l), stop));
  }));
}

// Adding files from any browser, one after the other.
$("#shelf-add").onclick = () => $("#shelf-files").click();
$("#shelf-files").onchange = (event) => attempt($("#shelf-add"), async () => {
  const files = [...event.target.files];
  try {
    for (const [n, file] of files.entries()) {
      $("#many-state").textContent = `Adding ${n + 1} of ${files.length}: ${file.name}`;
      const answer = await fetch("/api/library/add?" + new URLSearchParams({ name: file.name }), { method: "POST", body: file });
      if (!answer.ok) throw new Error((await answer.json()).error);
    }
  } finally {
    $("#many-state").textContent = "";
    event.target.value = "";
  }
  await loadShelf();
  notice(`${countFiles(files.length)} added.`);
});
