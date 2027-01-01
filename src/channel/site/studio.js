"use strict";
// The studio, for the creator. On a server it asks for the studio key. On a
// box, the box already knows who is using it.
let now, numbers;
const base = location.pathname.startsWith("/studio/") ? "/api/channel/" : "studio/";
const cents = (typed) => {
  const n = Number(String(typed).replace(",", "."));
  if (!Number.isFinite(n) || n < 0) throw new Error("Write the price as a number, such as 4.99.");
  return Math.round(n * 100);
};
const plain = (amount) => (amount / 100).toFixed(2);

function button(text, action, className = "") {
  const b = el("button", { type: "button", className, textContent: text });
  b.onclick = () => attempt(b, action);
  return b;
}
const sure = (question, action) => async () => { if (confirm(question)) { await action(); await load(); } };

async function load() {
  try {
    [now, numbers] = await Promise.all([ask(base + "overview"), ask(base + "numbers")]);
  } catch (error) {
    if (error.status !== 401) throw error;
    $("#open").hidden = false;
    $("#studio").hidden = true;
    return;
  }
  $("#open").hidden = true;
  $("#studio").hidden = false;
  $("#name").textContent = now.name;
  $("#where").textContent = now.url || "Your friends can watch in their YourBook, under Watch.";
  $("#pay-part").hidden = !now.url;
  $("#pay-state").textContent = now.payments ? "Payments are on." : "Payments are off. Until you add a key, you can only hand out gift codes.";
  drawVideos();
  drawNumbers();
  drawMoney();
  drawCodes();
  drawNetwork();
}

const titles = (id) => now.videos.find((v) => v.id === id)?.title ?? "Removed video";
function drawVideos() {
  const words = { free: "Free", buy: "To buy", members: "Subscribers", either: "Subscribers or to buy" };
  $("#list").replaceChildren(...now.videos.map((v) => el("li", { className: "line" },
    el("span", { className: "grow" }, el("b", { textContent: v.title }), el("br"), el("span", { className: "small", textContent: [v.sponsor ? `Ad for ${v.sponsor}` : words[v.access], v.price ? plain(v.price) : "", clock(v.seconds), v.ready ? "" : "Not uploaded", v.hidden ? "Hidden" : ""].filter(Boolean).join(", ") })),
    button("Edit", () => edit(v)),
    button("Delete", sure(`Delete "${v.title}" for good?`, () => ask(base + "remove", { id: v.id })), "quiet danger"))));
  $("#reports").hidden = !now.reports.length;
  $("#report-list").replaceChildren(...now.reports.map((r) => el("li", { className: "line" }, el("span", { className: "grow text" }, el("b", { textContent: titles(r.video) }), `: ${r.why}`),
    button("Done", async () => { await ask(base + "report-done", { id: r.id }); await load(); }))));
}

function edit(v) {
  $("#playlists").replaceChildren(...[...new Set(now.videos.map((o) => o.playlist).filter(Boolean))].map((name) => el("option", { value: name })));
  const form = $("#edit");
  form.reset();
  form.hidden = false;
  form.elements.id.value = v?.id ?? "";
  $("#file-part").hidden = Boolean(v?.ready);
  if (v) {
    for (const name of ["title", "about", "access", "days", "spread", "keepDays", "sponsor", "link", "playlist"]) form.elements[name].value = v[name] ?? "";
    form.elements.price.value = v.price ? plain(v.price) : "";
    for (const name of ["ads", "networks", "hidden", "pick"]) form.elements[name].checked = v[name];
  }
  pricePart();
  form.scrollIntoView();
}
const pricePart = () => { $("#price-part").hidden = !["buy", "either"].includes($("#access").value); };
$("#access").onchange = pricePart;
$("#add").onclick = () => edit(null);
$("#edit-close").onclick = () => { $("#edit").hidden = true; };

