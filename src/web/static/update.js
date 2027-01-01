"use strict";
// New versions of YourBook: a bar at the top when there is one, and a card in
// Settings that always has the button. A phone or computer that uses a box
// elsewhere updates itself; whoever runs the box updates that from here too.

const updateParts = () => page.remote && !page.browser ? [["gear-here", thisDevice[0].toUpperCase() + thisDevice.slice(1)], ["gear", "Your box"]] : [["gear", page.browser ? "Your box" : thisDevice[0].toUpperCase() + thisDevice.slice(1)]];
let updateTimer, updating = ""; // the part whose button was pressed here

// loadUpdates asks how it stands. Parts this person may not update are left out.
async function loadUpdates() {
  clearTimeout(updateTimer);
  const found = await Promise.allSettled(updateParts().map(([path]) => call(path + "/update-now", {})));
  const parts = updateParts().map(([path, title], i) => ({ path, title, u: found[i].value })).filter((p) => p.u);
  $("#updates").hidden = !parts.length;
  $("#updates-list").replaceChildren(...parts.map(drawUpdate));
  const waiting = parts.filter(({ u }) => u.ready || u.new && u.new.version !== u.skip);
  $("#update-bar").hidden = !waiting.length;
  if (waiting.length) $("#update-bar span").textContent = waiting[0].u.ready ? "The new version of YourBook is ready. " : `YourBook ${waiting[0].u.new.version} is here. `;
  const done = parts.find((p) => p.path === updating && !p.u.busy);
  if (done) {
    updating = "";
    if (done.u.ready && givesApp(done.path)) inApp.install();
  }
  updateTimer = setTimeout(() => loadUpdates().catch(() => {}), parts.some((p) => p.u.busy) ? 1000 : 30 * 60000);
}

// givesApp is true for the phone's own app, which Android puts in place itself.
const givesApp = (path) => inApp && (path === "gear-here" || !page.remote);

function drawUpdate({ path, title, u }) {
  const box = el("div", { className: "update" }, el("b", { textContent: title }), el("span", { className: "small", textContent: ` Version ${u.version}` }));
  const again = (button, action) => attempt(button, async () => { await action(); await loadUpdates(); });
  const button = (text, go, action) => {
    const b = el("button", { type: "button", className: go ? "go" : "", textContent: text });
    b.onclick = () => again(b, action);
    return b;
  };
  if (u.problem) box.append(el("p", { className: "bad", textContent: u.problem }));
  if (!u.can) box.append(el("p", { className: "small", textContent: "This one is updated from outside, with a new download from YourBook's page on GitHub." }));
  else if (u.busy) box.append(el("p", { textContent: u.busy === "downloading" ? "Downloading…" : "Installing…" }), el("progress", { max: 1, value: u.done ?? 0 }));
  else if (u.ready) {
    box.append(el("p", { textContent: `Version ${u.ready} is ready.` }));
    if (givesApp(path)) box.append(button("Install", true, async () => inApp.install()));
    else {
      const go = el("button", { type: "button", className: "go", textContent: "Restart YourBook now" });
      go.onclick = () => { if (confirm("Restart YourBook? Everyone who uses it signs in again. A backup that is running goes on after that.")) attempt(go, async () => { await call(path + "/restart", {}); notice("Restarting. Open YourBook again in a minute."); }); };
      box.append(go);
    }
  } else if (u.new) {
    if (u.new.notes) box.append(el("p", { className: "text", textContent: u.new.notes }));
    box.append(button(`Update to ${u.new.version}`, true, async () => { updating = path; await call(path + "/update", {}); }));
  } else {
    box.append(button("Check for updates", false, async () => {
      await call(path + "/update-look", {});
      const now = await call(path + "/update-now", {});
      notice(now.new ? `YourBook ${now.new.version} is here.` : "You have the newest version.");
    }));
    if (u.looked) box.append(el("span", { className: "small", textContent: ` Last checked ${new Date(u.looked).toLocaleString([], { dateStyle: "medium", timeStyle: "short" })}` }));
  }
  if (u.can && !givesApp(path)) {
    const night = el("input", { type: "checkbox", checked: u.night });
    night.onchange = () => attempt(night, () => call(path + "/update-set", { off: false, night: night.checked, skip: "" }));
    box.append(el("label", { className: "check" }, night, " Get new versions by itself, at night"));
  }
  return box;
}
