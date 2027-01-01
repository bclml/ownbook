"use strict";
// One folder on all of someone's computers, and what this computer does for
// the box.
let sameTimer = 0;

async function loadSame() {
  clearTimeout(sameTimer);
  if (page.browser) { $("#same-folder").hidden = true; return; }
  const s = await call("same-now", {});
  const path = $("#same-path");
  if (document.activeElement !== path) path.value = s.folder || s.usual;
  $("#same-form").hidden = Boolean(s.folder);
  $("#same-stop").hidden = !s.folder;
  $("#same-many").hidden = !s.many;
  $("#same-state").textContent = !s.folder ? "" : `${s.folder}: ` + (s.many ? "waiting for your answer." : s.problem ? `${s.problem}.`
    : neverHappened(s.last) ? "looking through it…" : `${countFiles(s.files)}, the same as on your box since ${new Date(s.last).toLocaleTimeString()}.`);
  $("#same-problems").replaceChildren(...(s.problems ?? []).map((text) => el("li", { textContent: text })));
  $("#same-help").checked = s.helping;
  $("#help-box").hidden = inApp; // a phone has better things to do
  $("#awake-line").hidden = !s.canAwake;
  $("#awake").checked = s.awake;
  if (s.folder && location.hash === "#safe") sameTimer = setTimeout(() => loadSame().catch(() => {}), 15000);
}

$("#same-form").onsubmit = (event) => {
  event.preventDefault();
  attempt(event.submitter, async () => { await call("same-set", { folder: $("#same-path").value.trim() }); await loadSame(); });
};
$("#same-stop").onclick = (event) => {
  if (confirm("Stop keeping this folder the same? The files stay here and on your other computers.")) attempt(event.target, async () => { await call("same-set", { folder: "" }); await loadSame(); });
};
const sameAnswer = (button, on) => attempt(button, async () => { await call("same-answer", { on }); $("#same-many").hidden = true; await loadSame(); });
$("#same-back").onclick = (event) => sameAnswer(event.target, false);
$("#same-delete").onclick = (event) => sameAnswer(event.target, true);
$("#same-help").onchange = (event) => attempt(event.target, async () => { try { await call("same-help", { on: event.target.checked }); } finally { await loadSame(); } });
$("#awake").onchange = (event) => attempt(event.target, async () => { try { await call("awake-set", { on: event.target.checked }); } finally { await loadSame(); } });

// askToHelp is for a computer that was just linked, such as an old one.
async function askToHelp() {
  if (!confirm("Should this computer also help your box? It then does some of the work, and keeps a locked copy of your backup if it has room. You can change this in Settings.")) return;
  await call("same-help", { on: true });
  notice("This computer helps your box now.");
}

// whatItDoes says how a linked computer helps, for the list in Settings.
function whatItDoes(device) {
  const m = (page.status.team ?? []).find((m) => m.device === device);
  if (!m) return "";
  const does = [m.can.reads && "reads files for search", m.can.hears && "understands speech", m.can.video && "makes smaller videos", m.keeps && "keeps a copy of your backup"].filter(Boolean);
  return !m.here ? "Helps your box, but is off now" : does.length ? "Helps your box: " + does.join(", ") : "Helps your box when it is plugged in";
}