onSubmit("#edit", async (values, form) => {
  const file = $("#file").files[0];
  if (!values.id && !file) throw new Error("Choose a video file.");
  const box = (name) => form.elements[name].checked;
  const v = await ask(base + "video", {
    id: values.id, title: values.title, about: values.about, access: values.access, price: $("#price-part").hidden ? 0 : cents(values.price),
    days: Number(values.days), ads: box("ads"), networks: box("networks"), hidden: box("hidden"), spread: values.spread, keepDays: Number(values.keepDays), playlist: values.playlist, pick: box("pick"), sponsor: values.sponsor, link: values.link,
  });
  form.elements.id.value = v.id; // trying again goes on with the same video
  if (file && !v.ready) {
    await upload(v.id, file);
    await ask(base + "finish", { id: v.id });
    await picture(v.id, file).catch(() => {}); // it also works without one
  }
  form.hidden = true;
  await load();
});

// upload sends a file in parts, and goes on where it stopped.
async function upload(id, file) {
  const bar = $("#progress");
  bar.hidden = false;
  try {
    let { have } = await ask(`${base}part?id=${id}&at=-1`, new Blob([]));
    for (let tries = 0; have < file.size;) {
      try {
        ({ have } = await ask(`${base}part?id=${id}&at=${have}`, file.slice(have, have + (8 << 20))));
        tries = 0;
      } catch (error) {
        if (++tries > 5) throw error;
        await new Promise((done) => setTimeout(done, 2000 * tries));
      }
      bar.value = have / file.size;
    }
  } finally {
    bar.hidden = true;
  }
}

// picture takes a still from the video, in this browser.
async function picture(id, file) {
  const video = el("video", { muted: true, preload: "auto", src: URL.createObjectURL(file) });
  const wait = (event) => new Promise((done, fail) => { video.addEventListener(event, done, { once: true }); video.addEventListener("error", fail, { once: true }); setTimeout(fail, 15000); });
  try {
    await wait("loadeddata");
    const seconds = Math.round(video.duration);
    const moved = wait("seeked");
    video.currentTime = Math.min(video.duration / 10, 20);
    await moved;
    const canvas = el("canvas", { width: 640, height: Math.round(640 * video.videoHeight / video.videoWidth) });
    canvas.getContext("2d").drawImage(video, 0, 0, canvas.width, canvas.height);
    const still = await new Promise((done) => canvas.toBlob(done, "image/jpeg", 0.8));
    await ask(`${base}thumb?id=${id}&seconds=${seconds}`, still);
  } finally {
    URL.revokeObjectURL(video.src);
  }
}

function table(root, head, rows) {
  root.replaceChildren(el("tr", {}, ...head.map((h) => el("th", { textContent: h }))), ...rows.map((r) => el("tr", {}, ...r.map((c) => el("td", { textContent: c })))));
  if (!rows.length) root.replaceChildren(el("tr", {}, el("td", { textContent: "Nothing yet." })));
}

