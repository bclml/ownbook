"use strict";
// Turning a NAS into a YourBook box. The box decides what is safe; this only
// shows it. See src/machine for the steps and their rules.
const bytes = (n) => n >= 1e12 ? `${(n / 1e12).toFixed(1)} TB` : `${Math.max(1, Math.round(n / 1e9))} GB`;
let machineShown = "";

const machineSteps = {
  keeping: "Copying the old disks. They are only read. You can leave this page, and a power cut won't spoil anything.",
  opening: "Opening the copy…",
  replacing: "Making the new storage. The machine restarts when it is ready.",
};

async function drawMachine() {
  $("#machine").hidden = !page.machine;
  if (!page.machine || roomNow() !== "house") return;
  let now;
  try {
    now = await call("machine");
  } catch {
    return; // restarting; the page keeps trying
  }
  const text = JSON.stringify(now);
  if (text === machineShown) return;
  machineShown = text;
  const { busy, progress, finished, chosen, retry } = now;
  const idle = !busy;
  const old = now.disks.length > 0;
  $("#machine-step").textContent = machineSteps[busy] ?? (
    finished ? "This machine runs on YourBook. The copy of the old disks is still on its own drive."
      : retry ? "The new storage isn't finished. Your copy is safe. Try again below."
        : chosen && now.inside.length ? "Everything on the old disks is copied and checked. Look through it in your library before you go on."
          : old ? "These disks were here before YourBook. They are write-protected, and nothing on them has changed."
            : "No other disks were found.");
  if (progress) $("#machine-step").append(` ${progress.Checking ? "Checking" : "Copying"} ${progress.Disk}: ${bytes(progress.Done)} of ${bytes(progress.Total)}.`);
  $("#machine-progress").hidden = !progress;
  if (progress) $("#machine-progress").value = progress.Done / progress.Total;
  $("#machine-problem").hidden = !now.problem;
  $("#machine-problem").textContent = now.problem ?? "";
  $("#machine-disks").replaceChildren(...now.disks.map((d) => el("li", {}, `${d.model || "Disk"} `, el("span", { className: "small", textContent: `${bytes(d.size)} ${d.serial ?? ""}` }))));
  $("#machine-keep").hidden = !idle || finished || retry || !old || chosen && !now.problem;
  const picked = ticked($("#machine-volumes"))[0];
  $("#machine-volumes").replaceChildren(...now.volumes.map((v) => card("radio", "volume", v.id, v.id === picked, "drive", v.name || "Drive", bytes(v.free))));
  $("#machine-inside").hidden = !now.inside.length;
  $("#machine-folders").replaceChildren(...now.inside.map((f) => machineFolder(f, finished)));
  $("#machine-replace").hidden = !idle || finished || !retry && (now.waiting.length > 0 || !chosen);
  $("#machine-say").textContent = now.words;
  $("#machine-waiting").replaceChildren(...(chosen && idle && !finished ? now.waiting : []).map((w) => el("li", { textContent: "Before the disks can be used: " + w })));
}

function machineFolder({ name, problem }, finished) {
  const row = el("li", {}, name + " ");
  if (problem) {
    row.append(el("span", { className: "small", textContent: "Kept in the copy, but can't be opened: " + problem }));
    return row;
  }
  const button = (text, path, done) => {
    const b = el("button", { type: "button", className: "quiet", textContent: text });
    b.onclick = () => attempt(b, async () => { await call(path, { name }); notice(done); await refresh(); });
    return b;
  };
  row.append(button("Show in my library", "machine-show", "It will show in your library in a moment."));
  if (finished) row.append(button("Copy into my account", "machine-copy", "Copying. You can follow it under Backup."));
  return row;
}

onSubmit("#machine-keep", async () => {
  const [volume] = ticked($("#machine-volumes"));
  if (!volume) throw new Error("Choose the drive for the copy first.");
  await call("machine-keep", { volume });
  await drawMachine();
});
onSubmit("#machine-replace", async (form, { words }) => {
  await call("machine-replace", { words });
  form.reset();
  await drawMachine();
});
setInterval(drawMachine, 3000);
addEventListener("hashchange", drawMachine);
