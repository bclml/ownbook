"use strict";
// Who is being backed up now: everyone on this box and each of their devices.
// It asks every two seconds, and only while the Backup room is open.
let liveTimer = 0;

async function loadLive() {
  clearTimeout(liveTimer);
  if (location.hash !== "#safe" || !page.ready) return;
  try {
    if (!document.hidden) drawLive(await call("live", {}));
  } finally {
    clearTimeout(liveTimer);
    liveTimer = setTimeout(() => loadLive().catch(() => {}), 2000);
  }
}

function drawLive(list) {
  $("#live").hidden = !list.length;
  $("#live-title").textContent = list.some((l) => l.busy) ? "Backing up now" : "Latest backups";
  $("#live-list").replaceChildren(...list.map((l) => {
    const person = page.people.find((p) => p.id === l.person);
    const d = l.done, part = d.total ? d.bytes / d.total : d.of ? d.files / d.of : 0;
    const percent = Math.min(99, Math.floor(part * 100));
    const text = !l.busy ? `Finished ${new Date(l.ended).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" })}${d.files ? `, ${countFiles(d.files)}` : ""}`
      : d.of ? `${percent}%, ${d.files.toLocaleString()} of ${countFiles(d.of)}${d.left ? `, ${timeLeft(d.left)}` : ""}`
      : l.sent ? `${sizeText(l.sent)} so far` : "Looking at what is new…";
    const bar = el("progress", { max: 100 });
    if (d.of) bar.value = percent; // without a value it only shows that something happens
    return el("li", { className: l.busy ? "busy" : "" }, face(person?.fingerprint ?? l.person, l.name),
      el("div", {}, el("b", { textContent: l.name }), el("span", { className: "small", textContent: ` ${l.device || "This computer"}` }), ...(l.busy ? [bar] : []), el("span", { className: "small", textContent: text })));
  }));
}
addEventListener("hashchange", () => loadLive().catch(() => {}));
