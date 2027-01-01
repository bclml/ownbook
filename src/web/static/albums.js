"use strict";
// What the people on one box share with each other: albums, and a place to talk.
let shared = [], openAlbum = "";

const housemates = () => page.people.filter((p) => !p.moved && p.id !== page.person);
const albumFile = (album, item, extra = "") => `/api/album/file?${new URLSearchParams({ album: album.id, id: item.id })}${extra}`;

async function loadAlbums() {
  shared = page.ready ? await call("albums") : [];
  drawAlbums();
}
const albumAction = (button, path, body) => attempt(button, async () => { const out = await call(path, body); await loadAlbums(); return out; });

function drawAlbums() {
  $("#shared").hidden = !housemates().length && !shared.length;
  const album = shared.find((a) => a.id === openAlbum);
  $("#shared-list").replaceChildren(...shared.map((a) => {
    const button = el("button", { type: "button" }, icon("library"), a.name, el("small", { textContent: `${a.items.length} ${a.items.length === 1 ? "item" : "items"}, ${a.members.length} ${a.members.length === 1 ? "person" : "people"}` }));
    button.setAttribute("aria-pressed", String(a.id === openAlbum));
    button.onclick = () => { openAlbum = a.id === openAlbum ? "" : a.id; drawAlbums(); };
    return button;
  }));
  $("#shared-open").hidden = !album;
  if (!album) return;
  const named = (id) => id === page.person ? "You" : album.members.find((m) => m.id === id)?.name ?? "Someone who left";
  $("#shared-name").textContent = album.name;
  $("#shared-items").replaceChildren(...album.items.map((i) => {
    const t = el("button", { type: "button", className: "tile", title: `${i.name}, from ${named(i.by)}` });
    const plain = () => t.replaceChildren(icon(i.kind), el("span", { textContent: i.name }));
    if (i.kind === "photo") {
      const image = el("img", { loading: "lazy", alt: i.name, src: "/api/album/small?" + new URLSearchParams({ album: album.id, id: i.id }) });
      image.onerror = plain;
      t.append(image);
    } else if (i.kind === "video") {
      filmTile(t, i.name, "", "/api/album/file?" + new URLSearchParams({ album: album.id, id: i.id }), "");
    } else plain();
    t.onclick = () => openShared(album, i, named);
    return t;
  }));
  $("#shared-members").replaceChildren(...album.members.map((m) => {
    const row = el("li", {}, face(m.id, m.name), el("span", { className: "grow", textContent: m.id === page.person ? `${m.name} (you)` : m.name }));
    if (m.id === page.person || album.own) {
      const leave = el("button", { type: "button", className: "quiet danger", textContent: m.id === page.person ? "Leave" : "Take out" });
      leave.onclick = () => { if (confirm(m.id === page.person ? `Leave ${album.name}? What you added stays in it. You can copy it to your library first.` : `Take ${m.name} out of ${album.name}?`)) albumAction(leave, "album-leave", { album: album.id, who: m.id }); };
      row.append(leave);
    }
    return row;
  }));
  const addable = housemates().filter((p) => !album.members.some((m) => m.id === p.id));
  const picked = ticked($("#shared-invite-people"));
  $("#shared-invite").hidden = !addable.length;
  $("#shared-invite-people").replaceChildren(...addable.map((p) => el("label", {}, el("input", { type: "checkbox", value: p.id, checked: picked.includes(p.id) }), face(p.fingerprint, p.name), p.name)));
  $("#shared-lines").replaceChildren(...album.lines.map((l) => el("li", {}, face(l.by, named(l.by)), el("div", {}, el("span", { className: "name", textContent: named(l.by) }), " ", when(l.sent), el("p", { className: "text", textContent: l.body })))));
  $("#shared-close").hidden = !album.own;
}

// openShared uses the same viewer as the library, with other buttons.
function openShared(album, item, named) {
  openItem({ ...item, id: "", from: [named(item.by)], albums: [album.name] }, albumFile(album, item));
  $("#viewer-share").hidden = $("#viewer-channel").hidden = true;
  const save = $("#viewer-save");
  save.hidden = item.viewOnly && item.by !== page.person;
  save.href = albumFile(album, item, "&save");
  if (item.by === page.person || album.own) {
    const drop = $("#viewer-drop");
    drop.hidden = false;
    drop.onclick = () => { if (confirm("Take this out of the album? The original stays in the library it came from.")) { $("#viewer").close(); albumAction(null, "album-drop", { album: album.id, who: item.id }); } };
  }
}

