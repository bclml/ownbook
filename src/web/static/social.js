"use strict";
// News, chat, letters and friends.
const featureNames = { feed: "See my news", photos: "See my photos (not ready yet)", messages: "Write to me" };
let openChat = null; // participants of the chat on screen

const nameOf = (id) => id === page.me ? "You" : page.friends.find((f) => f.id === id)?.name ?? "Former friend";
const faceOf = face; // the same face on every box
const others = (people) => people.filter((id) => id !== page.me);
const titleOf = (people) => others(people).map(nameOf).join(", ");
const participants = (m) => [...m.to, m.from].sort();
const everything = () => Object.fromEntries(page.features.map((f) => [f, true]));

function drawNews() {
  const posts = page.feed.map((p) => el("li", {}, faceOf(p.author),
    el("div", { className: "grow" }, el("span", { className: "name" }, nameOf(p.author)), " ", when(p.time),
      el("p", { className: "text", textContent: p.body }))));
  $("#posts").replaceChildren(...(posts.length ? posts : [el("li", { textContent: "No news yet. You could be first!" })]));
}

function drawPeople(root) {
  const picked = ticked(root);
  root.replaceChildren(...page.friends.map((f) =>
    el("label", {}, el("input", { type: "checkbox", name: "to", value: f.id, checked: picked.includes(f.id) }), faceOf(f.id), f.name)));
  if (!page.friends.length) root.append(el("a", { href: "#friends", textContent: "Add a friend first" }));
}

function drawChats() {
  const chats = new Map();
  for (const m of page.chat) {
    const key = participants(m).join();
    chats.delete(key); // most recent goes last
    chats.set(key, participants(m));
  }
  if (openChat && !chats.has(openChat.join())) chats.set(openChat.join(), openChat);
  const plus = el("button", { type: "button" }, el("span", { className: "face plus", textContent: "+" }), "New");
  plus.onclick = () => { openChat = null; $("#start-chat").hidden = false; drawChats(); };
  $("#chats").replaceChildren(...[...chats].reverse().map(([key, people]) => {
    const button = el("button", { type: "button" }, faceOf(others(people)[0] ?? page.me), titleOf(people));
    button.setAttribute("aria-pressed", String(openChat?.join() === key));
    button.onclick = () => { openChat = people; $("#start-chat").hidden = true; drawChats(); };
    return el("li", {}, button);
  }), el("li", {}, plus));
  if (!chats.size) $("#start-chat").hidden = false;
  drawPeople($("#start-chat .people"));
  $("#talk").hidden = !openChat;
  $("#talk-title").textContent = openChat ? titleOf(openChat) : "";
  const list = $("#lines");
  list.replaceChildren(...(openChat ? page.chat.filter((m) => participants(m).join() === openChat.join()) : []).map((m) =>
    el("li", { className: m.from === page.me ? "mine" : "" },
      openChat.length > 2 && m.from !== page.me ? el("span", { className: "name" }, nameOf(m.from)) : "",
      el("p", { className: "text", textContent: m.body }), when(m.sent))));
  list.scrollTop = list.scrollHeight;
  for (const line of document.querySelectorAll(".waiting")) {
    line.textContent = page.waiting ? `${page.waiting} still on the way. They arrive when your friends' boxes can be reached.` : "";
  }
}

function drawLetters() {
  drawPeople($("#write .people"));
  const open = new Set([...document.querySelectorAll(".letter[open]")].map((d) => d.dataset.key));
  $("#mailbox").replaceChildren(...page.mail.toReversed().map((m) => {
    const letter = el("details", { className: "letter", open: open.has(m.from + m.id) },
      el("summary", {}, faceOf(m.from), el("span", { className: "grow" }, el("span", { className: "name" }, m.subject), el("br"),
        el("span", { className: "small", textContent: `${nameOf(m.from)} to ${m.to.map(nameOf).join(", ")}, ` }), when(m.sent))),
      el("p", { className: "text", textContent: m.body }));
    letter.dataset.key = m.from + m.id;
    return letter;
  }));
  if (!page.mail.length) $("#mailbox").replaceChildren(el("p", { textContent: "No letters yet." }));
}

