"use strict";
// Podcasts, in the Music room. New episodes are downloaded to the box, so they
// also play without internet.
let castsNow = { shows: [], busy: "" };

async function loadCasts() {
  castsNow = await call("podcasts", {});
  const open = new Set([...document.querySelectorAll("#casts details[open]")].map((d) => d.dataset.id));
  $("#casts").replaceChildren(...castsNow.shows.map((s) => {
    const keep = el("select", { ariaLabel: `Downloads of ${s.title}` }, ...[["0", "Only stream"], ["1", "Keep the newest here"], ["2", "Keep the 2 newest here"], ["5", "Keep the 5 newest here"], ["10", "Keep the 10 newest here"], ["-1", "Stop following"]].map(([value, textContent]) => el("option", { value, textContent })));
    keep.value = String(s.keep);
    keep.onchange = () => attempt(keep, async () => {
      if (keep.value === "-1" && !confirm(`Stop following ${s.title}? Its downloads are deleted.`)) { keep.value = String(s.keep); return; }
      await call("podcast-change", { show: s.id, keep: Number(keep.value) });
      await loadCasts();
    });
    const box = el("details", { open: open.has(s.id) }, el("summary", { textContent: s.title }), el("p", { className: "small", textContent: s.about ?? "" }), s.problem ? el("p", { className: "bad", textContent: s.problem }) : "", keep,
      el("ol", { className: "plain tunes" }, ...s.episodes.slice(0, 100).map((e) => episodeRow(s, e))));
    box.dataset.id = s.id;
    return box;
  }));
}
function episodeRow(s, e) {
  const play = el("button", { type: "button", className: "tune" }, el("b", { textContent: e.title || "Without a title" }), el("small", { textContent: [new Date(e.date).getFullYear() > 1 ? new Date(e.date).toLocaleDateString() : "", e.long, e.done ? "Listened" : e.at ? `At ${lengthOf(e.at)}` : "", e.here ? "On your box" : ""].filter(Boolean).join(", ") }));
  play.onclick = () => startQueue([{ id: "cast" + e.id, title: e.title, artist: s.title, album: "", track: 0, src: "/api/podcast-play?" + new URLSearchParams({ show: s.id, episode: e.id }), cast: { show: s.id, episode: e.id, at: e.done ? 0 : e.at } }], 0);
  const get = el("button", { type: "button", className: "quiet", textContent: castsNow.busy === e.id ? "Downloading…" : e.here ? "Remove download" : "Download", disabled: castsNow.busy === e.id });
  get.onclick = () => attempt(get, async () => {
    if (e.here) await call("podcast-mark", { show: s.id, episode: e.id, at: e.at, done: e.done, forget: true });
    else { get.textContent = "Downloading…"; await call("podcast-fetch", { show: s.id, episode: e.id }); }
    await loadCasts();
  });
  return el("li", {}, play, get);
}
onSubmit("#cast-follow", async (form, { address }) => { await call("podcast-follow", { address }); form.reset(); await loadCasts(); });

// Where someone stopped is remembered every 15 seconds.
let castMarked = 0;
const castPlaying = () => queue[playing]?.cast;
sound.addEventListener("loadedmetadata", () => { const c = castPlaying(); if (c?.at && c.at < sound.duration - 10) { sound.currentTime = c.at; c.at = 0; } });
function markCast(done) {
  const c = castPlaying();
  if (!c || !done && Math.abs(sound.currentTime - castMarked) < 15) return;
  castMarked = sound.currentTime;
  call("podcast-mark", { show: c.show, episode: c.episode, at: Math.floor(sound.currentTime), done, forget: false }).catch(() => {});
}
sound.addEventListener("timeupdate", () => markCast(false));
sound.addEventListener("ended", () => markCast(true), { capture: true });
