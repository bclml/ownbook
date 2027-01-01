"use strict";
// The Hardware room: what this computer and the box can do, how their drives
// are, new versions, what other computers are good for, and making a drive.

const paces = { light: ["Light", "Only does what you ask for."], standard: ["Standard", "Also reads your documents and sorts your photos in the background."], full: ["Full", "Also makes smaller copies of videos and reads scanned papers."] };
const healths = { good: "Healthy", worn: "Getting worse. Copy it soon", failing: "Failing. Copy it now", unknown: "It doesn't say" };
const inGB = (n) => `${Math.round(n / 2 ** 30)} GB`;
let gearTimer;

async function loadGear() {
  const parts = page.browser ? [["gear", "Your box"]] : page.remote ? [["gear-here", "This computer"], ["gear", "Your box"]] : [["gear", "This computer"]];
  const found = await Promise.allSettled(parts.map(([path]) => call(path, {})));
  const boxes = [];
  found.forEach((f, i) => { if (f.status === "fulfilled") boxes.push(drawGear(parts[i][0], parts[i][1], f.value)); });
  const open = [...document.querySelectorAll("#gear-now details")].map((d) => d.open);
  $("#gear-now").replaceChildren(...boxes);
  [...document.querySelectorAll("#gear-now details")].forEach((d, i) => { d.open = Boolean(open[i]); });
  const here = found[0].status === "fulfilled" && found[0].value;
  $("#maker").hidden = !here || !here.canMake || page.app;
  if (here) drawMaking(here.drive);
  clearTimeout(gearTimer);
  const busy = here && (["waiting", "writing", "checking"].includes(here.drive.step) || found.some((f) => f.value?.update.busy));
  if (roomNow() === "gear") gearTimer = setTimeout(() => attempt(null, loadGear), busy ? 1500 : 60000);
}

function drawGear(path, title, g) {
  const c = g.computer, box = el("section", {}, el("h2", { textContent: title }));
  box.append(el("p", { textContent: [c.cpu, `${c.cores} cores`, c.memory ? `${inGB(c.memory)} of memory` : "", c.graphics, c.celsius ? `${c.celsius} °C${c.celsius >= 88 ? ", so big jobs wait" : ""}` : "", c.battery ? (c.onPower ? "plugged in" : "on its battery, so big jobs wait") : ""].filter(Boolean).join(", ") }));
  const pick = el("select", { ariaLabel: `How much work ${title.toLowerCase()} gets` }, el("option", { value: "", textContent: `Automatic (${paces[c.suggests][0]})` }), ...Object.entries(paces).map(([value, [name]]) => el("option", { value, textContent: name })));
  pick.value = c.chosen ?? "";
  pick.onchange = () => attempt(pick, async () => { await call(path + "/pace", { pace: pick.value }); await loadGear(); });
  box.append(el("label", {}, "How much Ownbook may do here", pick), el("p", { className: "small", textContent: paces[c.pace][1] }));

  box.append(el("h3", { textContent: "Drives" }));
  if (!g.disks.length) box.append(el("p", { className: "small", textContent: "Nothing could be read about the drives. On Linux this needs smartmontools." }));
  box.append(el("ul", { className: "plain orders" }, ...g.disks.map((d) => el("li", {}, el("span", { className: "dot " + ({ good: "good", unknown: "" }[d.health] ?? "worried") }), el("span", { className: "grow" }, el("b", { textContent: d.name || "Drive" }), ` ${d.size ? sizeOf(d.size) : ""}`, el("br"),
    el("span", { className: d.health === "failing" || d.health === "worn" ? "bad" : "small", textContent: [healths[d.health], d.why, d.celsius ? `${d.celsius} °C` : "", d.hours ? `${Math.round(d.hours / 24)} days of use` : ""].filter(Boolean).join(". ") }))))));
  const check = el("button", { type: "button", textContent: "Check the drives now" });
  check.onclick = () => attempt(check, async () => { await call(path + "/disks", {}); await loadGear(); });
  box.append(check);

  const u = g.update;
  box.append(el("h3", { textContent: "Ownbook itself" }), el("p", { textContent: `Version ${u.version}${g.slot ? `, system ${g.slot}` : ""}. ${u.looked ? `Last checked ${new Date(u.looked).toLocaleString()}.` : ""}` }));
  if (u.problem) box.append(el("p", { className: "bad", textContent: u.problem }));
  if (!u.can) box.append(el("p", { className: "small", textContent: "This build can't update itself. Get new versions from Ownbook's page on GitHub." }));
  else {
    if (u.busy) box.append(el("p", { textContent: u.busy === "downloading" ? "Downloading…" : "Installing…" }), el("progress", { max: 1, value: u.done ?? 0 }));
    else if (u.ready) {
      const go = el("button", { type: "button", className: "go", textContent: "Restart now" });
      go.onclick = () => { if (confirm("Restart Ownbook? Everyone who uses this box has to sign in again.")) attempt(go, async () => { await call(path + "/restart", {}); notice("Restarting. Open Ownbook again in a minute."); }); };
      box.append(el("p", { textContent: `Version ${u.ready} is ready. It starts when Ownbook restarts.${g.slot ? " If it doesn't work, the machine goes back to this one by itself." : ""}` }), go);
    } else if (u.new && u.new.version !== u.skip) {
      const get = el("button", { type: "button", className: "go", textContent: `Get version ${u.new.version}` }), skip = el("button", { type: "button", className: "quiet", textContent: "Skip this version" });
      get.onclick = () => attempt(get, async () => { await call(path + "/update", {}); await loadGear(); });
      skip.onclick = () => attempt(skip, async () => { await call(path + "/update-set", { off: u.off, night: u.night, skip: u.new.version }); await loadGear(); });
      box.append(el("p", { className: "text", textContent: u.new.notes }), get, skip);
    }
    const auto = el("input", { type: "checkbox", checked: !u.off }), night = el("input", { type: "checkbox", checked: u.night }), look = el("button", { type: "button", textContent: "Look for a new version" });
    auto.onchange = () => attempt(auto, () => call(path + "/update-set", { off: !auto.checked, night: night.checked, skip: u.skip ?? "" }));
    night.onchange = auto.onchange;
    look.onclick = () => attempt(look, async () => { await call(path + "/update-look", {}); await loadGear(); });
    box.append(el("label", { className: "check" }, auto, "Look once a day"), el("label", { className: "check" }, night, "Install new versions at night. They start when Ownbook restarts."), look);
  }
  box.append(el("details", {}, el("summary", { textContent: "Helper programs" }), el("p", { className: "small", textContent: "Ownbook can do more if these are installed on the computer. They are free, and Ownbook works without them." }),
    el("ul", { className: "plain orders" }, ...g.tools.map((t) => el("li", {}, el("span", { className: "dot " + (t.found ? "good" : "") }), el("span", { className: "grow" }, el("b", { textContent: t.name }), ` ${t.for}`), t.found ? "Installed" : el("a", { href: t.site, target: "_blank", rel: "noreferrer noopener", textContent: "Get it" }))))));
  return box;
}

