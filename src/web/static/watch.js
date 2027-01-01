"use strict";
// Watch: creators' channels. Videos play through this box, which fetches them
// from friends' boxes and from the channel.
let watching = null; // what the box knows, see View in src/watch
let watchOpen = null; // { channel, video }
let watchNow = null; // the viewing that is being counted
const watchSteps = 20;

async function loadWatch() {
  watching = await call("watch-list");
  drawWatch();
}
const channelOf = (id) => watching.channels.find((c) => c.id === id);
const price = (cents, currency) => new Intl.NumberFormat([], { style: "currency", currency: currency.toUpperCase() }).format(cents / 100);
const lengthText = (s) => s ? `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}` : "";

function drawWatch() {
  if (!watching) return;
  const videos = watching.channels.filter((c) => !c.quiet).flatMap((c) => c.listing.videos.map((v) => ({ c, v }))).sort((a, b) => b.v.added.localeCompare(a.v.added));
  $("#watch-none").hidden = videos.length > 0;
  $("#watch-videos").replaceChildren(...videos.slice(0, 200).map(({ c, v }) => {
    const button = el("button", { type: "button", className: "film" });
    button.append(v.thumb ? el("img", { loading: "lazy", alt: "", src: "/api/watch-thumb?" + new URLSearchParams({ channel: c.id, video: v.id }) }) : el("span", { className: "blank" }, icon("watch")));
    const may = (c.mine.videos ?? []).includes(v.id);
    button.append(el("b", { textContent: v.title }), el("span", { className: "small", textContent: [c.listing.name, lengthText(v.seconds), v.access === "free" ? "" : may ? "Yours to watch" : v.price ? price(v.price, c.listing.currency) : "Subscribers"].filter(Boolean).join(", ") }));
    button.onclick = () => attempt(button, () => openFilm(c.id, v.id));
    return el("li", {}, button);
  }));
  const films = $("#watch-videos");
  for (let at = 12, n = 0; at < films.children.length && page.sponsors.length; at += 13, n++) films.insertBefore(sponsorCard("watch", n, "li"), films.children[at]);
  $("#watch-channels").replaceChildren(...watching.channels.map((c) => {
    const row = el("li", { className: "friend" }, face(c.id, c.listing.name), el("div", { className: "grow" }, el("span", { className: "name", textContent: c.listing.name }), el("br"),
      el("span", { className: "small", textContent: c.problem || (c.quiet ? "From a shared video" : `${c.listing.videos.length} videos`) })));
    const stop = el("button", { type: "button", className: "quiet danger", textContent: c.quiet ? "Forget" : "Unfollow" });
    const paid = (c.mine.subs ?? []).length || c.listing.videos.some((v) => v.access !== "free" && (c.mine.videos ?? []).includes(v.id));
    stop.onclick = () => {
      if (confirm(paid ? `You have paid access to ${c.listing.name}. It is lost if you go on, and a subscription keeps running until you cancel it on the channel's page. Go on?` : `Stop following ${c.listing.name}?`)) attempt(stop, async () => { await call("watch-unfollow", { channel: c.id }); await loadWatch(); });
    };
    if (!c.address.startsWith("friend:")) {
      const visit = el("button", { type: "button", textContent: "Open page" });
      visit.onclick = () => attempt(visit, () => openPage(c.id, ""));
      row.append(visit);
    }
    row.append(stop);
    return row;
  }));
  const friendsToAdd = page.friends.filter((f) => !watching.channels.some((c) => c.address === "friend:" + f.id));
  $("#watch-friends").replaceChildren(...friendsToAdd.map((f) => {
    const button = el("button", { type: "button" }, faceOf(f.id), f.name);
    button.onclick = () => attempt(button, async () => {
      try {
        await call("watch-follow", { address: "friend:" + f.id });
      } catch {
        throw new Error(`${f.name} has no channel, or can't be reached right now.`);
      }
      await loadWatch();
    });
    return el("li", {}, button);
  }));
  $("#watch-friends-part").hidden = !friendsToAdd.length;
  const form = $("#watch-settings");
  if (!form.contains(document.activeElement)) {
    for (const name of ["keep", "space", "speed"]) form.elements[name].value = watching.settings[name];
    form.elements.help.checked = watching.settings.help;
  }
  $("#watch-copies").replaceChildren(...watching.copies.map((c) => {
    const keep = el("select", { ariaLabel: `How long to keep ${c.title}` }, el("option", { value: "", textContent: neverHappened(c.until) ? "Kept until you remove it" : `Until ${new Date(c.until).toLocaleDateString()}` }),
      ...[["3", "A few days"], ["21", "A few weeks"], ["-1", "Until I remove it"], ["0", "Remove now"]].map(([value, textContent]) => el("option", { value, textContent })));
    keep.onchange = () => attempt(keep, async () => { await call("watch-keep", { list: c.list, days: Number(keep.value) }); await loadWatch(); });
    return el("li", { className: "friend" }, el("span", { className: "grow" }, c.title, el("br"), el("span", { className: "small", textContent: sizeText(c.bytes) })), keep);
  }));
  $("#channel-none").hidden = watching.own;
  $("#channel-own").hidden = !watching.own;
}