function drawNumbers() {
  const months = Object.keys(numbers.months).sort().reverse();
  const chosen = $("#month").value || months[0];
  $("#month").replaceChildren(...months.map((m) => el("option", { value: m, textContent: m, selected: m === chosen })));
  const month = numbers.months[chosen] ?? { videos: {}, ads: {}, most: 0 };
  const counts = Object.entries(month.videos ?? {}).sort((a, b) => b[1].views - a[1].views);
  const sales = numbers.sales.filter((s) => s.at.startsWith(chosen));
  const income = sales.reduce((sum, s) => sum + s.amount, 0);
  const sum = (name) => counts.reduce((total, [, c]) => total + c[name], 0);
  const paying = (kind) => sales.filter((s) => s.kind === kind).length;
  $("#totals").replaceChildren(...[["Watching now", numbers.now], ["Views", sum("views")], ["Hours watched", (sum("watched") / 3600).toFixed(1)], ["Most at once", month.most], ["Income", money(income, now.currency)],
    ["New subscribers", paying("new")], ["Renewed", paying("renewed")], ["Cancelled", paying("cancelled")], ["Failed payments", paying("failed")]]
    .map(([name, value]) => el("div", { className: "box number" }, el("b", { textContent: value }), el("span", { textContent: name }))));
  table($("#t-videos"), ["Video", "Views", "Viewers", "Minutes", "Average watched", "Sent", "Sent by viewers"], counts.map(([id, c]) => {
    const length = now.videos.find((v) => v.id === id)?.seconds;
    return [numbers.names[id] ?? "Removed video", c.views, c.viewers, Math.round(c.watched / 60), length && c.views ? Math.min(100, Math.round(100 * c.watched / c.views / length)) + "%" : "", size(c.bytes), size(c.spread)];
  }));
  $("#stop").replaceChildren(...counts.slice(0, 10).map(([id, c]) => {
    const most = Math.max(1, c.reached[0]);
    return el("div", { className: "curve" }, el("span", { textContent: numbers.names[id] ?? "" }), ...c.reached.slice(0, 20).map((n, i) =>
      el("meter", { min: 0, max: most, value: n, title: `${Math.round(100 * n / most)}% still watching at ${i * 5}%` })));
  }));
  table($("#t-ads"), ["Ad", "Shown", "Completed", "Clicked"], Object.entries(month.ads ?? {}).map(([id, a]) => [numbers.names[id] ?? "", a.shown, a.completed, a.clicked]));
  const by = new Map();
  for (const s of sales.filter((o) => o.amount)) by.set(s.what, (by.get(s.what) ?? 0) + s.amount);
  const nameOf = (what) => what.startsWith("tier:") ? now.tiers.find((t) => "tier:" + t.id === what)?.name ?? "Old subscription" : titles(what.slice(6));
  table($("#t-money"), ["From", "Income"], [...by].map(([what, amount]) => [nameOf(what), money(amount, now.currency)]));
  for (const which of ["videos", "money", "ads"]) $("#csv-" + which).href = `${base}csv?which=${which}`;
}
const size = (bytes) => bytes > 1e9 ? (bytes / 1e9).toFixed(1) + " GB" : Math.round(bytes / 1e6) + " MB";
$("#month").onchange = drawNumbers;

function tierRow(t) {
  const field = (text, name, value, props = {}) => el("label", {}, text, el("input", { className: name, value, ...props }));
  const row = el("li", { className: "box row" }, field("Name", "t-name", t.name, { required: true, maxLength: 80 }), field("Price a month", "t-price", t.price ? plain(t.price) : "", { inputMode: "decimal", required: true }),
    field("Free days first", "t-trial", t.trial, { type: "number", min: 0, max: 365 }), el("label", { className: "check" }, el("input", { type: "checkbox", className: "t-noads", checked: t.noAds }), "Without ads"));
  row.dataset.id = t.id;
  row.append(button("Remove", async () => row.remove(), "quiet danger"));
  return row;
}
function drawMoney() {
  const form = $("#settings");
  if (form.contains(document.activeElement)) return; // don't wipe what is being typed
  for (const name of ["name", "about", "grace"]) form.elements[name].value = now[name];
  form.elements.currency.value = now.currency.toUpperCase();
  $("#tier-list").replaceChildren(...now.tiers.map(tierRow));
}
$("#tier-add").onclick = () => $("#tier-list").append(tierRow({ id: "", name: "", price: 0, trial: 0, noAds: false }));
onSubmit("#settings", async (v) => {
  const tiers = [...$("#tier-list").children].map((row) => ({ id: row.dataset.id, name: $(".t-name", row).value, price: cents($(".t-price", row).value), trial: Number($(".t-trial", row).value), noAds: $(".t-noads", row).checked }));
  await ask(base + "settings", { name: v.name, about: v.about, currency: v.currency, grace: Number(v.grace), tiers });
  document.activeElement?.blur();
  await load();
  notice("Saved.");
});
onSubmit("#stripe", async ({ key }, form) => { await ask(base + "stripe", { key }); form.reset(); await load(); notice(key ? "Payments are on." : "Payments are off."); });

