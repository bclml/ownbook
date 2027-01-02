"use strict";
const rooms = { news: "Feed", library: "Library", chat: "Chats", safe: "Backup", groups: "Groups", letters: "Mail", friends: "Friends", find: "Search", maps: "Maps", watch: "Watch", music: "Music", desk: "Documents", shop: "Shop", gear: "Hardware", house: "Settings", radio: "MeshCore", hopcell: "HopCell" };
// Radios are a group of their own, last in the menu.
const meshRooms = ["radio", "hopcell"];
let page = { ready: false, people: [] };
let shown = "";
let askedToLink = false; // from inside, so the page must not come back over it
let places = null; // folders and drives on this computer

// A phone's menu has space for a few rooms; the others are behind "More" there.
const roomsOnPhone = 4;
// Whoever runs the box can switch features off for someone. The box checks that;
// here they are only left out of sight.
const featuresOf = { backup: "Back up files", phone: "Phone", social: "Feed, friends and chats", watch: "Videos and music", smart: "Lights and smart home", radio: "MeshCore radio", shop: "Shop" };
const featureOfRoom = { news: "social", groups: "social", letters: "social", friends: "social", safe: "backup", watch: "watch", music: "watch", radio: "radio", shop: "shop" };
const may = (feature) => !page.people.find((p) => p.id === page.person)?.without?.includes(feature);
const mayRoom = (name) => name === "hopcell" ? runsBox() : name === "chat" ? may("social") || may("phone") : !featureOfRoom[name] || may(featureOfRoom[name]);
const runsBox = () => Boolean(page.people.find((p) => p.id === page.person)?.runner);
const roomNow = () => {
  const name = location.hash.slice(1);
  return name in rooms && mayRoom(name) ? name : Object.keys(rooms).find(mayRoom);
};
const featureBoxes = (without = []) => el("fieldset", { className: "can-use" }, el("legend", { textContent: "They can use" }), ...Object.entries(featuresOf).map(([id, name]) => checkbox(name, "can", id, !without.includes(id))));
const switchedOff = (box) => [...box.querySelectorAll("input[name=can]:not(:checked)")].map((i) => i.value);

// refresh asks the box for everything on the page and draws it again. It runs
// after every change and every few seconds.
async function refresh() {
  let next;
  try {
    // Most of the time nothing changed, and then the box says only that.
    const got = await call("page?have=" + encodeURIComponent(page.tag ?? ""));
    next = got.same ? { ...page } : got;
    if (next.ready && next.remote && !next.browser) next.here = await call("here");
    if (ownRadio) next.pocket = await call("pocket-news");
  } catch (error) {
    if (!error.away) throw error;
    page = { ready: false, people: [], remote: true };
    shown = "";
    $("#away-why").textContent = error.message;
    if (ownRadio) $("#away-radio").hidden = !(await call("pocket-news")).on || !$("#radio").hidden && $("#away").contains($("#radio"));
    if (shownScreen() !== "away" || $("#start").hidden) screen("away");
    return;
  }
  const text = JSON.stringify(next);
  if (text === shown) return;
  const before = page;
  const starting = !shown;
  page = next;
  claimWindow();
  shown = text;
  if (!page.ready) {
    if (starting && [undefined, "away"].includes(shownScreen()) || before.ready) firstScreen();
    return;
  }
  if (askedToLink) return; // someone is linking this phone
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
    if ($("#away").contains($("#radio"))) $("#rooms").append($("#radio")); // see radio.js
  }
  const was = before.ready ? backupState(before) : {};
  if (entering) drawArchives();
  const looked = (p) => JSON.stringify((p.status?.servers ?? []).map((s) => [s.folder, s.looked, s.files]));
  const arrived = (p) => JSON.stringify([p.status?.arrived, p.here?.done?.saved]);
  if (entering || arrived(before) !== arrived(page) || looked(before) !== looked(page) || was.busy && !backupState().busy || was.last?.finished !== backupState().last.finished) {
    loadVersions();
    attempt(null, () => loadShelf());
  }
  drawServers();
  drawImport();
  drawSafe();
  drawCare();
  drawNews();
  drawChats();
  $("#chat-radio").hidden = !may("radio") || !page.radio && !ownRadio;
  drawGroups();
  drawCalls();
  drawPleas();
  drawJoiners();
  $("#drives-bad").hidden = !page.drives.length;
  $("#drives-bad").firstChild.textContent = `${page.drives.join(", ")}: this drive is wearing out. Copy what is on it while you can. `;
  drawPhoneBar();
  drawLetters();
  drawFriends();
  drawHouse();
  drawRunning();
  drawElsewhere();
  drawMachine();
  show(entering);
  if (entering) loadUpdates().catch(() => {});
  if (entering && inApp) yourbookPhotos();
}

