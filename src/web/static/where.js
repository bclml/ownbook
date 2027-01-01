"use strict";
// Choosing the folder where everyone's backups are kept. A page can't open the
// computer's own folder window, so YourBook lists the folders itself.

let whereNow = { path: "", folders: [] }, whereDone = null;

async function lookIn(path) {
  $("#where-problem").textContent = "";
  try {
    whereNow = await call("folders-in", { path });
  } catch (error) {
    $("#where-problem").textContent = error.message;
    return;
  }
  const { parent, folders, top } = whereNow, inside = Boolean(whereNow.path);
  $("#where-path").textContent = inside ? whereNow.path : "Which drive?";
  const row = (name, to, picture, note) => {
    const b = el("button", { type: "button", className: "row" }, icon(picture), name, ...(note ? [el("small", { textContent: note })] : []));
    b.onclick = () => lookIn(to);
    return b;
  };
  $("#where-list").replaceChildren(
    ...(inside ? [row("Back", top ? "" : parent, "back")] : []),
    ...folders.map((f, i) => row(f.name, f.path, inside ? "folder" : "drive", inside || !whereNow.free[i] ? "" : `${sizeText(whereNow.free[i])} free`)));
  if (inside && !folders.length) $("#where-list").append(el("p", { className: "small", textContent: "There are no folders here." }));
  $("#where-new").hidden = $("#where-take").hidden = !inside;
  $("#where-list").scrollTop = 0;
}

// chooseFolder asks for a folder and gives its full path to done.
function chooseFolder(done) {
  whereDone = done;
  $("#where").showModal();
  return lookIn("");
}
$("#where-cancel").onclick = () => $("#where").close();
$("#where-new").onsubmit = async (event) => {
  event.preventDefault();
  try {
    const made = await call("folder-new", { path: whereNow.path, name: $("#where-name").value });
    event.target.reset();
    await lookIn(made.path);
  } catch (error) { $("#where-problem").textContent = error.message; }
};
$("#where-take").onclick = async (event) => {
  event.target.disabled = true;
  try {
    await whereDone(whereNow.path);
    $("#where").close();
  } catch (error) { $("#where-problem").textContent = error.message; }
  event.target.disabled = false;
};

// drawPlace shows where backups are, and how a move is going.
function drawPlace(status) {
  const { plan, moving } = status;
  $("#keep-place").textContent = plan.store || "Nowhere yet";
  $("#keep-choose").hidden = !page.people.some((p) => p.id === page.person && p.runner);
  $("#keep-choose").disabled = Boolean(moving);
  const text = $("#keep-moving");
  text.hidden = !moving;
  if (moving) text.textContent = moving.problem ? `Not moved to ${moving.to} yet: ${moving.problem}. Your backup is still whole where it is, and YourBook keeps trying.`
    : `Moving to ${moving.to}. Your backup stays whole the entire time.`;
}
$("#keep-choose").onclick = () => chooseFolder(async (path) => {
  const many = page.people.length > 1 ? "Everyone's backup moves" : "Your backup moves";
  if (!confirm(`${many} to ${path}, in a folder with your name. On another drive, YourBook first copies and checks everything, and then removes the old copy. Go on?`)) return;
  await call("backup-folder", { path });
  await refresh();
});
