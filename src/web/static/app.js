"use strict";
const featureNames = { feed: "See my feed", photos: "See my photos (not ready yet)", messages: "Send me messages and mail" };
const views = ["backup", "feed", "messages", "mail", "friends"];
let page = { ready: false };
let shown = "";
let openChat = null; // participants of the chat on screen

const nameOf = (id) => id === page.me ? "You" : page.friends.find((f) => f.id === id)?.name ?? "Former friend";
const others = (people) => people.filter((id) => id !== page.me);
const titleOf = (people) => others(people).map(nameOf).join(", ");
const participants = (m) => [...m.to, m.from].sort();
const switchesFrom = (root) => Object.fromEntries(ticked(root).map((f) => [f, true]));

async function refresh() {
  const next = await call("page");
  const text = JSON.stringify(next);
  if (text === shown) return;
  const first = !page.ready && next.ready;
  const busyBefore = page.status?.busy;
  page = next;
  shown = text;
  if (!page.ready) {
    $("#welcome").hidden = false;
    return;
  }
  if (!$("#code-page").hidden) return;
  $("#welcome").hidden = true;
  $("#app").hidden = false;
  if (first) {
    fillPlan();
    for (const box of document.querySelectorAll(".features")) {
      box.replaceChildren(...page.features.map((f) => checkbox(featureNames[f], "feature", f, true)));
    }
  }
  if (first || (busyBefore && !page.status.busy)) loadVersions();
  drawBackup();
  drawFeed();
  drawChats();
  drawMail();
  drawFriends();
}

function show() {
  const view = views.includes(location.hash.slice(1)) ? location.hash.slice(1) : "backup";
  for (const name of views) {
    $("#" + name).hidden = name !== view;
    const link = $(`nav a[href="#${name}"]`);
    if (name === view) link.setAttribute("aria-current", "page");
    else link.removeAttribute("aria-current");
  }
  scrollTo(0, 0);
}

function fillPlan() {
  const form = $("#plan"), plan = page.status.plan;
  form.folders.value = (plan.folders ?? []).join("\n");
  form.store.value = plan.store;
  form.second.value = plan.second;
  form.hours.value = plan.hours;
}

function drawBackup() {
  const { last, plan, busy } = page.status;
  const problems = last.problems ?? [];
  const title = $("#backup-title"), detail = $("#backup-detail");
  detail.replaceChildren();
  if (busy) {
    title.textContent = "Working…";
    detail.append("You can keep using Ownbook.");
  } else if (!plan.folders?.length) {
    title.textContent = "Nothing is backed up yet";
    detail.append("Choose your folders below to start.");
  } else if (neverHappened(last.finished)) {
    title.textContent = "Ready for the first backup";
  } else if (problems.length) {
    title.textContent = "The last backup had problems";
    detail.append("Finished ", when(last.finished), ".");
  } else if (!plan.second || neverHappened(last.secondCopy)) {
    title.textContent = "You have only one copy";
    detail.append("Backed up ", when(last.finished), ". Add a second copy on another drive so that one failure can't lose everything.");
  } else {
    title.textContent = "Backed up, with a second copy";
    detail.append(`${countFiles(last.files)}, finished `, when(last.finished), ".");
  }
  $("#backup-problems").replaceChildren(...problems.map((p) => el("li", { textContent: p })));
  $("#backup-now").disabled = busy || !plan.folders?.length;
}

async function loadVersions() {
  const select = $("#restore-id");
  try {
    const { versions, warning } = await call("versions");
    select.replaceChildren(...versions.map((v) => el("option", {
      value: v.id, textContent: `${new Date(v.time).toLocaleString()}, ${v.source}, ${countFiles(v.files)}`,
    })));
    if (warning) notice(warning);
  } catch (error) {
    select.replaceChildren();
    notice(error.message);
  }
}

