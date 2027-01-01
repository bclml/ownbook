"use strict";
// The page for viewers. A network shows its members' videos beside its own.
let channel, mine, playing = null, offer = null;
const steps = 20;

const forever = (time) => !time || time.startsWith("0001-");
const allVideos = () => [
  ...channel.videos.map((v) => ({ ...v, from: null })),
  ...channel.members.flatMap((m) => (m.videos ?? []).map((v) => ({ ...v, from: m }))),
].sort((a, b) => b.added.localeCompare(a.added));

async function load() {
  [channel, mine] = await Promise.all([signed("api/channel"), ask("api/me")]);
  document.title = channel.name;
  $("#name").textContent = channel.name;
  $("#about").textContent = channel.about;
  $("#secret").value = mine.secret;
  drawTiers();
  drawVideos();
  $("#subs").replaceChildren(...mine.subs.map((s) => {
    const row = el("li", {}, `${tierName(s.tier)}${forever(s.until) ? "" : s.ends ? `, ends ${day(s.until)}` : ""} `);
    if (s.paid && !s.ends) {
      const stop = el("button", { type: "button", className: "quiet", textContent: "Cancel subscription" });
      stop.onclick = () => { if (confirm("Cancel? You can watch until the end of the time you paid for.")) attempt(stop, async () => { await ask("api/cancel", { tier: s.tier }); await load(); }); };
      row.append(stop);
    }
    return row;
  }));
}
const tierName = (id) => channel.tiers.find((t) => t.id === id)?.name ?? "Subscription";
const reduced = (price) => offer ? price - Math.floor(price * offer.discount / 100) : price;

function buyButton(what, text) {
  const button = el("button", { type: "button", className: "go", textContent: text });
  button.onclick = () => attempt(button, async () => {
    const { url } = await ask("api/buy", { what, code: offer?.id ?? "" });
    location.href = url;
  });
  return button;
}

function drawTiers() {
  const subscribed = new Set(mine.subs.map((s) => s.tier));
  $("#tiers").replaceChildren(...channel.tiers.map((t) => {
    const box = el("div", { className: "box" }, el("b", { textContent: t.name }), el("p", { textContent: `${money(reduced(t.price), channel.currency)} a month${t.noAds ? ", without ads" : ""}` }));
    const trial = Math.max(t.trial, offer?.trial ?? 0);
    if (trial) box.append(el("p", { className: "small", textContent: `First ${trial} days free` }));
    if (subscribed.has(t.id)) box.append(el("p", { className: "good", textContent: "You have this" }));
    else if (channel.sells) box.append(buyButton("tier:" + t.id, "Subscribe"));
    else box.append(el("p", { className: "small", textContent: "Ask the creator for a code." }));
    return box;
  }));
}

function drawVideos() {
  const words = $("#find").value.toLowerCase();
  const all = allVideos(), lists = [...new Set(all.map((v) => v.playlist).filter(Boolean))].sort();
  const pick = $("#playlist"), chosen = pick.value;
  $("#playlist-box").hidden = !lists.length;
  pick.replaceChildren(el("option", { value: "", textContent: "All" }), ...lists.map((name) => el("option", { value: name, textContent: name })));
  pick.value = lists.includes(chosen) ? chosen : "";
  const picks = words || pick.value ? [] : all.filter((v) => v.pick).slice(0, 12);
  $("#picks-title").hidden = $("#all-title").hidden = !picks.length;
  $("#picks").replaceChildren(...picks.map(videoCard));
  const list = all.filter((v) => (!pick.value || v.playlist === pick.value) && (v.title + " " + v.about + " " + (v.from?.name ?? "")).toLowerCase().includes(words));
  $("#none").hidden = list.length > 0;
  $("#videos").replaceChildren(...list.map(videoCard));
}
function videoCard(v) {
    const button = el("button", { type: "button", className: "video" });
    const where = v.from ? v.from.url + "/" : "";
    // A member's picture is on their own channel, so it can't be shown here.
    if (v.thumb && !v.from) button.append(el("img", { src: where + "api/thumb?id=" + v.id, alt: "", loading: "lazy" }));
    else button.append(el("span", { className: "blank" }));
    button.append(el("b", { textContent: v.title }), el("span", { className: "small", textContent: [v.from?.name, clock(v.seconds), label(v)].filter(Boolean).join(", ") }));
    button.onclick = () => attempt(button, () => v.from ? visit(v) : show(v.id));
    return el("li", {}, button);
}

