"use strict";
// Everything before someone is inside: who are you, secret words, moving in.
const startScreens = ["who", "signin", "moved", "welcome", "setup", "link", "away", "recover", "rescue", "friends-help"];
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
  for (const id of ["#join-box", "#recover-join-box", "#ask-join-box"]) $(id).hidden = !page.people.length;
  $("#faces").replaceChildren(...page.people.map((person) => {
    const button = el("button", { type: "button" }, face(person.fingerprint || person.id, person.name), person.name);
    if (person.moved) button.append(el("small", { textContent: "Moved" }));
    button.onclick = () => choose(person);
    return el("li", {}, button);
  }));
  if (page.people.length) screen("who");
  else if (inApp && !page.remote) screen("welcome");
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
const setupSteps = () => [...document.querySelectorAll("#setup > [data-step]")].slice(0, page.remote || page.placed && inApp ? 2 : 3);

// Setting up asks one thing at a time.
function showStep(n) {
  step = n;
  const steps = setupSteps();
  $("#steps").replaceChildren(...steps.map((_, i) => el("i", { className: i <= n ? "done" : "" })));
  document.querySelectorAll("#setup > [data-step]").forEach((part, i) => { part.hidden = i !== n; });
  $("#setup .go").textContent = n === steps.length - 1 ? "Finish" : "Next";
  $("#have-code").hidden = n > 0;
  $("#use-house").hidden = n > 0 || page.people.length > 0 || Boolean(page.remote);
  $("#setup .back").hidden = n === 0 && !page.people.length && !(inApp && !page.remote);
  screen("setup");
  $("input:not([type=checkbox],[type=radio])", steps[n])?.focus();
}

// offerDrives suggests where backups could go, best choice first.
async function offerDrives(root, field, person) {
  const { drives } = await call("places?name=" + encodeURIComponent(person));
  const setup = root.id === "setup-drives", place = (d) => setup ? d.folder : d.store;
  root.replaceChildren(...drives.map((d, i) =>
    card("radio", "drive", place(d), i === 0, d.main ? "computer" : "drive", d.name, [d.free ? `${sizeText(d.free)} free` : "", d.main ? "Lost if this device breaks" : ""].filter(Boolean).join(". "))));
  if (drives.length) field.value = place(drives[0]);
  // A copy on the same drive helps little and takes much room, so it isn't suggested.
  const everything = (store) => { $("#setup-all").checked = !inApp && drives.some((d) => place(d) === store && !d.main); $("#setup-place").textContent = store; };
  if (setup) everything(field.value);
  root.onchange = (event) => { field.value = event.target.value; if (setup) everything(field.value); };
}

$("#setup").noValidate = true; // each step is checked by itself
let backUpAll = false; // chosen while setting up
$("#setup-choose").onclick = () => chooseFolder(async (path) => {
  $("#setup-folder").value = path;
  $("#setup-place").textContent = path;
  $("#setup-drives").querySelectorAll("input").forEach((input) => { input.checked = false; });
});
onSubmit("#setup", async (form, { name, password, folder, join }) => {
  const parts = setupSteps();
  const wrong = [...parts[step].querySelectorAll("input")].find((input) => !input.validity.valid);
  if (wrong) {
    const details = wrong.closest("details");
    if (details) details.open = true;
    wrong.reportValidity();
    return;
  }
  if (step === 0 && page.people.length && !join.trim()) {
    join = $("#setup-join").value = await askToJoin(name);
    if (!join) return; // they went somewhere else meanwhile
  }
  if (step === 1 && !page.remote) {
    const where = [...parts[2].children].filter((part) => !part.matches(".check,h1")); // chosen already on a shared box
    where.forEach((part) => { part.hidden = Boolean(page.placed); });
    $("h1", parts[2]).textContent = page.placed ? "Back up your files?" : "Where should backups go?";
    if (!page.placed) await offerDrives($("#setup-drives"), $("#setup-folder"), name);
  }
  if (step === 1 && password !== $("#setup-again").value) throw new Error("The two passwords are not the same.");
  if (step < parts.length - 1) return showStep(step + 1);
  const result = await call("setup", { name: name.trim(), password, folder, join: join.trim().toUpperCase() });
  backUpAll = !page.remote && !inApp && $("#setup-all").checked;
  form.reset();
  await comeIn("safe");
  if (result.warning) notice(result.warning);
  if (!backUpAll) return;
  backUpAll = false;
  const folders = places.folders.map((f) => f.path);
  if (folders.length) await changePlan({ folders });
  $("#safe-now").click();
});
// askToJoin waits until whoever runs the box lets this person in.
async function askToJoin(name) {
  const { code: secret } = await call("join-ask", { name });
  const runs = page.people.find((p) => p.runner)?.name ?? "the person who runs this box";
  $("#join-wait").textContent = `Waiting for ${runs} to let you in. They see your question in their YourBook.`;
  try {
    while (shownScreen() === "setup" && step === 0) {
      const { code } = await call("join-wait", { code: secret });
      if (code) return code;
      await new Promise((done) => setTimeout(done, 2000));
    }
    return "";
  } finally {
    $("#join-wait").textContent = "";
  }
}
$("#show-password").onchange = (event) => { $("#setup-password").type = $("#setup-again").type = event.target.checked ? "text" : "password"; };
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
  $("#link-busy").textContent = "Connecting. This can take half a minute.";
  try {
    await call("link", { code });
  } finally {
    $("#link-busy").textContent = "";
  }
  form.reset();
  askedToLink = false;
  page = { ready: false, people: [] }; // nothing of the account that was here
  // The box signs in a device that its owner linked. Otherwise, a password.
  const known = await call("greet", {}).then(() => true, () => false);
  await comeIn(inApp ? "safe" : undefined);
  if (!page.ready) {
    if (page.people.length === 1) choose(page.people[0]);
    return notice("Linked. Now sign in with your password from the computer.");
  }
  notice(known ? "Linked, and signed in." : "Linked.");
  if (inApp) await startPhotos();
  else await askToHelp();
});
function askToLink() {
  $("#link-title").textContent = inApp ? "Link to your computer" : "Use your household's box";
  $("#link-typed").open = !inApp;
  $("#link-scan").classList.toggle("go", Boolean(inApp));
  screen("link");
}
$("#use-house").onclick = askToLink;
$("#phone-alone").onclick = () => showStep(0);
for (const button of document.querySelectorAll(".link-phone")) {
  button.onclick = () => {
    if (page.ready && !confirm("What you made on this phone stays here, but you won't see it while the phone is linked. Your photos aren't touched. Continue?")) return;
    askedToLink = page.ready;
    askToLink();
  };
}
for (const button of document.querySelectorAll(".unlink")) {
  button.onclick = () => {
    if (!confirm(`Stop using your household's box on ${thisDevice}? Your account stays there.`)) return;
    attempt(button, async () => { await call("unlink", {}); location.replace(location.pathname); });
  };
}
for (const button of document.querySelectorAll("#start .back")) {
  button.onclick = () => {
    if (shownScreen() === "setup" && step > 0) return showStep(step - 1);
    askedToLink = false;
    if (!page.ready) return firstScreen();
    screen("who"); // already inside, and only looked at how to link
    attempt(null, () => comeIn("safe"));
  };
}
