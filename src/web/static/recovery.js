"use strict";
// Recovery with friends, replacing a stolen identity, and helping other boxes.
let safeNow = null;

async function loadSafety() {
  safeNow = await call("safety", {});
  drawSafety();
  if (!page.remote) $("#startup").checked = (await call("startup")).on;
}
function drawSafety() {
  const chosen = new Map(safeNow.trusted.map((t) => [t.id, t.ready]));
  $("#trusted-now").textContent = !chosen.size ? "You haven't chosen anyone yet."
    : safeNow.trusted.map((t) => `${nameOf(t.id)}${t.ready ? "" : " (waiting until their box is on)"}`).join(", ");
  $("#trusted-people").replaceChildren(...page.friends.map((f) =>
    el("label", {}, el("input", { type: "checkbox", name: "friend", value: f.id, checked: chosen.has(f.id) }), faceOf(f.id), f.name)));
  $("#help-friend").hidden = !safeNow.keeping.length;
  $("#help-who").replaceChildren(...safeNow.keeping.map((id) => el("option", { value: id, textContent: nameOf(id) })));
  const r = safeNow.replacing;
  $("#needs-new").hidden = !safeNow.needsNew || Boolean(r);
  $("#replace-begin").hidden = Boolean(r);
  $("#replace-code-box").hidden = safeNow.needsNew;
  $("#replace-code").required = !safeNow.needsNew;
  $("#replace-finish").hidden = !r;
  $("#code-unsaved").hidden = !safeNow.unsaved;
  if (r) $("#replace-progress").textContent = `${r.told} of ${r.told + r.still.length} friends know.` + (r.still.length ? ` Not reached yet: ${r.still.map(nameOf).join(", ")}.` : " You can finish now.");
  const form = $("#carrying");
  if (!form.contains(document.activeElement)) {
    form.elements.strangers.checked = safeNow.carrying.strangers;
    form.elements.mbps.value = safeNow.carrying.mbps;
    form.elements.gb.value = safeNow.carrying.gb;
  }
  $("#carried").textContent = safeNow.carried ? `Passed on this month: ${sizeText(safeNow.carried)}.` : "";
  $("#holding").checked = safeNow.holding;
  const heir = $("#heir");
  heir.hidden = !chosen.size;
  if (!heir.contains(document.activeElement)) { heir.elements.who.value = safeNow.heir.who; heir.elements.months.value = String(safeNow.heir.months || 6); heir.elements.note.value = safeNow.heir.note; }
  $("#wishes").replaceChildren(...safeNow.wishes.map((w) => el("li", { className: w.silent >= w.months ? "warning" : "" }, `If ${nameOf(w.friend)} is gone for ${w.months} months, ${w.who} may have their photos and files. `,
    w.silent >= w.months ? `Their box has been silent for ${w.silent} months. First make sure what happened. Then ${w.who} can start on a new box with "My friends can help", and you answer that request below, together with another trusted friend. ` : "",
    w.silent >= w.months && w.note ? el("p", { className: "text", textContent: w.note }) : "")));
}

onSubmit("#trusted", async (form, { code }) => {
  const friends = ticked($("#trusted-people"));
  if (friends.length !== 3) throw new Error("Choose three friends.");
  await call("trusted", { code, friends });
  form.reset();
  await loadSafety();
  notice("Saved. Each friend gets their part the next time both boxes are on.");
});
onSubmit("#heir", async (form, { who, months, note }) => { await call("heir", { who, months: Number(months), note }); await loadSafety(); notice("Saved. Your trusted friends are told the next time their boxes are on."); });
onSubmit("#help-friend", async (form, { friend, ask }) => {
  const { code } = await call("help-number", { ask });
  if (!confirm(`Call ${nameOf(friend)} now. Only go on if you know their voice, and they read out this number:\n\n${code}\n\nIf you were sent this request without a call, it may be someone else.`)) return;
  $("#help-reply").value = (await call("help-answer", { friend, ask })).code;
  $("#help-reply-box").hidden = false;
});
onSubmit("#replace-begin", async (form, { code }) => {
  if (!confirm("Your friends will stop trusting your old box. This can't be undone. Go on?")) return;
  const made = await call("replace-begin", { code: code ?? "" });
  form.reset();
  $("#new-code").textContent = made.code;
  $("#new-code-box").hidden = false;
  await loadSafety();
});
$("#new-code-done").onclick = () => { $("#new-code").textContent = ""; $("#new-code-box").hidden = true; };
onSubmit("#replace-finish", async (form, { password }) => {
  if (!$("#new-code-box").hidden) throw new Error("Write down your new recovery code first.");
  if (safeNow.replacing.still.length && !confirm("Friends who haven't been reached will need a new invite from you. Finish anyway?")) return;
  await call("replace-finish", { password });
  form.reset();
  await refresh();
  await loadSafety();
  notice("Done. Your old box no longer works as you.");
});
onSubmit("#carrying", async (form, { mbps, gb }) => {
  await call("carrying", { strangers: form.elements.strangers.checked, mbps: Number(mbps), gb: Number(gb) });
  document.activeElement?.blur();
  await loadSafety();
  notice("Saved.");
});
$("#holding").onchange = (event) => attempt(event.target, () => call("holding", { on: event.target.checked }));
$("#startup").onchange = (event) => attempt(event.target, async () => {
  try {
    await call("startup-set", { on: event.target.checked });
  } finally {
    event.target.checked = (await call("startup")).on;
  }
});

