"use strict";
// A page for guests at home, and what whoever runs the box lets them use.
const heaps = { "Added by hand": "Photos I added by hand", "From guests": "Photos that guests left" };
async function loadVisitors() {
  const runs = Boolean(page.people.find((p) => p.id === page.person)?.runner);
  $("#visitors").hidden = !runs;
  if (!runs) return;
  const [now, shelfNow] = await Promise.all([call("visitors", {}), call("library?limit=1")]);
  const form = $("#visitors-form"), tick = (name, id, text, on) => checkbox(text, name, id, on);
  form.elements.music.checked = now.can.music;
  form.elements.leave.checked = now.can.leave;
  const things = now.things.filter((t) => !t.hidden);
  $("#visitors-things").replaceChildren(...things.map((t) => tick("thing", t.id, `Switch ${t.name}`, (now.can.things ?? []).includes(t.id))));
  $("#visitors-albums").replaceChildren(...[...shelfNow.from.filter((f) => heaps[f]), ...shelfNow.albums].map((a) => tick("album", a, heaps[a] ?? a, (now.can.albums ?? []).includes(a))));
  if (!$("#visitors-albums").children.length) $("#visitors-albums").textContent = "You have no albums yet. Photos that you add in Library can be shown too.";
  $("#visitors-save").textContent = now.on ? "Save" : "Let guests in";
  $("#visitors-off").hidden = !now.on;
  $("#visitors-on").hidden = !now.on || !now.address;
  if (now.on && now.address) {
    $("#visitors-address").textContent = now.address.replace(/^http:\/\/|\/$/g, "");
    await drawCode($("#visitors-qr"), now.address);
  }
}
async function setVisitors(on) {
  const form = $("#visitors-form"), picked = (name) => [...form.querySelectorAll(`input[name=${name}]:checked`)].map((i) => i.value);
  await call("visitors-set", { on, can: { music: form.elements.music.checked, leave: form.elements.leave.checked, things: picked("thing"), albums: picked("album") } });
  await loadVisitors();
  notice(on ? "Guests can use this now." : "Guests can't use anything now.");
}
onSubmit("#visitors-form", () => setVisitors(true));
$("#visitors-off").onclick = (event) => attempt(event.target, () => setVisitors(false));
