"use strict";
// A forgotten password: friends or family see a PIN, and pass it on once they
// are sure who is asking.
let rescuerNow = null; // who was asked

// In the settings: who can help me.
function drawRescue() {
  const chosen = new Map(safeNow.rescue.map((r) => [r.id, r.ready]));
  const family = page.people.filter((p) => p.id !== page.person && !p.adult && !p.moved);
  const people = [...family.map((p) => ({ id: p.id, name: p.name, kind: "family", face: face(p.fingerprint || p.id, p.name) })), ...page.friends.map((f) => ({ id: f.id, name: f.name, kind: "friends", face: faceOf(f.id) }))];
  const waiting = people.filter((p) => chosen.get(p.id) === false).map((p) => p.name);
  $("#rescue-now").textContent = !people.length ? "Add a friend first, or someone else to this box."
    : !chosen.size ? "You haven't chosen anyone yet. If you forget your password now, nobody can open your account."
    : waiting.length ? `Waiting until ${waiting.join(" and ")} can get their part. ${waiting.length > 1 ? "They have" : "That person has"} to be signed in.` : "All set.";
  $("#rescue-set").hidden = !people.length;
  if ($("#rescue-set").contains(document.activeElement)) return;
  $("#rescue-people").replaceChildren(...people.map((p) => el("label", {}, el("input", { type: "checkbox", name: p.kind, value: p.id, checked: chosen.has(p.id) }), p.face, p.name)));
}
onSubmit("#rescue-set", async (form, { password }) => {
  const picked = (kind) => [...form.querySelectorAll(`input[name=${kind}]:checked`)].map((i) => i.value);
  await call("rescue-set", { password, friends: picked("friends"), family: picked("family") });
  form.reset();
  document.activeElement?.blur();
  await loadSafety();
  notice("Saved.");
});

// Someone I help needs a PIN.
function drawPleas() {
  $("#pleas").replaceChildren(...(page.pleas ?? []).map((p) => {
    const no = el("button", { type: "button", className: "danger", textContent: `It isn't ${p.name}` });
    no.onclick = () => attempt(no, async () => { await call("rescue-refuse", { who: p.key }); await refresh(); notice("Good that you checked. Nobody gets in with this PIN."); });
    return el("div", { className: "warning plea", role: "alert" }, el("h2", { textContent: `${p.name} forgot their password` }),
      el("p", { textContent: `Only give them this PIN once you are sure that you are really talking to ${p.name}. Meet them, or call them yourself and check that you know the voice. Don't send it in a message.` }),
      el("output", { className: "pin", textContent: `${p.pin.slice(0, 3)} ${p.pin.slice(3)}` }), no);
  }));
}

// Someone wants to join the box I run.
const joinerNodes = new Map(); // kept, so that ticks stay while the page is drawn again
function drawJoiners() {
  const now = page.joiners ?? [];
  for (const key of joinerNodes.keys()) if (!now.some((j) => j.key === key)) joinerNodes.delete(key);
  for (const j of now) if (!joinerNodes.has(j.key)) joinerNodes.set(j.key, joinerCard(j));
  const nodes = [...joinerNodes.values()];
  if (nodes.length !== $("#joiners").children.length || nodes.some((n, i) => $("#joiners").children[i] !== n)) $("#joiners").replaceChildren(...nodes);
}
function joinerCard(j) {
  const young = checkbox("This is a young person, and I approve their new friends", "young", "young", false);
  const can = featureBoxes();
  const reply = (text, className, yes) => {
    const button = el("button", { type: "button", className, textContent: text });
    button.onclick = () => attempt(button, async () => {
      await call("join-answer", { key: j.key, yes, young: $("input", young).checked, without: switchedOff(can) });
      await refresh();
      notice(yes ? `${j.name} can join now.` : "They were told no.");
    });
    return button;
  };
  return el("div", { className: "warning plea", role: "alert" }, el("h2", { textContent: `${j.name} wants to join this box` }),
    el("p", { textContent: "Only allow it if you know who is asking right now. They get their own locked account, and can't see your things." }),
    el("details", {}, el("summary", { textContent: "Choose what they can use" }), can, young),
    reply("Allow", "go", true), " ", reply("No", "", false));
}

// Before signing in: I forgot mine.
$("#forgot").onclick = (event) => attempt(event.target, async () => {
  const people = await call("forgot", { id: chosen.id });
  rescuerNow = null;
  $("#rescue-pin").hidden = true;
  $("#rescue-busy").textContent = "";
  $("#rescue-pick").hidden = !people.length;
  $("#rescue-none").hidden = Boolean(people.length);
  $("#rescue-who").replaceChildren(...people.map((p) => {
    const button = el("button", { type: "button" }, face(page.people.find((q) => q.id === p.id)?.fingerprint || p.id, p.name), p.name);
    button.onclick = () => attempt(button, async () => {
      $("#rescue-busy").textContent = `Looking for ${p.name}. This can take a minute.`;
      try {
        await call("forgot-ask", { id: chosen.id, who: p.id });
      } finally {
        $("#rescue-busy").textContent = "";
      }
      rescuerNow = p;
      $("#rescue-name").textContent = p.name;
      $("#rescue-pin").hidden = false;
      $("#rescue-code").focus();
    });
    return button;
  }));
  screen("rescue");
});
onSubmit("#rescue", async (form, { pin, password }) => {
  if (!rescuerNow) throw new Error("First choose who can help.");
  if (password !== $("#rescue-again").value) throw new Error("The two passwords are not the same.");
  await call("forgot-pin", { id: chosen.id, who: rescuerNow.id, pin: pin.replace(/\D/g, ""), password });
  form.reset();
  await comeIn();
  notice("Welcome back. Your new password works from now on.");
});
$("#rescue-three").onclick = () => $("#lost-code").click();