// What's new is counted from when each room was last opened in this browser.
const seenKey = (room) => `ownbook-seen-${page.person}-${room}`;
const itemsIn = {
  news: () => [...page.feed.map((p) => [p.author, p.time]), ...page.reactions.filter((r) => r.author === page.me && r.id !== "like" && r.id !== "vote").map((r) => [r.from, r.time])],
  chat: () => page.chat.map((m) => [m.from, m.sent]),
  groups: () => page.groups.flatMap((g) => g.lines.map((l) => [l.author, l.sent])),
  letters: () => page.mail.map((m) => [m.from, m.sent]),
};
// countNew is the number shown beside a room in the menu.
function countNew(room) {
  const since = localStorage.getItem(seenKey(room)) ?? "";
  return itemsIn[room]?.().filter(([from, time]) => from !== page.me && Date.parse(time) > (Date.parse(since) || 0)).length ?? 0;
}

// show puts one room on the screen. The address after # says which.
function show(moved = true) {
  if (!page.ready || $("#app").hidden) return;
  const room = roomNow();
  if (itemsIn[room] && !document.hidden) {
    const newest = itemsIn[room]().filter(([from]) => from !== page.me).map(([, time]) => Date.parse(time));
    if (newest.length) localStorage.setItem(seenKey(room), new Date(Math.max(...newest)).toISOString());
  }
  for (const section of document.querySelectorAll("#rooms > section")) section.hidden = section.id !== room;
  const { mood, text } = safety();
  mode("inside");
  const hello = room === "news" && page.status?.name; // a greeting, where people arrive
  $("#title").replaceChildren(el("span", { className: "tile" }, icon(room)), hello ? `Hi, ${hello.split(" ")[0]}!` : room === "chat" && !may("social") ? "Phone" : rooms[room]);
  $("#rooms").className = `t-${room} at-${room}`;
  document.title = rooms[room] + " - YourBook";
  for (const feature of Object.keys(featuresOf)) document.body.classList.toggle("no-" + feature, !may(feature));
  if (!may("social")) $("#phone").open = true; // all there is in that room
  const focused = document.activeElement?.closest("#menu a")?.hash;
  if (moved) $("#menu").classList.remove("open");
  let behind = 0;
  $("#menu").replaceChildren(el("span", { className: "brand", textContent: "YourBook" }), ...Object.entries(rooms).filter(([name]) => mayRoom(name) && (name !== "radio" || page.radio || ownRadio || runsBox() || room === name)).flatMap(([name, title], n, all) => {
    const link = el("a", { href: "#" + name, className: `t-${name}${n < roomsOnPhone ? "" : " behind"}` }, el("span", { className: "tile" }, icon(name)), el("span", { textContent: name === "chat" && !may("social") ? "Phone" : title }));
    link.onclick = () => $("#menu").classList.remove("open");
    if (name === room) link.setAttribute("aria-current", "page");
    const fresh = name === "shop" ? page.orders : name === "radio" ? page.radioNew + (page.pocket?.new ?? 0) : countNew(name);
    if (n >= roomsOnPhone) behind += fresh || 0;
    if (fresh) link.append(el("span", { className: "count", textContent: fresh, title: `${fresh} new` }));
    if (name === "safe") link.append(el("span", { className: "dot " + mood, title: text }));
    const first = meshRooms.includes(name) && !meshRooms.includes(all[n - 1]?.[0]);
    return first ? [el("span", { className: "group behind", textContent: "Mesh" }), link] : [link];
  }));
  const more = el("button", { type: "button", id: "menu-more", className: "t-house" }, el("span", { className: "tile" }, icon("more")), el("span", { textContent: "More" }));
  more.setAttribute("aria-expanded", $("#menu").classList.contains("open"));
  if (Object.keys(rooms).indexOf(room) >= roomsOnPhone) more.classList.add("here");
  if (behind) more.append(el("span", { className: "count", textContent: behind, title: `${behind} new` }));
  more.onclick = () => more.setAttribute("aria-expanded", $("#menu").classList.toggle("open"));
  $("#menu").append(more);
  if (moved && room === "watch") attempt(null, loadWatch);
  if (moved && room === "desk" && !openPaper) attempt(null, loadDesk);
  if (room !== "desk" && openPaper) attempt(null, closeDesk);
  if (moved && room === "maps") attempt(null, () => Promise.all([loadMaps(), drawPlaces()]));
  if (moved && room === "find") attempt(null, loadFind);
  if (moved && room === "radio") { attempt(null, loadRadio); loadRadioSetup().catch(() => {}); }
  if (moved && room === "hopcell") loadRadioSetup().catch(() => {});
  if (moved && room === "gear") { attempt(null, loadGear); if (may("smart")) attempt(null, loadSmart); loadThink().catch(() => {}); }
  if (moved && room === "music") { attempt(null, loadMusic); attempt(null, loadCasts); }
  if (moved && room === "shop") attempt(null, loadShop);
  if (moved && room === "library") { attempt(null, loadAlbums); followMany().catch(() => {}); attempt(null, loadGuests); attempt(null, loadDos); }
  if (moved && room === "safe") loadLive().catch(() => {});
  if (moved && (room === "safe" || room === "house")) loadSame().catch(() => {});
  if (moved && room === "house") { loadUpdates().catch(() => {}); attempt(null, loadSafety); attempt(null, loadVisitors); loadSpace().catch(() => {}); }
  if (moved && room === "news") attempt(null, loadElsewhere);
  if (moved && (room === "news" || room === "library")) attempt(null, loadOnline);
  if (moved && room === "safe" && !page.remote) attempt(null, drawOtherBackups);
  if (room !== "watch" && watchOpen) closeFilm();
  if (focused) $(`#menu a[href="${focused}"]`)?.focus();
  if (moved) scrollTo(0, 0);
}