$("#viewer-album").onchange = (event) => {
  const album = event.target.value, item = openedItem;
  event.target.value = "";
  if (album) attempt(null, async () => {
    await call("album-add", { album, items: [item.id] });
    await loadAlbums();
    notice("Added to the album.");
  });
};
onSubmit("#shared-new", async (form, { name }) => {
  openAlbum = (await call("album-new", { name })).id;
  form.reset();
  await loadAlbums();
});
onSubmit("#shared-invite", async (form) => {
  const people = ticked(form);
  if (!people.length) throw new Error("Choose at least one person.");
  await call("album-people", { album: openAlbum, people });
  await loadAlbums();
});
onSubmit("#shared-say", async (form, { body }) => {
  await call("album-say", { album: openAlbum, body });
  form.reset();
  await loadAlbums();
});
$("#shared-keep").onclick = (event) => attempt(event.target, async () => {
  const { left } = await call("album-keep", { album: openAlbum });
  await loadShelf();
  notice("Copied to your library." + (left ? ` ${left} can only be looked at, because a young person added them.` : ""));
});
$("#shared-close").onclick = (event) => { if (confirm("Close this album for everyone?")) albumAction(event.target, "album-close", { album: openAlbum }); };

// drawRunning is what whoever runs the box can decide about the others.
function drawRunning() {
  const me = page.people.find((p) => p.id === page.person);
  const asked = me?.leaveBy;
  $("#asked-to-leave").hidden = !asked;
  if (asked) $("#asked-to-leave").textContent = `Whoever runs this box asked you to move out. Take your account with you before ${new Date(asked).toLocaleDateString()}: use "Move to another box" below.`;
  const others = me?.runner ? page.people.filter((p) => p.id !== page.person) : [];
  $("#running").hidden = !others.length;
  const open = new Set([...document.querySelectorAll("#running-people details[open]")].map((d) => d.dataset.key));
  if ($("#running-people").contains(document.activeElement) && document.activeElement.matches("input")) return; // don't disturb typing
  $("#running-people").replaceChildren(...others.map((p) => {
    const limit = el("form", { className: "limit" }, el("label", {}, "Most room for backups, in GB (0 for no limit) ", el("input", { name: "gb", type: "number", min: 0, max: 1048576, required: true, value: p.limitGB ?? 0 })), el("button", { textContent: "Save" }));
    limit.onsubmit = (event) => {
      event.preventDefault();
      attempt($("button", limit), async () => { await call("person-limit", { id: p.id, gb: Number($("input", limit).value) }); await refresh(); notice("Saved."); });
    };
    const can = featureBoxes(p.without);
    can.onchange = () => attempt(null, async () => {
      try { await call("person-features", { id: p.id, without: switchedOff(can) }); notice("Saved."); } finally { document.activeElement?.blur(); shown = ""; await refresh(); }
    });
    const act = (text, question, path, body) => {
      const button = el("button", { type: "button", className: "quiet danger", textContent: text });
      button.onclick = () => { if (!question || confirm(question)) attempt(button, async () => { await call(path, { id: p.id, ...body }); await refresh(); }); };
      return button;
    };
    const due = p.moved || p.leaveBy && Date.parse(p.leaveBy) < Date.now();
    const box = el("details", { open: open.has(p.id) }, el("summary", { textContent: p.name }), p.moved ? "" : can, limit,
      p.leaveBy ? el("p", { className: "small", textContent: `Asked to move out by ${new Date(p.leaveBy).toLocaleDateString()}.` }) : "",
      p.leaveBy ? act("They can stay", "", "person-leave", { on: false }) : p.moved ? "" : act("Ask them to move out", `${p.name} gets 30 days to take their account, messages and files to another box. Ask them?`, "person-leave", { on: true }),
      due ? act("Remove their account", `This deletes ${p.name}'s account on this box: friends, messages and settings. Their backup folder stays. This can't be undone. Remove it?`, "person-remove", {}) : "");
    box.dataset.key = p.id;
    return box;
  }));
}

async function loadSpace() {
  const { used, limit } = await call("space");
  $("#space").textContent = limit ? `You use ${sizeText(used)} of your ${sizeText(limit)} on this box.` : `Your backups take ${sizeText(used)} on this box.`;
}
