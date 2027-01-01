"use strict";
// Accounts on other sites: copying files from them, and posting to them.
let online = { sites: [], accounts: [], back: "" };
const siteNamed = (id) => online.sites.find((s) => s.id === id);

async function loadOnline() {
  online = await call("online-list", {});
  drawOnline();
}
function drawOnline() {
  $("#cloud-here").replaceChildren(...(places?.cloud ?? []).map((c) => el("li", {}, el("b", { textContent: c.name }), " ", c.path)));
  const list = $("#online-accounts");
  list.replaceChildren(...online.accounts.map((a) => {
    const site = siteNamed(a.site);
    const note = a.problem ? a.problem : site.posts ? "You can post here from your feed" : neverHappened(a.copied) ? "Not copied yet" : `${countFiles(a.files)}, copied ${new Date(a.copied).toLocaleString()}`;
    const row = el("li", { className: "friend" }, el("span", { className: "grow" }, el("b", { textContent: site.name }), ` ${a.name}`, el("br"), el("span", { className: "small", textContent: note })));
    if (site.files) {
      const copy = el("button", { type: "button", textContent: "Copy now" });
      copy.onclick = () => attempt(copy, async () => { await call("online-copy", { id: a.id }); notice("Copying. This can take hours the first time. Keep YourBook open."); });
      row.append(copy);
    }
    const remove = el("button", { type: "button", className: "quiet danger", textContent: "Disconnect" });
    remove.onclick = () => {
      if (confirm(`Disconnect ${site.name}? What was already copied stays in your backup.`)) attempt(remove, async () => { await call("online-remove", { id: a.id }); await loadOnline(); });
    };
    row.append(remove);
    return row;
  }));
  const pick = $("#online-site");
  if (!pick.options.length) pick.replaceChildren(...online.sites.map((s) => el("option", { value: s.id, textContent: s.name })));
  drawOnlineForm();
  const posting = online.accounts.filter((a) => siteNamed(a.site).posts);
  const ticks = new Set(ticked($("#post-also")));
  $("#post-also").replaceChildren(...posting.map((a) => el("label", { className: "check" },
    el("input", { type: "checkbox", value: a.id, checked: ticks.has(a.id) }), ` Also on ${siteNamed(a.site).name}, where others can see and share it`)));
}
function drawOnlineForm() {
  const site = siteNamed($("#online-site").value);
  if (!site) return;
  $("#online-help").textContent = site.ready ? "You sign in on the site's own page. YourBook never sees your password." : site.help;
  for (const need of ["server", "user", "secret", "app"]) $("#online-" + need).hidden = !site.needs.includes(need) || need === "app" && site.ready;
  $("#online-connect button").hidden = Boolean(site.byHand);
  $("#online-reddit").hidden = site.id !== "reddit";
  $("#online-back").textContent = online.back;
}
$("#online-site").onchange = drawOnlineForm;
onSubmit("#online-connect", async (form, v) => {
  const { page: address } = await call("online-connect", v);
  for (const name of ["secret", "appKey"]) form.elements[name].value = "";
  if (!address) {
    await loadOnline();
    return notice("Connected.");
  }
  if (!address.startsWith("https://")) throw new Error("The site gave an address that can't be opened.");
  $("#online-finish").hidden = false;
  $("#online-page").href = address;
});
onSubmit("#online-finish", async (form, { code }) => {
  await call("online-finish", { code });
  form.reset();
  form.hidden = true;
  await loadOnline();
  notice("Connected.");
});