// backupState is about the computer in front of the person: the box itself, or
// another computer that sends its files to the box.
const backupState = (p = page) => p.here ?? p.status;

// safety sums up the backup in one short sentence.
function safety() {
  const { last, plan, busy, waiting } = backupState();
  if (busy) {
    return { mood: "busy", text: page.status?.moving && !page.here ? "Moving your backup…" : backupState().done?.of ? "Backing up…" : "Looking at what is new…" };
  }
  if (photosHidden() && plan.folders?.length) return { mood: "worried", text: photosHidden() === "some" ? "Only some of your photos are backed up." : "Your photos aren't backed up." };
  if (page.remote && !page.browser) {
    if (!plan.folders?.length) return { mood: "worried", text: `Choose folders on ${thisDevice} to back up to your household's box.` };
    if (waiting) return { mood: "worried", text: "Waiting to back up: " + waiting };
    if (neverHappened(last.finished)) return { mood: "worried", text: `Ready for the first backup of ${thisDevice}.` };
    if (last.problems?.length) return { mood: "worried", text: "The last backup had problems." };
    if (!last.files) return { mood: "worried", text: "The last backup found no files. Check the folders below." };
    return { mood: "good", text: `${thisDevice[0].toUpperCase() + thisDevice.slice(1)} is backed up to your household's box.` };
  }
  if (!plan.folders?.length && !neverHappened(last.finished) && !last.problems?.length) {
    return { mood: "", text: "Your friends and messages are backed up. Choose folders to back up your files too." };
  }
  if (!plan.folders?.length) return { mood: "worried", text: "Nothing is backed up yet. Choose some folders." };
  if (neverHappened(last.finished)) return { mood: "worried", text: "Ready for your first backup." };
  if (last.problems?.length) return { mood: "worried", text: "The last backup had problems." };
  if (page.status.care.problems?.length) return { mood: "worried", text: "Part of your backup can't be read. See below." };
  if (page.status.quiet?.length) return { mood: "worried", text: `${page.status.quiet[0].name} stopped backing up.` };
  if (!neverHappened(page.status.keep.last) && page.status.keep.by) return { mood: "good", text: "Backed up, with a copy at a friend's home." };
  if (!plan.second && page.status.copyAt) return { mood: "good", text: `Backed up, with a copy on ${page.status.copyAt.name}.` };
  if (!plan.second || neverHappened(last.secondCopy)) return { mood: "", text: "Backed up, but only on one drive." };
  return { mood: "good", text: "Backed up on two drives." };
}