// Chapters come from lines in the description that start with a time, such as
// "1:30 How to begin", as people know it from other sites.
function drawChapters(v) {
  const all = [...v.about.matchAll(/^\s*\(?((?:\d{1,2}:)?\d{1,2}:\d{2})\)?[\s\-–:]+(.{1,100})$/gm)].map(([, at, name]) => ({ at: at.split(":").reduce((sum, n) => sum * 60 + Number(n), 0), name: name.trim() }));
  const good = all.length > 1 && all[0].at === 0 && all.every((c, i) => !i || c.at > all[i - 1].at);
  $("#film-chapters").hidden = !good;
  $("#film-chapters ol").replaceChildren(...(good ? all : []).map((c) => {
    const b = el("button", { type: "button", className: "row-link", textContent: `${lengthText(c.at) || "0:00"} ${c.name}` });
    b.onclick = () => { if (!watchNow || watchNow.ad) return; $("#film-video").currentTime = c.at; $("#film-video").play().catch(() => {}); };
    return el("li", {}, b);
  }));
}

async function openPage(channel, video) {
  const { url } = await call("watch-page", { channel, video });
  window.open(url, "_blank", "noopener,noreferrer");
}

async function openFilm(channelID, videoID) {
  const c = channelOf(channelID), v = c?.listing.videos.find((o) => o.id === videoID);
  if (!v) throw new Error("That video is no longer there.");
  closeFilm();
  watchOpen = { channel: channelID, video: videoID };
  $("#film").hidden = false;
  $("#film-title").textContent = v.title;
  $("#film-from").textContent = c.listing.name;
  $("#film-about").textContent = v.about;
  drawChapters(v);
  $("#film-share").hidden = c.address.startsWith("friend:");
  const may = (c.mine.videos ?? []).includes(v.id);
  $("#film-video").hidden = !may;
  $("#film-locked").hidden = may;
  $("#film-buy").hidden = c.address.startsWith("friend:") || !c.listing.sells;
  scrollTo(0, 0);
  if (!may) return;
  const now = watchNow = { channel: channelID, video: videoID, view: crypto.randomUUID(), seconds: 0, reached: 0, last: null, ad: null };
  const ad = v.ads ? await call("watch-ad", { channel: channelID, video: videoID }).catch(() => null) : null;
  if (watchNow !== now) return;
  if (ad) playFilmAd(now, ad); else playFilm(now);
}
const filmReport = (now, extra) => call("watch-seen", { channel: now.channel, video: now.video, view: now.view, seconds: 0, reached: 0, ...extra }).catch(() => {});

