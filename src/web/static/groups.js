"use strict";
// Groups: text channels and voice rooms for people who share an interest.
let openGroup = "", openChannel = "";

const groupNow = () => page.groups?.find((g) => g.id === openGroup);

function drawGroups() {
  if (!groupNow()) openGroup = page.groups[0]?.id ?? "";
  const group = groupNow();
  $("#group-list").replaceChildren(...page.groups.map((g) => {
    const button = el("button", { type: "button" }, face(g.id, g.name), g.name);
    button.setAttribute("aria-pressed", String(g.id === openGroup));
    button.onclick = () => { openGroup = g.id; openChannel = ""; drawGroups(); };
    return el("li", {}, button);
  }));
  $("#group").hidden = !group;
  $("#group-none").hidden = Boolean(group);
  if (!group) return;
  const mine = group.owner === page.me;
  const helps = mine || group.members.some((m) => m.id === page.me && m.helper);
  if (!group.channels.some((c) => c.id === openChannel)) openChannel = group.channels.find((c) => !c.voice)?.id ?? "";
  $("#group-title").textContent = group.name;
  $("#group-channels").replaceChildren(...group.channels.map((c) => {
    const button = el("button", { type: "button" }, icon(c.voice ? "voice" : "channel"), c.name);
    if (c.voice) button.onclick = () => attempt(button, () => enterRoom(group.id, c.id, `${group.name}: ${c.name}`));
    else {
      button.setAttribute("aria-pressed", String(c.id === openChannel));
      button.onclick = () => { openChannel = c.id; drawGroups(); };
    }
    const inside = c.voice ? insideRooms[group.id]?.[c.id] ?? [] : [];
    return el("li", {}, button, ...inside.map((p) => el("span", { className: "in-room small" }, face(p.id, p.name), p.id === page.me ? "You" : p.name)));
  }));
  const names = Object.fromEntries(group.members.map((m) => [m.id, m.name]));
  const lines = $("#group-lines");
  const atEnd = lines.scrollHeight - lines.scrollTop - lines.clientHeight < 60;
  lines.replaceChildren(...group.lines.filter((l) => l.channel === openChannel).map((l) =>
    el("li", {}, face(l.author, names[l.author] ?? "?"), el("div", {}, el("span", { className: "name", textContent: names[l.author] ?? "Someone who left" }), " ", when(l.sent),
      el("p", { className: "text", textContent: l.body })))));
  if (atEnd) lines.scrollTop = lines.scrollHeight;
  $("#group-say").hidden = !openChannel;

  $("#group-members").replaceChildren(...group.members.map((m) => {
    const row = el("li", {}, face(m.id, m.name), el("span", { className: "grow", textContent: m.id === page.me ? `${m.name} (you)` : m.name }));
    if (m.id === group.owner) row.append(el("span", { className: "small", textContent: "Made this group" }));
    else if (mine) {
      const box = el("input", { type: "checkbox", checked: Boolean(m.helper) });
      box.onchange = () => attempt(box, async () => { await call("group-helper", { group: group.id, who: m.id, on: box.checked }); await refresh(); });
      row.append(el("label", { className: "check small" }, box, " Helps run it"));
    } else if (m.helper) row.append(el("span", { className: "small", textContent: "Helps run it" }));
    if (m.id !== page.me && m.id !== group.owner && (mine || helps && !m.helper)) row.append(groupButton("Remove", `Remove ${m.name} from ${group.name}?`, "group-expel", { group: group.id, who: m.id }));
    return row;
  }));
  $("#group-owner").hidden = !helps;
  const addable = page.friends.filter((f) => !names[f.id]);
  const picked = ticked($("#group-add-people"));
  $("#group-add").hidden = !mine || !addable.length;
  $("#group-add-people").replaceChildren(...addable.map((f) =>
    el("label", {}, el("input", { type: "checkbox", name: "to", value: f.id, checked: picked.includes(f.id) }), faceOf(f.id), f.name)));
  $("#group-channel-list").replaceChildren(...group.channels.map((c) =>
    el("li", {}, el("span", { className: "grow", textContent: c.name }), groupButton("Delete", `Delete ${c.name}?`, "group-channel-del", { group: group.id, channel: c.id }))));
  $("#group-end").replaceChildren(mine
    ? groupButton("Close this group", `Close ${group.name} for everyone?`, "group-close", { group: group.id })
    : groupButton("Leave this group", `Leave ${group.name}?`, "group-leave", { group: group.id }));
}

function groupButton(text, question, path, body) {
  const button = el("button", { type: "button", className: "quiet danger", textContent: text });
  button.onclick = () => { if (confirm(question)) attempt(button, async () => { await call(path, body); await refresh(); }); };
  return button;
}

onSubmit("#group-new", async (form, { name }) => {
  openGroup = (await call("group-new", { name })).id;
  openChannel = "";
  form.reset();
  $("#group-new-box").open = false;
  await refresh();
});
onSubmit("#group-say", async (form, { body }) => {
  await call("group-say", { group: openGroup, channel: openChannel, body });
  form.reset();
  await refresh();
});
$("#group-say textarea").onkeydown = (event) => {
  if (event.key === "Enter" && !event.shiftKey && !event.isComposing) { event.preventDefault(); $("#group-say").requestSubmit(); }
};
onSubmit("#group-add", async (form) => {
  const people = ticked(form);
  if (!people.length) throw new Error("Choose at least one friend.");
  await call("group-invite", { group: openGroup, people });
  form.reset();
  await refresh();
});
onSubmit("#group-channel", async (form, { name, kind }) => {
  await call("group-channel", { group: openGroup, name, voice: kind === "voice" });
  form.reset();
  await refresh();
});

// Who is in each voice room, so that people can drop in. Only asked while the
// group is on the screen.
const insideRooms = {};
setInterval(async () => {
  const group = groupNow();
  if (!page.ready || document.hidden || roomNow() !== "groups" || !group?.channels.some((c) => c.voice)) return;
  let now = {};
  try { now = await call("voice-inside", { group: group.id }) ?? {}; } catch { /* their box is off */ }
  if (JSON.stringify(now) === JSON.stringify(insideRooms[group.id] ?? {})) return;
  insideRooms[group.id] = now;
  drawGroups();
}, 5000);