function drawFriends() {
  const open = new Set([...document.querySelectorAll(".friend details[open]")].map((d) => d.dataset.key));
  $("#people").replaceChildren(...page.friends.map((f) => {
    const switches = el("div", {}, ...page.features.map((name) => checkbox(featureNames[name], "feature", name, Boolean(f.switches[name]))));
    switches.onchange = () => attempt(null, async () => {
      try {
        await call("switches", { id: f.id, switches: Object.fromEntries(ticked(switches).map((name) => [name, true])) });
      } finally {
        shown = ""; // redraw from what the box really has
        await refresh();
      }
    });
    const remove = el("button", { type: "button", className: "quiet danger", textContent: `Stop being friends with ${f.name}` });
    remove.onclick = () => {
      if (confirm(`Stop being friends with ${f.name}? They lose access to everything at once.`)) {
        attempt(remove, async () => { await call("remove", { id: f.id }); await refresh(); });
      }
    };
    const more = el("details", { open: open.has(f.id) }, el("summary", { textContent: `What ${f.name} can do` }), switches,
      el("h2", { textContent: "Is it really them?" }),
      el("p", { textContent: `Read this number to ${f.name} in person or on a call. It should match on both screens.` }),
      el("p", { className: "number", textContent: f.safetyNumber }), remove);
    more.dataset.key = f.id;
    const state = f.connection === "direct" ? el("span", { className: "linked", textContent: "Connected directly" })
      : f.connection === "helped" ? el("span", { className: "linked", textContent: "Connected through a friend's box" })
      : neverHappened(f.seen) ? el("span", { className: "small", textContent: "Not connected yet" })
      : el("span", { className: "small" }, "Last here ", when(f.seen));
    return el("div", { className: "friend" }, faceOf(f.id),
      el("div", { className: "grow" }, el("span", { className: "name" }, f.name), el("br"), state, more));
  }));
  if (!page.friends.length) $("#people").replaceChildren(el("p", { className: "lead", textContent: "No friends here yet. Let's add one!" }));
}

onSubmit("#post", async (form, { body }) => { await call("post", { body }); form.reset(); await refresh(); });
onSubmit("#start-chat", async (form) => {
  const to = ticked(form);
  if (!to.length) throw new Error("Tap at least one friend.");
  openChat = [...to, page.me].sort();
  form.reset();
  form.hidden = true;
  drawChats();
  $("#say-body").focus();
});
onSubmit("#say", async (form, { body }) => {
  await call("send", { kind: "chat", to: others(openChat), body });
  form.reset();
  await refresh();
});
$("#say-body").onkeydown = (event) => {
  if (event.key === "Enter" && !event.shiftKey && !event.isComposing) {
    event.preventDefault();
    $("#say").requestSubmit();
  }
};
onSubmit("#write", async (form, { subject, body }) => {
  const to = ticked(form);
  if (!to.length) throw new Error("Tap at least one friend.");
  await call("send", { kind: "mail", to, subject, body });
  form.reset();
  $("#new-letter").open = false;
  await refresh();
});

for (const button of document.querySelectorAll("#friend-ways button")) {
  button.onclick = () => attempt(button, async () => {
    $("#invite").hidden = button.dataset.open !== "invite";
    $("#join").hidden = button.dataset.open !== "join";
    if (button.dataset.open === "invite" && !$("#invite-code").value) {
      $("#invite-code").value = (await call("invite", { code: "", switches: everything() })).code;
    }
  });
}
for (const button of document.querySelectorAll("[data-copy]")) {
  button.onclick = async () => {
    const field = $("#" + button.dataset.copy);
    field.select();
    try {
      await navigator.clipboard.writeText(field.value);
      notice("Copied! Now send it to your friend.");
    } catch {
      notice("Press Ctrl+C (or Cmd+C) to copy it.");
    }
  };
}
$("#accept").onclick = (event) => attempt(event.target, async () => {
  await call("accept", { code: $("#invite-reply").value });
  $("#invite-reply").value = $("#invite-code").value = "";
  $("#invite").hidden = true;
  await refresh();
  notice("You have a new friend!");
});
onSubmit("#join", async (_, { code }) => {
  const reply = await call("join", { code, switches: everything() });
  $("#join-reply").value = reply.code;
  $("#join-answer").hidden = false;
  await refresh();
});
