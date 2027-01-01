"use strict";
// Everything before someone is inside: who are you, secret words, moving in.
const startScreens = ["who", "signin", "reset", "moved", "setup", "link", "away", "recover", "paper"];
let chosen = null; // the person who was tapped
let step = 0;

const shownScreen = () => startScreens.find((name) => !$("#" + name).hidden);

// screen shows one of the screens before the app.
function screen(name) {
  mode("start");
  $("#app").hidden = true;
  $("#start").hidden = false;
  for (const other of startScreens) $("#" + other).hidden = other !== name;
  scrollTo(0, 0);
  $(`#${name} input:not([type=checkbox])`)?.focus();
}

// firstScreen decides what someone sees first on this computer.
function firstScreen() {
  for (const form of document.querySelectorAll("#start form")) form.reset();
  for (const id of ["#join-box", "#recover-join-box"]) $(id).hidden = !page.people.length;
  $("#faces").replaceChildren(...page.people.map((person) => {
    const button = el("button", { type: "button" }, face(person.fingerprint || person.id, person.name), person.name);
    if (person.moved) button.append(el("small", { textContent: "Moved" }));
    button.onclick = () => choose(person);
    return el("li", {}, button);
  }));
  if (page.people.length) screen("who");
  else showStep(0);
}

function choose(person) {
  chosen = person;
  if (person.moved) return screen("moved");
  $("#signin .face").replaceWith(face(person.fingerprint || person.id, person.name, "big"));
  $("#signin h1").textContent = person.needsLock ? `Choose a password, ${person.name}` : person.name;
  $("#signin label").textContent = person.needsLock ? "At least 10 characters" : "Password";
  $("#forgot").hidden = Boolean(person.needsLock);
  screen("signin");
}

// For another computer, the box chooses where its own backups go.
const setupSteps = () => [...document.querySelectorAll("#setup > [data-step]")].slice(0, page.remote ? 2 : 3);

// Setting up asks one thing at a time.
function showStep(n) {
  step = n;
  const steps = setupSteps();
  document.querySelectorAll("#setup > [data-step]").forEach((part, i) => { part.hidden = i !== n; });
  $("#setup .go").textContent = n === steps.length - 1 ? "Finish" : "Next";
  $("#have-code").hidden = n > 0;
  $("#use-house").hidden = n > 0 || page.people.length > 0 || Boolean(page.remote);
  $("#setup .back").hidden = n === 0 && !page.people.length;
  screen("setup");
  $("input:not([type=checkbox],[type=radio])", steps[n])?.focus();
}

// offerDrives suggests where backups could go, best choice first.
async function offerDrives(root, field, person) {
  const { drives } = await call("places?name=" + encodeURIComponent(person));
  root.replaceChildren(...drives.map((d, i) =>
    card("radio", "drive", d.store, i === 0, d.main ? "computer" : "drive", d.name, d.main ? "Lost if this computer breaks" : "")));
  if (drives.length) field.value = drives[0].store;
  root.onchange = (event) => { field.value = event.target.value; };
}

$("#setup").noValidate = true; // each step is checked by itself
onSubmit("#setup", async (form, { name, password, store, join }) => {
  const parts = setupSteps();
  const wrong = [...parts[step].querySelectorAll("input")].find((input) => !input.validity.valid);
  if (wrong) {
    const details = wrong.closest("details");
    if (details) details.open = true;
    wrong.reportValidity();
    return;
  }
  if (step === 0 && page.people.length && !join.trim()) throw new Error("Ask the person who runs this box for a join code.");
  if (step === 1 && !page.remote) await offerDrives($("#setup-drives"), $("#setup-store"), name);
  if (step < parts.length - 1) return showStep(step + 1);
  const result = await call("setup", { name: name.trim(), password, store: store.trim(), join: join.trim().toUpperCase() });
  form.reset();
  $("#code").textContent = result.code;
  screen("paper");
  if (result.warning) notice(result.warning);
});
$("#show-password").onchange = (event) => { $("#setup-password").type = event.target.checked ? "text" : "password"; };
$("#code-done").onchange = (event) => { $("#code-next").disabled = !event.target.checked; };
$("#code-next").onclick = () => attempt(null, async () => {
  $("#code").textContent = "";
  $("#code-done").checked = false;
  $("#code-next").disabled = true;
  screen("who");
  await comeIn("safe");
});

// comeIn opens the app, or goes back to the start if that isn't possible yet.
async function comeIn(view = "news") {
  location.hash = view;
  shown = "";
  await refresh();
  if (!page.ready) firstScreen();
}

onSubmit("#signin", async (form, { password }) => {
  await call(chosen.needsLock ? "first" : "signin", { id: chosen.id, password });
  form.reset();
  await comeIn();
});
onSubmit("#reset", async (form, { code, store, password }) => {
  await call("reset", { id: chosen.id, code, store: store.trim(), password });
  form.reset();
  await comeIn();
});
onSubmit("#recover", async (form, { store, code, password, join }) => {
  const result = await call("recover", { store: store.trim(), code, password, join: join.trim().toUpperCase() });
  form.reset();
  await comeIn();
  notice(result.warning || "Account restored. Your files can be restored from Backup.");
});
const leftover = (path, button, question, done) => {
  button.onclick = () => {
    if (!$("#moved").reportValidity() || !confirm(question)) return;
    attempt(button, async () => {
      await call(path, { id: chosen.id, password: $("#moved-password").value });
      $("#moved").reset();
      await comeIn();
      notice(done);
    });
  };
};
leftover("back", $("#move-back"), "Only undo this if you never opened your account on the new box. Running both would lose messages.", "You're back on this box.");
leftover("delete", $("#move-delete"), "Delete this copy? This can't be undone. Check that your new box works first. Your backup folders stay.", "Deleted. Your backup folders are still there.");

$("#new-here").onclick = () => showStep(0);
onSubmit("#link", async (form, { code }) => {
  await call("link", { code });
  form.reset();
  await comeIn();
});
$("#use-house").onclick = () => screen("link");
for (const button of document.querySelectorAll(".unlink")) {
  button.onclick = () => {
    if (!confirm("Stop using your household's box on this computer? Your account stays there.")) return;
    attempt(button, async () => { await call("unlink", {}); location.replace(location.pathname); });
  };
}
$("#have-code").onclick = () => screen("recover");
$("#forgot").onclick = () => screen("reset");
for (const button of document.querySelectorAll("#start .back")) {
  button.onclick = () => shownScreen() === "setup" && step > 0 ? showStep(step - 1) : firstScreen();
}