// drawNext suggests videos with the same words or creator. It is worked out
// here in the browser, from nothing but the video being watched.
function drawNext(now) {
  const words = (v) => new Set(`${v.title} ${v.about}`.toLowerCase().match(/[\p{L}\p{N}]{4,}/gu) ?? []);
  const ours = words(now);
  const score = (v) => [...words(v)].filter((w) => ours.has(w)).length * 2 + (v.from ? 0 : 1);
  const list = allVideos().filter((v) => v.from || v.id !== now.id).map((v) => [score(v), v]).sort((a, b) => b[0] - a[0]).slice(0, 6);
  $("#next-title").hidden = !list.length;
  $("#next").replaceChildren(...list.map(([, v]) => videoCard(v)));
}
const label = (v) => v.access === "free" ? "Free" : !v.from && mine.videos.includes(v.id) ? "Yours to watch" : v.price ? money(reduced(v.price), channel.currency) : "Subscribers";

// visit opens a member's video on the member's own channel. A subscriber of
// this network takes a pass along, in the part of the address that is never
// sent over the network.
async function visit(v) {
  const extra = new URLSearchParams({ v: v.id });
  if (mine.subs.length && v.access !== "free") {
    const pass = await ask("api/pass-for", { member: v.from.id });
    extra.set("network", pass.network);
    extra.set("pass", pass.pass);
  }
  location.href = v.from.url + "/#" + extra;
}

async function show(id) {
  const v = channel.videos.find((o) => o.id === id);
  if (!v) throw new Error("That video is no longer here.");
  stopPlaying();
  $("#browse").hidden = true;
  $("#player").hidden = false;
  $("#title").textContent = v.title;
  $("#description").textContent = v.about;
  history.replaceState(null, "", "#" + new URLSearchParams({ v: id }));
  drawNext(v);
  const allowed = mine.videos.includes(id);
  $("#screen").hidden = !allowed;
  $("#locked").hidden = allowed;
  if (!allowed) {
    const ways = [];
    if (channel.sells && v.price) ways.push(buyButton("video:" + id, `${v.days ? `Watch for ${v.days} days` : "Buy"}: ${money(reduced(v.price), channel.currency)}`));
    $("#locked-why").textContent = v.access === "buy" ? "Buy this video to watch it." : v.access === "members" ? "This video is for subscribers." : "Buy this video or subscribe to watch it.";
    if (v.access !== "buy") { const all = el("button", { type: "button", textContent: "See subscriptions" }); all.onclick = browse; ways.push(all); }
    $("#locked-ways").replaceChildren(...ways);
    return;
  }
  playing = { v, view: crypto.randomUUID(), seconds: 0, reached: 0, last: null, ad: null };
  const now = playing, ad = await ask("api/ad?video=" + id).catch(() => null); // without an ad it plays too
  if (playing !== now) return; // went back, or chose another
  if (ad) playAd(ad); else playVideo();
}

const report = (extra) => playing && ask("api/seen", { view: playing.view, video: playing.v.id, seconds: 0, reached: 0, ...extra }).catch(() => {});

