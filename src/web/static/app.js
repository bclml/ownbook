"use strict";
const rooms = { safe: "My things", news: "News", chat: "Chat", letters: "Letters", friends: "Friends", house: "My house" };
let page = { ready: false, people: [] };
let shown = "";
let places = null; // folders and drives on this computer

const roomNow = () => location.hash.slice(1) in rooms ? location.hash.slice(1) : "home";

async function refresh() {
  const next = await call("page");
  const text = JSON.stringify(next);
  if (text === shown) return;
  const before = page;
  const starting = !shown;
  page = next;
  shown = text;
  if (!page.ready) {
    if (starting && !shownScreen() || before.ready) firstScreen();
    return;
  }
  if (!$("#paper").hidden) return; // the code must be written down first
  const entering = $("#app").hidden;
  if (entering) {
    openChat = null;
    try {
      places = await call("places?name=" + encodeURIComponent(page.status.name));
    } catch (error) {
      shown = ""; // try again next time
      throw error;
    }
    if (!page.ready) return; // signed out meanwhile
    $("#start").hidden = true;
    $("#app").hidden = false;
  }
  if (entering || (before.status?.busy && !page.status.busy)) loadVersions();
  drawSafe();
  drawNews();
  drawChats();
  drawLetters();
  drawFriends();
  drawHouse();
  show(entering);
}

// What's new is counted from when each room was last opened in this browser.
const seenKey = (room) => `ownbook-seen-${page.person}-${room}`;
const itemsIn = {
  news: () => page.feed.map((p) => [p.author, p.time]),
  chat: () => page.chat.map((m) => [m.from, m.sent]),
  letters: () => page.mail.map((m) => [m.from, m.sent]),
};
function countNew(room) {
  const since = localStorage.getItem(seenKey(room)) ?? "";
  return itemsIn[room]?.().filter(([from, time]) => from !== page.me && Date.parse(time) > (Date.parse(since) || 0)).length ?? 0;
}

function show(moved = true) {
  if (!page.ready || $("#app").hidden) return;
  const room = roomNow();
  if (itemsIn[room] && !document.hidden) {
    const newest = itemsIn[room]().filter(([from]) => from !== page.me).map(([, time]) => Date.parse(time));
    if (newest.length) localStorage.setItem(seenKey(room), new Date(Math.max(...newest)).toISOString());
  }
  for (const section of document.querySelectorAll("#app > section")) {
    section.hidden = section.id !== room;
    section.classList.toggle("shown", section.id === room);
  }
  const { mood, text } = safety();
  document.body.className = [room === "home" ? "at-home" : "inside t-" + room, mood].join(" ");
  $("#title").textContent = rooms[room] ?? "";
  document.title = room === "home" ? "Ownbook" : rooms[room] + " - Ownbook";
  $("#greeting").textContent = `Hi ${page.status.name}!`;
  $("#how-safe").textContent = text;
  $("#tiles").replaceChildren(...Object.entries(rooms).map(([name, title]) => {
    const tile = el("a", { href: "#" + name, className: "t-" + name }, icon(name), title);
    const fresh = countNew(name);
    if (fresh) tile.append(el("span", { className: "count", textContent: fresh, title: `${fresh} new` }));
    return tile;
  }));
  if (moved) scrollTo(0, 0);
}

// safety sums up the backup in one short sentence.
function safety() {
  const { last, plan, busy } = page.status;
  if (busy) return { mood: "busy", text: "Saving your things right now…" };
  if (!plan.folders?.length) return { mood: "worried", text: "Your things aren't safe yet. Open My things to fix that." };
  if (neverHappened(last.finished)) return { mood: "worried", text: "Ready to save your things for the first time." };
  if (last.problems?.length) return { mood: "worried", text: "Something went wrong last time. Open My things to see." };
  if (!plan.second || neverHappened(last.secondCopy)) return { mood: "", text: "Your things are saved once. Twice is safer!" };
  return { mood: "", text: "All your things are safe, twice." };
}

const startsWith = (path, root) => path.toLowerCase().startsWith(root.toLowerCase());
// driveOf finds the closest drive that holds a folder.
const driveOf = (path) => places.drives.filter((d) => startsWith(path, d.path)).sort((a, b) => b.path.length - a.path.length)[0];