const startsWith = (path, root) => path.toLowerCase().startsWith(root.toLowerCase());
// driveOf finds the closest drive that holds a folder.
const driveOf = (path) => places.drives.filter((d) => startsWith(path, d.path)).sort((a, b) => b.path.length - a.path.length)[0];

// timeLeft says it roughly, because nobody can know it exactly.
function timeLeft(s) {
  if (!s) return "working out how long";
  if (s < 60) return "less than a minute left";
  const m = Math.round(s / 60);
  return m < 60 ? `about ${m} min left` : `about ${Math.floor(m / 60)} h ${m % 60} min left`;
}
function drawProgress(busy, done) {
  const box = $("#safe-progress");
  box.hidden = !busy || !done?.of;
  if (box.hidden) return;
  const part = done.total ? done.bytes / done.total : done.files / done.of, percent = Math.min(99, Math.floor(part * 100));
  $("#safe-bar").value = percent;
  $("#safe-percent").textContent = `${percent}%`;
  $("#safe-left").textContent = done.total > done.bytes ? timeLeft(done.left) : "almost done";
  $("#safe-count").textContent = `${done.files.toLocaleString()} of ${countFiles(done.of)}${done.total ? `, ${sizeText(done.bytes)} of ${sizeText(done.total)}` : ""}.${page.remote ? " Keep this on, and stay on your home network. If it stops, it goes on where it was." : ""}`;
}

// drawSafe draws the Backup room.
function drawSafe() {
  const { last, plan, busy } = backupState();
  const detail = $("#safe-detail");
  detail.replaceChildren(safety().text);
  if (!busy && !neverHappened(last.finished)) detail.append(" Last backup: ", when(last.finished), `, ${countFiles(last.files)}.`);
  $("#safe-problems").replaceChildren(...(busy ? [] : last.problems ?? []).map((p) => el("li", { textContent: p })));
  $("#safe-now").disabled = busy;
  if (page.status) drawPlace(page.status);
  drawPhotos(plan, busy);
  drawProgress(busy, backupState().done);
  $("#safe-state").className = safety().mood;

  const chosenFolders = plan.folders ?? [];
  const known = [...places.folders, ...(places.cloud ?? [])].map((f) => f.path);
  const usual = [...places.folders, ...(places.cloud ?? []).filter((c) => !places.folders.some((f) => f.path === c.path))];
  const folders = [...usual, ...chosenFolders.filter((p) => !known.includes(p)).map((path) => ({ name: path.split(/[\\/]/).filter(Boolean).pop() ?? path, path }))];
  $("#folders").replaceChildren(...folders.map((f) => {
    const choice = card("checkbox", "folder", f.path, chosenFolders.includes(f.path), "folder", f.name === "DCIM" ? "Camera" : f.name, known.includes(f.path) ? "" : f.path);
    choice.title = f.path;
    return choice;
  }));

  const storeDrive = plan.store ? driveOf(plan.store) : null;
  const secondDrive = plan.second ? driveOf(plan.second) : null;
  const choices = places.drives.filter((d) => d !== storeDrive).map((d) =>
    card("radio", "second", d === secondDrive ? plan.second : d.store, d === secondDrive, d.main ? "computer" : "drive", d.name, d.free ? `${sizeText(d.free)} free` : ""));
  if (plan.second && (!secondDrive || secondDrive === storeDrive)) choices.push(card("radio", "second", plan.second, true, "drive", plan.second));
  choices.push(card("radio", "second", "", !plan.second, "none", "None"));
  $("#seconds").replaceChildren(...choices);

  const often = [[0, "Manual"], [1, "Hourly"], [24, "Daily"], [168, "Weekly"]];
  if (!often.some(([hours]) => hours === plan.hours)) often.push([plan.hours, `Every ${plan.hours} hours`]);
  $("#often").replaceChildren(...often.map(([hours, text]) =>
    el("label", {}, el("input", { type: "radio", name: "hours", value: hours, checked: hours === plan.hours }), text)));
}