function playAd(ad) {
  const now = playing;
  now.ad = ad;
  const video = $("#video");
  $("#ad-bar").hidden = false;
  $("#ad-text").textContent = `Sponsor: ${ad.sponsor}`;
  $("#ad-link").hidden = !ad.link;
  $("#ad-link").href = ad.link || "#";
  $("#ad-link").onclick = () => report({ ad: ad.id, event: "clicked" });
  video.controls = false;
  video.src = "api/watch?id=" + ad.id;
  video.onplaying = () => { report({ ad: ad.id, event: "shown" }); video.onplaying = null; };
  video.onended = () => { report({ ad: ad.id, event: "completed" }); if (playing === now) playVideo(); };
  video.onerror = () => { if (playing === now) playVideo(); };
  // Some browsers don't start sound by themselves.
  video.play().catch(() => { video.controls = true; });
}

function playVideo() {
  const now = playing, video = $("#video");
  now.ad = null;
  $("#ad-bar").hidden = true;
  video.controls = true;
  video.onended = video.onplaying = null;
  video.onerror = () => notice("This video can't be played right now.");
  video.src = "api/watch?id=" + now.v.id;
  video.play().catch(() => {});
}
$("#video").ontimeupdate = () => {
  const video = $("#video");
  if (!playing || playing.ad) return;
  const at = performance.now();
  if (playing.last !== null && !video.paused) playing.seconds += Math.min(1, (at - playing.last) / 1000);
  playing.last = at;
  if (video.duration > 0) playing.reached = Math.max(playing.reached, video.ended ? steps : Math.min(steps - 1, Math.floor(video.currentTime / video.duration * steps)));
};
function sendProgress() {
  if (!playing || playing.ad || (!playing.seconds && !playing.reached)) return;
  report({ seconds: Math.round(playing.seconds), reached: playing.reached });
  playing.seconds = 0;
}
setInterval(sendProgress, 10000);

function stopPlaying() {
  sendProgress();
  playing = null;
  const video = $("#video");
  video.onerror = null;
  video.removeAttribute("src");
  video.load();
}
function browse() {
  stopPlaying();
  $("#player").hidden = true;
  $("#browse").hidden = false;
  history.replaceState(null, "", location.pathname);
}
$("#back").onclick = browse;
$("#find").oninput = drawVideos;
$("#copy").onclick = async () => { await navigator.clipboard.writeText($("#secret").value); notice("Copied."); };
onSubmit("#ticket", async ({ code }, form) => { await ask("api/ticket", { code }); form.reset(); await load(); notice("Done. Enjoy."); });
onSubmit("#enter", async ({ secret }, form) => { await ask("api/me", { secret }); form.reset(); await load(); notice("This device now has the same access."); });
onSubmit("#report", async ({ why }, form) => { if (playing || $("#title").textContent) await ask("api/report", { video: new URLSearchParams(location.hash.slice(1)).get("v"), why }); form.reset(); notice("Thank you. The creator will see this."); });

attempt(null, async () => {
  const query = new URLSearchParams(location.search), extra = new URLSearchParams(location.hash.slice(1));
  history.replaceState(null, "", location.pathname);
  if (extra.has("viewer")) await ask("api/me", { secret: extra.get("viewer") });
  await ask("api/me"); // makes sure there is a key
  if (extra.has("pass")) await ask("api/pass", { network: extra.get("network"), pass: extra.get("pass") });
  if (query.has("code")) {
    offer = await signed("api/code?id=" + encodeURIComponent(query.get("code"))).catch((error) => { notice(error.message); return null; });
    $("#offer").hidden = !offer || !(offer.discount || offer.trial);
    if (offer) $("#offer").textContent = [offer.discount && `${offer.discount}% off`, offer.trial && `${offer.trial} days free`].filter(Boolean).join(" and ") + " with this code.";
  }
  await load();
  if (query.get("paid") === "yes") notice("Thank you. You can watch now.");
  if (query.get("paid") === "wait") notice("The payment is still being confirmed. Reload this page in a few minutes.");
  if (extra.has("v")) await show(extra.get("v"));
});
$("#playlist").onchange = drawVideos;