function drawSafe() {
  const { last, plan, busy } = page.status;
  const detail = $("#safe-detail");
  detail.replaceChildren(!busy && !plan.folders?.length ? "Tap what you want to keep safe." : safety().text);
  if (!busy && !neverHappened(last.finished)) detail.append(" Last time: ", when(last.finished), `, ${countFiles(last.files)}.`);
  $("#safe-problems").replaceChildren(...(busy ? [] : last.problems ?? []).map((p) => el("li", { textContent: p })));
  $("#safe-now").disabled = busy || !plan.folders?.length;

  const chosenFolders = plan.folders ?? [];
  const known = places.folders.map((f) => f.path);
  const folders = [...places.folders, ...chosenFolders.filter((p) => !known.includes(p)).map((path) => ({ name: path.split(/[\\/]/).filter(Boolean).pop() ?? path, path }))];
  $("#folders").replaceChildren(...folders.map((f) => {
    const choice = card("checkbox", "folder", f.path, chosenFolders.includes(f.path), "folder", f.name, known.includes(f.path) ? "" : f.path);
    choice.title = f.path;
    return choice;
  }));

  const storeDrive = plan.store ? driveOf(plan.store) : null;
  const secondDrive = plan.second ? driveOf(plan.second) : null;
  const choices = places.drives.filter((d) => d !== storeDrive).map((d) =>
    card("radio", "second", d === secondDrive ? plan.second : d.store, d === secondDrive, d.main ? "house" : "drive", d.name));
  if (plan.second && (!secondDrive || secondDrive === storeDrive)) choices.push(card("radio", "second", plan.second, true, "drive", plan.second));
  choices.push(card("radio", "second", "", !plan.second, "folder", "Nowhere yet"));
  $("#seconds").replaceChildren(...choices);

  const often = [[0, "When I ask"], [1, "Every hour"], [24, "Every day"], [168, "Every week"]];
  if (!often.some(([hours]) => hours === plan.hours)) often.push([plan.hours, `Every ${plan.hours} hours`]);
  $("#often").replaceChildren(...often.map(([hours, text]) =>
    el("label", {}, el("input", { type: "radio", name: "hours", value: hours, checked: hours === plan.hours }), text)));
}

// changePlan saves straight away, so there is no Save button to forget.
function changePlan(change) {
  return attempt(null, async () => {
    const { store, second, folders, hours } = page.status.plan;
    const plan = { store, second, folders: folders ?? [], hours, ...change };
    // The first folder turns on a daily backup; "When I ask" turns it off.
    if (!folders?.length && plan.folders.length && !picked.has("hours")) plan.hours = hours || 24;
    try {
      await call("plan", plan);
    } finally {
      shown = "";
      await refresh();
    }
  });
}
const picked = new Set();
$("#folders").onchange = () => changePlan({ folders: ticked($("#folders")) });
$("#seconds").onchange = (event) => changePlan({ second: event.target.value });
$("#often").onchange = (event) => { picked.add("hours"); changePlan({ hours: Number(event.target.value) }); };
onSubmit("#add-folder", async (form, { path }) => {
  await changePlan({ folders: [...page.status.plan.folders ?? [], path.trim()] });
  form.reset();
});
$("#safe-now").onclick = (event) => attempt(event.target, async () => {
  await call("backup", {});
  page.status.busy = true;
  drawSafe();
  show(false);
  await new Promise((done) => setTimeout(done, 700));
  shown = "";
  await refresh();
  loadVersions();
});

async function loadVersions() {
  const select = $("#restore-id");
  try {
    const { versions, warning } = await call("versions");
    select.replaceChildren(...versions.map((v) => el("option", {
      value: v.id, textContent: `${new Date(v.time).toLocaleString()}, ${v.source}, ${countFiles(v.files)}`,
    })));
    if (warning) notice(warning);
  } catch (error) {
    select.replaceChildren();
    notice(error.message);
  }
}
onSubmit("#restore", async (_, { id, path, into }) => {
  const result = await call("restore", { id, path: path.trim(), into: into.trim() });
  notice(`Got back ${countFiles(result.files)}.` + (result.problems.length ? ` Not these: ${result.problems.join("; ")}` : ""));
});

function drawHouse() {
  $("#housemates").replaceChildren(...page.people.map((p) =>
    el("li", { className: "mate" }, face(p.fingerprint), p.id === page.person ? `${p.name} (you)` : p.name)));
  $("#runner-only").hidden = !page.people.find((p) => p.id === page.person)?.runner;
  $("#helper").checked = page.status.helper;
  $("#helper-note").textContent = page.status.helperPending ? "This changes the next time Ownbook starts." : "";
}
$("#make-join").onclick = (event) => attempt(event.target, async () => {
  $("#join-made").textContent = (await call("join-code", {})).code;
  $("#join-made").hidden = $("#join-help").hidden = false;
});
$("#helper").onchange = (event) => attempt(null, async () => { await call("helper", { on: event.target.checked }); await refresh(); });
onSubmit("#change-password", async (form, { old, password }) => {
  await call("password", { old, password });
  form.reset();
  notice("Your secret words are changed.");
});
$("#move-drives").closest("details").ontoggle = (event) => {
  if (event.target.open) attempt(null, () => offerDrives($("#move-drives"), $("#move-into"), page.status.name + " moving"));
};
onSubmit("#move-out", async (form, { into, password }) => {
  notice("Packing and checking everything. This can take a while. Leave Ownbook open.");
  await call("move-out", { into: into.trim(), password });
  form.reset();
  await comeIn();
  notice("All packed and checked! Open Ownbook in your new place and choose \"I already have an Ownbook\".");
});
$("#signout").onclick = (event) => attempt(event.target, async () => {
  await call("signout", {});
  // Loading again leaves nothing of this person's on the screen or in memory.
  location.replace(location.pathname);
});

addEventListener("hashchange", () => show());
attempt(null, refresh);
setInterval(() => refresh().catch((error) => notice(error.message)), 4000);
