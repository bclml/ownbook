"use strict";
// Looking after the backup: checks, a copy at a friend's home, and backups that
// other programs made before.

const dated = (time) => new Date(time).toLocaleDateString([], { dateStyle: "medium" });

function drawCare() {
  if (page.remote) return;
  const { care, quiet, keep } = page.status;
  $("#care").textContent = neverHappened(care.checked) ? "Ownbook reads your whole backup back once a week, to be sure it still works."
    : care.problems?.length ? `Checked ${dated(care.checked)}: something is wrong. Connect your second copy and check again, and replace this drive soon.`
      : `Checked ${dated(care.checked)}: everything can be read${care.sample ? ", and a test restore worked" : ""}.${care.repaired ? ` ${care.repaired} damaged parts were repaired from your second copy.` : ""}`;
  $("#care-problems").replaceChildren(...(care.problems ?? []).map((p) => el("li", { textContent: p })), ...(quiet ?? []).map((q) => el("li", { textContent: `${q.name} has not backed up since ${dated(q.last)}.` })));
  $("#care-check").disabled = page.status.busy;
  drawKeep(keep);
}
$("#care-check").onclick = (event) => attempt(event.target, async () => { await call("check-backup", {}); notice("Checking. This can take hours."); });

function choosePerson(select, chosen) {
  if (document.activeElement === select) return;
  const now = select.value;
  select.replaceChildren(el("option", { value: "", textContent: "Nobody" }), ...page.friends.map((f) => el("option", { value: f.id, textContent: f.name })));
  select.value = chosen ?? now;
}
function drawKeep(keep) {
  const moving = keep.all > keep.done;
  if (!$("#keep-at").contains(document.activeElement)) {
    choosePerson($("#keep-friend"), keep.by ?? "");
    $("#keep-mbps").value = keep.by ? keep.mbps : 5;
  }
  $("#keep-state").textContent = moving ? `${keep.done} of ${keep.all} parts done. It carries on by itself, also after a restart.`
    : keep.problem ? keep.problem.charAt(0).toUpperCase() + keep.problem.slice(1) + "."
      : !keep.by ? "" : neverHappened(keep.last) ? "The first copy starts within a few minutes, while both boxes are on. It can take days."
        : `${nameOf(keep.by)} has a complete copy from ${dated(keep.last)}.`;
  choosePerson($("#keep-for-friend"));
  const drive = $("#keep-for-drive");
  if (!drive.options.length) drive.replaceChildren(...places.drives.map((d) => el("option", { value: d.path, textContent: d.name })));
  $("#keep-list").replaceChildren(...keep.for.map((k) => {
    const stop = el("button", { type: "button", className: "quiet danger", textContent: "Stop" });
    stop.onclick = () => { if (confirm(`Stop keeping ${nameOf(k.friend)}'s copy? Tell them first. The folder stays until you delete it yourself.`)) attempt(stop, async () => { await call("keep-for", { friend: k.friend, gb: 0 }); await refresh(); }); };
    return el("li", {}, el("span", { className: "grow" }, `${nameOf(k.friend)}: ${sizeText(k.used)} of ${k.gb} GB`, el("br"), el("span", { className: "small", textContent: k.dir })), stop);
  }));
  const back = $("#keep-back-friend");
  choosePerson(back);
}
onSubmit("#keep-at", async (_, { friend, mbps }) => {
  const room = await call("keep-at", { friend, mbps: Number(mbps) });
  document.activeElement?.blur();
  await refresh();
  notice(friend ? `Saved. ${nameOf(friend)} offers you ${sizeText(room.limit)}.` : "Saved. No friend keeps a copy.");
});
onSubmit("#keep-for", async (form, { friend, gb, drive }) => {
  if (!friend) throw new Error("Choose a friend.");
  const join = drive.includes("\\") ? "\\" : "/";
  const name = nameOf(friend).replace(/[^\p{L}\p{N} -]/gu, "").trim() || "a friend";
  await call("keep-for", { friend, gb: Number(gb), dir: `${drive.replace(/[\\/]$/, "")}${join}Ownbook copy for ${name} ${friend.slice(0, 6)}` });
  form.reset();
  await refresh();
  notice(`Saved. Now ${nameOf(friend)} can choose you under Backup.`);
});
onSubmit("#keep-back", async (_, { friend, into }) => {
  if (!friend) throw new Error("Choose the friend who has your copy.");
  await call("keep-back", { friend, dir: into.trim() });
  notice("Started. You can follow it here.");
});

// Backups that other programs made. Nothing here changes one.
async function drawOtherBackups() {
  const { found } = await call("backups-here");
  const others = found.filter((f) => !f.ownbook);
  $("#other-backups").hidden = !others.length;
  $("#other-backups-list").replaceChildren(...others.map((f) => {
    const box = el("details", {}, el("summary", {}, el("b", { textContent: f.kind }), " ", f.path));
    box.ontoggle = () => { if (box.open && box.children.length === 1) attempt(null, () => drawOld(f, box)); };
    return el("li", {}, box);
  }));
}
async function drawOld(f, box) {
  const note = el("p", { textContent: "Looking…" });
  box.append(note);
  const old = await call("old-measure", { kind: f.kind, path: f.path });
  note.textContent = `${old.partly ? "At least " : ""}${sizeText(old.bytes)}, newest from ${dated(old.newest)}, oldest from ${dated(old.oldest)}. That drive has ${sizeText(old.free)} left.`;
  const plan = backupState().plan;
  if (plan.store && driveOf(plan.store) === driveOf(f.path) && old.free < 20e9) box.append(el("p", { className: "warning", textContent: "Your Ownbook backup is on the same drive, and it is nearly full. Choose another drive for one of them." }));
  box.append(el("p", { textContent: "You can leave it where it is. Ownbook only uses the free space beside it." }));
  if (old.steps?.length) box.append(el("p", { textContent: "To copy it somewhere else, use the system's own tools:" }), el("ol", {}, ...old.steps.map((s) => el("li", { textContent: s }))));
  else {
    const drives = places.drives.filter((d) => d !== driveOf(f.path));
    const pick = el("select", { ariaLabel: "Drive for the copy" }, ...drives.map((d) => el("option", { value: d.path, textContent: d.name })));
    const copy = el("button", { type: "button", textContent: "Copy it there and check the copy" });
    const state = el("p", { role: "status", className: "small" });
    copy.onclick = () => attempt(copy, async () => {
      const join = pick.value.includes("\\") ? "\\" : "/";
      await call("old-copy", { kind: f.kind, path: f.path, into: `${pick.value.replace(/[\\/]$/, "")}${join}Older backups` });
      for (;;) {
        await new Promise((done) => setTimeout(done, 1500));
        const p = await call("old-progress", {});
        if (p.problem) throw new Error(`The copy is not safe to use: ${p.problem}`);
        state.textContent = p.safe ? `Copied to ${p.into}, and every file was read back and is the same. The program that made it can use the copy.` : `${Math.floor(100 * p.done / Math.max(1, p.all))}%`;
        if (p.safe) return;
      }
    });
    if (drives.length) box.append(el("p", {}, pick, " ", copy), state);
  }
  if (old.reads) {
    const read = el("button", { type: "button", textContent: "Show its files in my library" });
    read.onclick = () => attempt(read, async () => {
      notice("Bringing the files in. This can take hours.");
      await call("old-read", { kind: f.kind, path: f.path });
      await loadShelf();
      notice("Done. The files are in your library, and the old backup is as it was.");
    });
    box.append(read);
  }
}