// changePlan saves straight away, so there is no Save button to forget.
function changePlan(change) {
  return attempt(null, async () => {
    const { store, second, folders, hours } = backupState().plan;
    const plan = { store, second, folders: folders ?? [], hours, ...change };
    // The first folder turns on a daily backup; "Manual" turns it off.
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
$("#folders").onchange = (event) => {
  if (event.target.checked && inApp?.askMusic && event.target.value.endsWith("/Music")) inApp.askMusic();
  return changePlan({ folders: ticked($("#folders")) });
};
$("#seconds").onchange = (event) => changePlan({ second: event.target.value });
$("#often").onchange = (event) => { picked.add("hours"); changePlan({ hours: Number(event.target.value) }); };
onSubmit("#add-folder", async (form, { path }) => {
  await changePlan({ folders: [...backupState().plan.folders ?? [], path.trim()] });
  form.reset();
});
$("#safe-now").onclick = (event) => attempt(event.target, async () => {
  await call("backup", {});
  backupState().busy = true;
  page.tag = ""; // what is shown now isn't what the box said
  drawSafe();
  show(false);
  await new Promise((done) => setTimeout(done, 700));
  shown = "";
  await refresh();
  loadVersions();
});

// loadVersions fills the list of earlier backups to restore from.
async function loadVersions() {
  const select = $("#restore-id");
  try {
    const { versions, warning } = await call("versions");
    select.replaceChildren(...versions.map((v) => el("option", {
      value: v.id, textContent: `${new Date(v.time).toLocaleString()}, ${v.from}: ${v.source}, ${countFiles(v.files)}`,
    })));
    if (warning) notice(warning);
  } catch (error) {
    select.replaceChildren();
    notice(error.message);
  }
}
onSubmit("#restore", async (_, { id, path, into }) => {
  const result = await call("restore", { id, path: path.trim(), into: into.trim() });
  notice(`Restored ${countFiles(result.files)}.` + (result.problems.length ? ` Not restored: ${result.problems.join("; ")}` : ""));
});

// grownUp lets the adult who looks after an account stop approving friends.
function grownUp(person) {
  if (!person.adult || person.adult !== page.person) return [];
  const button = el("button", { type: "button", className: "quiet", textContent: "Stop approving friends" });
  button.onclick = () => {
    if (!confirm(`${person.name} will add friends without your approval. Go on?`)) return;
    attempt(button, async () => { await call("grown-up", { id: person.id }); await refresh(); });
  };
  return [button];
}

// drawHouse draws the people and computers that share this box.
function drawHouse() {
  $("#housemates").replaceChildren(...page.people.map((p) =>
    el("li", { className: "mate" }, face(p.fingerprint, p.name), p.id === page.person ? `${p.name} (you)` : p.name, ...grownUp(p))));
  $("#runner-only").hidden = !runsBox();
  const home = page.home;
  $("#home-computers").hidden = !home;
  if (home) {
    $("#home-on").checked = home.on;
    $("#home-on").disabled = Boolean(page.remote); // or it would lock itself out
    $("#home-mine").hidden = $("#home-code").hidden = Boolean(page.remote);
    $("#home-more").hidden = false;
    $("#home-web").hidden = !home.on;
    $("#home-browsers").checked = home.browsers;
    $("#home-browser").hidden = !home.browsers;
    if (!home.browsers) $("#home-browser-box").hidden = true;
    if (!home.on) $("#home-code-box").hidden = true;
    if (linkedBefore !== null && home.devices.length > linkedBefore) {
      linkedBefore = null;
      $("#home-code-box").hidden = true;
      notice(`${home.devices.at(-1).name} is linked.`);
    }
    $("#home-devices").replaceChildren(...home.devices.map((d) => {
      const remove = el("button", { type: "button", className: "quiet danger", textContent: "Remove" });
      remove.onclick = () => attempt(remove, async () => { await call("home-remove", { id: d.id }); await refresh(); });
      return el("li", {}, el("span", {}, d.name, el("small", { className: "small", textContent: whatItDoes(d.id) })), remove);
    }));
  }
  $("#home-only").checked = page.status.homeOnly;
  $("#helper").disabled = $("#router").disabled = page.status.homeOnly;
  $("#helper").checked = page.status.helper;
  const r = page.status.router;
  $("#router").checked = r.on;
  $("#router-note").textContent = !r.on ? "This changes a setting on your router, and YourBook undoes it when you switch this off." : r.open ? "Your router lets friends' boxes in." : r.problem ? `It didn't work: ${r.problem}.` : "Asking your router…";
  $("#helper-note").textContent = page.status.helperPending ? "This changes the next time YourBook starts." : "";
}
$("#home-only").onchange = (event) => attempt(event.target, async () => {
  const on = event.target.checked;
  if (on && !confirm("Friends then reach your box only from your home network, and messages to them wait until they are there. Continue?")) { event.target.checked = false; return; }
  await call("home-only", { on });
  await refresh();
});
$("#router").onchange = (event) => attempt(event.target, async () => { await call("router", { on: event.target.checked }); await refresh(); });
$("#home-on").onchange = (event) => attempt(event.target, async () => {
  try {
    await call("home-open", { on: event.target.checked });
  } finally {
    shown = "";
    await refresh();
  }
});
$("#home-browsers").onchange = (event) => attempt(event.target, async () => { try { await call("home-browsers", { on: event.target.checked }); } finally { shown = ""; await refresh(); } });
$("#home-browser").onclick = (event) => attempt(event.target, async () => {
  const { code } = await call("home-browser", {});
  $("#home-browser-text").value = code;
  $("#home-browser-box").hidden = false;
  await drawCode($("#home-browser-text-qr"), code);
});
let linkedBefore = null; // how many devices there were when the code was made
const linkDevice = (mine) => (event) => attempt(event.target, async () => {
  $("#home-code-text").value = (await call("home-code", { mine })).code;
  $("#home-code-life").textContent = mine ? "It works once, for 10 minutes, and signs in to your account. Only scan it with your own phone." : "It works once, for one hour. They sign in with their own name and password.";
  $("#home-code-box").hidden = false;
  linkedBefore = page.home.devices.length;
  await drawCode($("#home-code-text-qr"), $("#home-code-text").value);
});
$("#home-mine").onclick = linkDevice(true);
$("#home-code").onclick = linkDevice(false);
$("#join-can").append(featureBoxes());
$("#make-join").onclick = (event) => attempt(event.target, async () => {
  $("#join-made").textContent = (await call("join-code", { young: $("#join-young").checked, without: switchedOff($("#join-can")) })).code;
  $("#join-made").hidden = $("#join-help").hidden = false;
});
$("#helper").onchange = (event) => attempt(null, async () => { await call("helper", { on: event.target.checked }); await refresh(); });
onSubmit("#change-password", async (form, { old, password }) => {
  const { warning } = await call("password", { old, password });
  form.reset();
  notice(warning || "Password changed. Your backup opens with it too.");
});
$("#move-drives").closest("details").ontoggle = (event) => {
  if (event.target.open) attempt(null, () => offerDrives($("#move-drives"), $("#move-into"), page.status.name + " moving"));
};
onSubmit("#move-over", async (form, { password }) => {
  const { code } = await call("move-over", { password });
  form.reset();
  form.hidden = true;
  $("#over-text").value = code;
  $("#over-code").hidden = false;
  notice("Ready. Enter the code on your new box.");
});
$("#over-done").onclick = () => location.replace(location.pathname);
onSubmit("#move-out", async (form, { into, password }) => {
  notice("Copying and checking everything. This can take a while. Keep YourBook open.");
  await call("move-out", { into: into.trim(), password });
  form.reset();
  await comeIn();
  notice("Copied and checked. Open YourBook on your new box and choose \"I already have an account\".");
});
$("#signout").onclick = (event) => attempt(event.target, async () => {
  if (ownRadio) await call("pocket-use", { on: false }); // the next person has their own
  await call("signout", {});
  // Loading again leaves nothing of this person's on the screen or in memory.
  location.replace(location.pathname);
});

addEventListener("hashchange", () => show());
attempt(null, refresh);
setInterval(() => refresh().catch((error) => notice(error.message)), 4000);