function drawFeed() {
  const posts = page.feed.map((p) => el("li", {},
    el("div", { className: "who" }, nameOf(p.author), when(p.time)),
    el("p", { className: "text", textContent: p.body })));
  $("#posts").replaceChildren(...(posts.length ? posts : [el("li", { textContent: "No posts yet." })]));
}

function drawPeople(root) {
  const chosen = ticked(root);
  root.replaceChildren(...(page.friends.length
    ? page.friends.map((f) => checkbox(f.name, "to", f.id, chosen.includes(f.id)))
    : ["Add a friend first."]));
}

function drawChats() {
  const chats = new Map();
  for (const m of page.chat) {
    const key = participants(m).join();
    chats.delete(key); // most recent goes last
    chats.set(key, participants(m));
  }
  $("#chats").replaceChildren(...[...chats].reverse().map(([key, people]) => {
    const button = el("button", { type: "button", textContent: titleOf(people) });
    button.setAttribute("aria-pressed", String(openChat?.join() === key));
    button.onclick = () => { openChat = people; drawChats(); };
    return el("li", {}, button);
  }));
  drawPeople($("#start-chat .people"));
  $("#chat-send").hidden = !openChat;
  $("#chat-title").textContent = openChat ? titleOf(openChat) : chats.size ? "Choose a chat" : "No messages yet";
  const list = $("#chat-lines");
  list.replaceChildren(...(openChat ? page.chat.filter((m) => participants(m).join() === openChat.join()) : []).map((m) =>
    el("li", { className: m.from === page.me ? "mine" : "" },
      el("div", { className: "who" }, nameOf(m.from), when(m.sent)),
      el("p", { className: "text", textContent: m.body }))));
  list.scrollTop = list.scrollHeight;
  for (const line of document.querySelectorAll(".waiting")) {
    line.textContent = page.waiting ? `${page.waiting} not delivered yet. They will be sent when your friends' boxes can be reached.` : "";
  }
}

function drawMail() {
  drawPeople($("#write-mail .people"));
  const open = new Set([...document.querySelectorAll(".letter[open]")].map((d) => d.dataset.key));
  $("#letters").replaceChildren(...page.mail.toReversed().map((m) => {
    const letter = el("details", { className: "letter", open: open.has(m.from + m.id) },
      el("summary", {}, el("span", { className: "who" }, m.subject, when(m.sent)),
        el("span", { className: "hint", textContent: `${nameOf(m.from)} to ${m.to.map(nameOf).join(", ")}` })),
      el("p", { className: "text", textContent: m.body }));
    letter.dataset.key = m.from + m.id;
    return letter;
  }));
  if (!page.mail.length) $("#letters").replaceChildren(el("p", { textContent: "No letters yet." }));
}

function drawFriends() {
  $("#people").replaceChildren(...page.friends.map((f) => {
    const switches = el("div", { className: "features" }, ...page.features.map((name) =>
      checkbox(featureNames[name], "feature", name, Boolean(f.switches[name]))));
    switches.onchange = () => attempt(null, async () => {
      try {
        await call("switches", { id: f.id, switches: switchesFrom(switches) });
      } finally {
        shown = ""; // redraw from what the box really has
        await refresh();
      }
    });
    const remove = el("button", { type: "button", className: "quiet", textContent: "Remove friend" });
    remove.onclick = () => {
      if (confirm(`Remove ${f.name}? They will lose access to everything at once.`)) {
        attempt(remove, async () => { await call("remove", { id: f.id }); await refresh(); });
      }
    };
    const seen = f.connection === "direct" ? "Connected directly"
      : f.connection === "helped" ? "Connected through a friend's box"
      : neverHappened(f.seen) ? "Not connected yet"
      : el("span", {}, "Last connected ", when(f.seen));
    return el("div", { className: "person" },
      el("div", { className: "who" }, f.name, el("small", {}, seen)),
      el("p", { className: "hint", textContent: `${f.name} can:` }), switches,
      el("details", {}, el("summary", { textContent: "Check it's really them" }),
        el("p", { textContent: `Read this number to ${f.name} in person or on a call. It should match on both screens.` }),
        el("p", { className: "number", textContent: f.safetyNumber }), remove));
  }));
  if (!page.friends.length) $("#people").replaceChildren(el("p", { textContent: "No friends yet. Invite someone, or answer an invite." }));
  $("#helper").checked = page.status.helper;
  $("#helper-note").textContent = page.status.helperPending ? "This changes the next time Ownbook starts." : "";
}