function drawCodes() {
  $("#code-list").replaceChildren(...now.codes.map((c) => el("li", { className: "line box" }, el("img", { className: "qr", src: `${base}qr?id=${c.id}`, alt: `QR code for ${c.label}` }),
    el("span", { className: "grow" }, el("b", { textContent: c.label }), el("br"), el("span", { className: "small", textContent: [`${c.scans} scans`, `${c.buyers} buyers`, money(c.income, now.currency), c.discount && `${c.discount}% off`, c.trial && `${c.trial} free days`, !c.until.startsWith("0001-") && `until ${day(c.until)}`, c.off && "Off"].filter(Boolean).join(", ") }), el("br"), el("span", { className: "small", textContent: `${now.url}/c/${c.id}` })),
    el("a", { className: "button", href: `${base}qr?id=${c.id}&save`, textContent: "Download" }),
    button(c.off ? "Turn on" : "Turn off", async () => { await ask(base + "code", { ...c, off: !c.off }); await load(); }))));
  $("#g-what").replaceChildren(...now.tiers.map((t) => el("option", { value: "tier:" + t.id, textContent: t.name })), ...now.videos.filter((v) => !v.sponsor && v.access !== "free").map((v) => el("option", { value: "video:" + v.id, textContent: v.title })));
  $("#gift-list").replaceChildren(...now.tickets.toReversed().map((t) => el("li", {}, el("code", { textContent: t.code }), ` ${t.note}${t.taken ? " (used)" : ""}`)));
}
onSubmit("#code", async (v, form) => {
  await ask(base + "code", { id: "", label: v.label, discount: Number(v.discount), trial: Number(v.trial), limit: Number(v.limit), until: v.until ? new Date(v.until + "T23:59:59").toISOString() : "0001-01-01T00:00:00Z" });
  form.reset();
  await load();
});
onSubmit("#gift", async (v, form) => { const { code } = await ask(base + "ticket", { what: v.what, days: Number(v.days), note: v.note }); form.reset(); await load(); notice(`Gift code: ${code}`); });

function drawNetwork() {
  $("#joined").replaceChildren(...now.networks.map((n) => el("li", { className: "line" }, el("span", { className: "grow" }, el("b", { textContent: n.name }), el("br"), el("span", { className: "small", textContent: n.agreed ? `You agreed: ${n.agreed}` : "You have not agreed to a split yet" })),
    button("Agree to its split", sure(`Agree to how ${n.name} divides its income now?`, () => ask(base + "network-agree", { id: n.id }))),
    button("Leave", sure(`Leave ${n.name}?`, () => ask(base + "network-leave", { id: n.id })), "quiet danger"))));
  $("#members").replaceChildren(...now.members.map((m) => el("li", { className: "line" }, el("span", { className: "grow" }, el("b", { textContent: m.name }), el("br"), el("span", { className: "small", textContent: m.problem || `${m.videos?.length ?? 0} videos` })),
    button("Remove", sure(`Remove ${m.name}?`, () => ask(base + "member-remove", { id: m.id })), "quiet danger"))));
  $("#split-part").hidden = !now.members.length;
  $("#split-now").textContent = `Now: ${now.terms.split}.` + (now.terms.proposed ? ` Proposed: ${now.terms.proposed}. It starts once every member agreed.` : "");
  $("#shares").replaceChildren(...Object.entries(numbers.shares).sort().reverse().map(([month, list]) => {
    const t = el("table");
    table(t, [month, "Hours watched", "Owed"], list.map((s) => [s.name, (s.seconds / 3600).toFixed(1), money(s.amount, now.currency)]));
    return t;
  }));
}
onSubmit("#join", async ({ url }, form) => { await ask(base + "network-join", { url }); form.reset(); await load(); });
onSubmit("#member", async ({ url }, form) => { await ask(base + "member-add", { url }); form.reset(); await load(); });
onSubmit("#split", async ({ byTime }) => { await ask(base + "split", { byTime: Number(byTime) }); await load(); });

async function openWith(key) {
  const response = await fetch(base + "open", { method: "POST", headers: { "X-Studio-Key": key } });
  if (!response.ok) throw new Error((await response.json()).error);
}
onSubmit("#open", async ({ key }, form) => { await openWith(key.trim()); form.reset(); await load(); });
attempt(null, async () => {
  const key = new URLSearchParams(location.hash.slice(1)).get("key");
  if (key) {
    history.replaceState(null, "", location.pathname);
    await openWith(key);
  }
  await load();
  setInterval(() => { if (now && !document.hidden && $("#edit").hidden) load().catch(() => {}); }, 30000);
});