// drawCode shows a text as a QR code. It is drawn here, as the page may not
// load pictures from text.
async function drawCode(canvas, text) {
  const rows = (await call("qr", { code: text })).code.split("\n");
  const edge = 4, scale = Math.max(2, Math.floor(360 / (rows.length + 2 * edge)));
  canvas.width = canvas.height = (rows.length + 2 * edge) * scale;
  const pen = canvas.getContext("2d");
  pen.fillStyle = "#fff";
  pen.fillRect(0, 0, canvas.width, canvas.height);
  pen.fillStyle = "#000";
  rows.forEach((row, y) => [...row].forEach((c, x) => { if (c === "#") pen.fillRect((x + edge) * scale, (y + edge) * scale, scale, scale); }));
  canvas.hidden = false;
}
for (const button of document.querySelectorAll("[data-qr]")) {
  button.onclick = () => attempt(button, () => drawCode($("#" + button.dataset.qr + "-qr"), $("#" + button.dataset.qr).value));
}

// Before signing in: getting an account back.
async function offerBackups(root, field) {
  const { found } = await call("backups-here");
  const ours = found.filter((f) => f.ownbook);
  root.replaceChildren(...ours.map((f, i) => card("radio", "found", f.path, i === 0, "drive", f.path)));
  if (ours.length) field.value = ours[0].path;
  root.onchange = (event) => { field.value = event.target.value; };
}
function drawAsked(asked) {
  $("#ask-text").value = asked.text;
  $("#ask-number").textContent = asked.number;
  $("#ask-from").textContent = asked.from.length ? `Answered: ${asked.from.join(", ")}.` : "Nobody has answered yet.";
  $("#ask-ready").hidden = !asked.ready;
  $("#ask-add").hidden = asked.ready;
}
$("#have-code").onclick = () => { screen("recover"); attempt(null, () => offerBackups($("#recover-found"), $("#recover-store"))); };
$("#bring").onclick = (event) => attempt(event.target, async () => {
  const store = $("#recover-store").value.trim();
  if (!page.remote && !store) throw new Error("First write the folder it should go into.");
  const { store: into } = await call("bring", { code: $("#bring-code").value, store, join: $("#recover-join").value.trim() });
  for (;;) {
    await new Promise((done) => setTimeout(done, 1000));
    const now = await call("bring");
    if (now.problem) throw new Error(now.problem);
    $("#bring-state").textContent = now.all ? `${now.done} of ${now.all} parts` : "Connecting…";
    if (now.ready) break;
  }
  $("#recover-store").value = into;
  $("#bring-state").textContent = "Everything is here. Now enter your recovery code and a new password, and choose Restore.";
});
$("#lost-code").onclick = (event) => attempt(event.target, async () => {
  drawAsked(await call("ask-friends", { ask: "" }));
  screen("friends-help");
  await offerBackups($("#ask-found"), $("#ask-store"));
});
$("#ask-add-button").onclick = (event) => attempt(event.target, async () => {
  drawAsked(await call("ask-friends", { ask: $("#ask-answer").value.trim() }));
  $("#ask-answer").value = "";
});
onSubmit("#friends-help", async (form, { store, password, join }) => {
  if ($("#ask-ready").hidden) throw new Error("Two friends need to answer first.");
  const result = await call("recover-friends", { store: store.trim(), password, join: join.trim().toUpperCase() });
  form.reset();
  await comeIn("house");
  notice(result.warning || "Welcome back. Now make a new identity below, in case someone has your old box.");
});

// Backups of other programs are shown, so nobody thinks they are gone.