// The checker. What people type stays on their own box.
function drawAnswers(all, words) {
  $("#checker-found").replaceChildren(...all.map((a) => el("article", { className: "answer" }, el("h3", { textContent: a.name }), el("p", { textContent: a.use }),
    el("ul", { className: "plain" }, ...a.rows.map((r) => el("li", { className: r.ok ? "yes" : "no" }, el("b", { ariaHidden: "true", textContent: r.ok ? "✓" : "✗" }), el("span", {}, el("span", { className: "hidden-text", textContent: r.ok ? "Yes: " : "No: " }), r.can, r.why ? el("span", { className: "small", textContent: ` ${r.why}` }) : "")))),
    a.note ? el("p", { className: "small", textContent: a.note }) : "")));
  if (!all.length) $("#checker-found").append(el("p", { textContent: `"${words}" isn't on the list. Answer three questions about it instead.` }));
  if (!all.length) $("#checker-three").open = true;
}
onSubmit("#checker", async (form, { words }) => drawAnswers(await call("gear/find", { words }), words));
onSubmit("#checker-judge", async (form, v) => drawAnswers([await call("gear/judge", { bits: Number(v.bits), memory: Number(v.memory), bays: Number(v.bays || 0) })], ""));

// The drive maker. It erases a drive, so the person types words first.
const makeSteps = { downloading: "Downloading the system. This can take a while.", waiting: "Your computer asks if Ownbook may write to the drive. Say yes there.", writing: "Writing the drive. Don't take it out.", checking: "Reading it back to check it.", done: "The drive is ready. Take it out, and start the other computer from it.", failed: "It didn't work." };
let makeDrives = [];
$("#maker").ontoggle = () => { if ($("#maker").open) attempt(null, findDrives); };
async function findDrives() {
  makeDrives = await call("gear-here/drives", {});
  $("#maker-drives").replaceChildren(...makeDrives.map((d, i) => card("radio", "drive", String(i), false, "drive", d.name || "Drive", sizeOf(d.size))));
  $("#maker-none").hidden = makeDrives.length > 0;
}
$("#maker-again").onclick = (event) => attempt(event.target, findDrives);
onSubmit("#maker-form", async (form, v) => {
  if (v.drive === undefined) throw new Error("Choose a drive first.");
  const drive = makeDrives[Number(v.drive)];
  if (!confirm(`Everything on ${drive.name} (${sizeOf(drive.size)}) will be erased. Go on?`)) return;
  const made = await call("gear-here/make", { kind: v.kind, image: v.image, drive, words: v.words, wifi: v.wifi ? { name: v.wifi, password: v.password } : null });
  $("#maker-code").value = made.code;
  $("#maker-made").hidden = false;
  form.elements.words.value = "";
  form.elements.password.value = "";
  await loadGear();
});
$("#maker-stop").onclick = (event) => attempt(event.target, () => call("gear-here/make-stop", {}));
function drawMaking(p) {
  const busy = ["waiting", "writing", "checking"].includes(p.step);
  $("#maker-step").textContent = makeSteps[p.step] ?? "";
  $("#maker-problem").textContent = p.problem ?? "";
  $("#maker-progress").hidden = !busy;
  $("#maker-progress").value = p.part ?? 0;
  $("#maker-stop").hidden = !busy;
  $("#maker-form button.go").hidden = busy;
}