onSubmit("#setup", async (_, { name, store }) => {
  const result = await call("setup", { name, store });
  $("#welcome").hidden = true;
  $("#code-page").hidden = false;
  $("#code").textContent = result.code;
  if (result.warning) notice(result.warning);
});
$("#code-done").onchange = (event) => { $("#code-next").disabled = !event.target.checked; };
$("#code-next").onclick = () => {
  $("#code").textContent = "";
  $("#code-page").hidden = true;
  page = { ready: false };
  shown = "";
  attempt(null, refresh);
};
onSubmit("#recover", async (_, { store, code }) => {
  const result = await call("recover", { store, code });
  if (result.warning) notice(result.warning);
  await refresh();
});
onSubmit("#plan", async (_, { folders, store, second, hours }) => {
  await call("plan", { folders: folders.split("\n").map((f) => f.trim()).filter(Boolean), store: store.trim(), second: second.trim(), hours: Number(hours) });
  await refresh();
  fillPlan();
  loadVersions();
  notice("Saved.");
});
$("#backup-now").onclick = (event) => attempt(event.target, async () => {
  await call("backup", {});
  page.status.busy = true;
  drawBackup();
  await new Promise((done) => setTimeout(done, 500));
  shown = "";
  await refresh();
  loadVersions();
});
onSubmit("#restore", async (_, { id, path, into }) => {
  const result = await call("restore", { id, path: path.trim(), into: into.trim() });
  notice(`Restored ${countFiles(result.files)}.` + (result.problems.length ? ` Not restored: ${result.problems.join("; ")}` : ""));
});
onSubmit("#post", async (form, { body }) => { await call("post", { body }); form.reset(); await refresh(); });
onSubmit("#start-chat", async (form) => {
  const to = ticked(form);
  if (!to.length) throw new Error("Choose at least one friend.");
  openChat = [...to, page.me].sort();
  form.reset();
  $("#new-chat").open = false;
  drawChats();
  $("#chat-body").focus();
});
onSubmit("#chat-send", async (form, { body }) => {
  await call("send", { kind: "chat", to: others(openChat), body });
  form.reset();
  await refresh();
});
onSubmit("#write-mail", async (form, { subject, body }) => {
  const to = ticked(form);
  if (!to.length) throw new Error("Choose at least one friend.");
  await call("send", { kind: "mail", to, subject, body });
  form.reset();
  $("#new-mail").open = false;
  await refresh();
});
onSubmit("#invite", async (form) => {
  const { code } = await call("invite", { code: "", switches: switchesFrom($(".features", form)) });
  $("#invite-code").value = code;
  $("#invite-code").select();
});
$("#accept").onclick = (event) => attempt(event.target, async () => {
  await call("accept", { code: $("#invite-reply").value });
  $("#invite-reply").value = $("#invite-code").value = "";
  await refresh();
  notice("Friend added.");
});
onSubmit("#join", async (form, { code }) => {
  const reply = await call("join", { code, switches: switchesFrom($(".features", form)) });
  $("#join-code").value = "";
  $("#join-reply").value = reply.code;
  $("#join-reply").select();
  await refresh();
});
$("#helper").onchange = (event) => attempt(null, async () => { await call("helper", { on: event.target.checked }); await refresh(); });

addEventListener("hashchange", show);
show();
attempt(null, refresh);
setInterval(() => refresh().catch((error) => notice(error.message)), 4000);