function playFilmAd(now, ad) {
  const video = $("#film-video");
  now.ad = ad;
  $("#film-ad").hidden = false;
  $("#film-ad-text").textContent = `Sponsor: ${ad.sponsor}`;
  $("#film-ad-link").hidden = !ad.link.startsWith("https://");
  $("#film-ad-link").href = ad.link.startsWith("https://") ? ad.link : "#";
  $("#film-ad-link").onclick = () => filmReport(now, { ad: ad.id, event: "clicked" });
  video.controls = false;
  video.src = "/api/watch-video?" + new URLSearchParams({ channel: now.channel, ad: ad.id });
  video.onplaying = () => { video.onplaying = null; filmReport(now, { ad: ad.id, event: "shown" }); };
  video.onended = () => { filmReport(now, { ad: ad.id, event: "completed" }); if (watchNow === now) playFilm(now); };
  video.onerror = () => { if (watchNow === now) playFilm(now); };
  video.play().catch(() => { video.controls = true; });
}
function playFilm(now) {
  const video = $("#film-video");
  now.ad = null;
  $("#film-ad").hidden = true;
  video.controls = true;
  video.onended = video.onplaying = null;
  video.onerror = () => notice("This video can't be played right now. Try again in a moment.");
  video.src = "/api/watch-video?" + new URLSearchParams({ channel: now.channel, video: now.video });
  video.play().catch(() => {});
}
$("#film-video").ontimeupdate = () => {
  const now = watchNow, video = $("#film-video");
  if (!now || now.ad) return;
  const at = performance.now();
  if (now.last !== null && !video.paused) now.seconds += Math.min(1, (at - now.last) / 1000);
  now.last = at;
  if (video.duration > 0) now.reached = Math.max(now.reached, video.ended ? watchSteps : Math.min(watchSteps - 1, Math.floor(video.currentTime / video.duration * watchSteps)));
};
function filmProgress() {
  if (!watchNow || watchNow.ad || !watchNow.seconds && !watchNow.reached) return;
  filmReport(watchNow, { seconds: Math.round(watchNow.seconds), reached: watchNow.reached });
  watchNow.seconds = 0;
}
setInterval(filmProgress, 10000);
function closeFilm() {
  filmProgress();
  watchNow = watchOpen = null;
  const video = $("#film-video");
  video.onerror = video.onended = null;
  video.removeAttribute("src");
  video.load();
  $("#film").hidden = $("#film-ad").hidden = true;
}

// sharedFilm draws a creator's video in a friend's post.
function sharedFilm(link) {
  const button = el("button", { type: "button", className: "shared-film" }, icon("watch"), el("span", {}, el("b", { textContent: link.title }), el("br"), el("span", { className: "small", textContent: `Video by ${link.name}` })));
  button.onclick = () => attempt(button, async () => {
    await call("watch-open", link);
    await loadWatch();
    location.hash = "watch";
    await openFilm(link.channel, link.video);
  });
  return button;
}

$("#film-close").onclick = closeFilm;
$("#film-buy").onclick = (event) => attempt(event.target, async () => {
  await openPage(watchOpen.channel, watchOpen.video);
  notice("Pay on the channel's page, then press Check again here.");
});
$("#film-check").onclick = (event) => attempt(event.target, async () => {
  const { channel, video } = watchOpen;
  await call("watch-refresh", { channel });
  await loadWatch();
  await openFilm(channel, video);
});
onSubmit("#film-code", async (form, { code }) => {
  const { channel, video } = watchOpen;
  await call("watch-code", { channel, code });
  form.reset();
  await loadWatch();
  await openFilm(channel, video);
});
onSubmit("#film-share", async (form, { body }) => {
  await call("watch-share", { ...watchOpen, body });
  form.reset();
  await refresh();
  notice("Posted. Your box is getting a copy, so friends can watch from here.");
});
onSubmit("#film-report", async (form, { body }) => {
  await call("watch-report", { ...watchOpen, body });
  form.reset();
  notice("The creator will see this.");
});
onSubmit("#watch-follow", async (form, { address }) => {
  await call("watch-follow", { address });
  form.reset();
  await loadWatch();
});
onSubmit("#watch-settings", async (form, v) => {
  await call("watch-settings", { keep: Number(v.keep), space: Number(v.space), speed: Number(v.speed), help: form.elements.help.checked });
  document.activeElement?.blur();
  await loadWatch();
  notice("Saved.");
});
$("#channel-start").onclick = (event) => attempt(event.target, async () => { await call("channel-start", {}); await loadWatch(); });
$("#viewer-channel").onclick = (event) => attempt(event.target, async () => {
  const list = await call("watch-list");
  if (!list.own) {
    if (!confirm("Make your own channel? Friends you allow can watch it.")) return;
    await call("channel-start", {});
  }
  await call("channel-add", { item: openedItem.id });
  $("#viewer").close();
  notice("Added to your channel, still hidden. Open your studio to choose who can watch.");
});
