"use strict";
// News, chat, letters and friends.
const featureNames = { feed: "See my posts", photos: "See photos and videos in my posts", messages: "Message me", groups: "Take part in groups with me", calls: "Call me", watch: "Watch my channel, and videos I share", papers: "Work on documents with me", shop: "See my shop, and order from it", music: "Listen to playlists I share", search: "Find web pages I offer", "phone-id": "See my real phone number" };
let openChat = null; // participants of the chat on screen

const nameOf = (id) => id === page.me ? "You" : page.friends.find((f) => f.id === id)?.name ?? "Former friend";
const faceOf = (id) => face(id, id === page.me ? page.status.name : nameOf(id));
const others = (people) => people.filter((id) => id !== page.me);
const titleOf = (people) => others(people).map(nameOf).join(", ");
const participants = (m) => [...m.to, m.from].sort();
// A new friend gets everything but the phone number, which is always a choice.
const everything = () => Object.fromEntries(page.features.map((f) => [f, f !== "phone-id"]));

// Posts stay in place when something else changes, so that a friend's photo is
// not fetched again and a video keeps playing.
const postNodes = new Map();
function drawNews() {
  drawStories();
  const nodes = page.feed.filter((p) => !isStory(p) && (!onlySaved || isSaved(p))).map((p) => {
    const key = p.author + p.id;
    if (!postNodes.has(key)) postNodes.set(key, drawPost(p));
    drawUnder(p, $(".under-post", postNodes.get(key)));
    if (p.poll) drawPoll(p, $(".poll", postNodes.get(key)));
    drawElsewherePost(p, $(".elsewhere", postNodes.get(key)));
    return postNodes.get(key);
  });
  // A card between every 13 posts, and never more often.
  if (!onlySaved) for (let at = 13, n = 0; at <= nodes.length && page.sponsors.length; at += 14, n++) nodes.splice(at, 0, sponsorCard("news", n, "li"));
  const list = $("#posts");
  if (!nodes.length) {
    const add = el("a", { href: "#friends", className: "button go", textContent: "Add a friend" });
    return void list.replaceChildren(onlySaved ? el("li", { textContent: "You have not saved any posts." })
      : page.friends.length ? el("li", { textContent: "Your friends' posts show up here. Nobody has posted yet, so you can be the first." })
      : el("li", {}, el("p", { textContent: "Your friends' posts show up here. Add a friend to get started." }), add));
  }
  for (const old of [...list.children]) if (!nodes.includes(old)) old.remove();
  nodes.forEach((node, i) => { if (list.children[i] !== node) list.insertBefore(node, list.children[i] ?? null); });
}

// sponsorCard is one of the cards that pay for YourBook. Every box has the same
// list, so nobody learns who sees them.
const sponsorNodes = new Map();
function sponsorCard(where, n, tag) {
  const day = Math.floor(Date.now() / 864e5), c = page.sponsors[(day + n) % page.sponsors.length], key = [where, n, c.link].join(" ");
  if (!sponsorNodes.has(key)) {
    sponsorNodes.set(key, el(tag, { className: "sponsor" }, el("span", { className: "small", textContent: c.affiliate ? "Sponsor. YourBook earns a little if you buy" : "Sponsor" }), el("br"), el("b", { textContent: c.who }), " ", c.text, " ",
      el("a", { href: c.link.startsWith("https://") ? c.link : "#", target: "_blank", rel: "noreferrer noopener sponsored", textContent: "Visit" })));
  }
  return sponsorNodes.get(key);
}

function drawPost(p) {
  const mine = p.author === page.me;
  const body = el("div", { className: "grow" }, el("span", { className: "name" }, nameOf(p.author)), " ", when(p.time));
  if (p.body) body.append(el("p", { className: "text", textContent: p.body }));
  if (p.media?.length) body.append(el("div", { className: "seen" }, ...p.media.map((kind, n) => onlyToLookAt(p, kind, n))), mayKeep(p));
  if (p.poll) body.append(el("div", { className: "poll" }));
  if (p.watch) body.append(sharedFilm(p.watch));
  if (!mine && !p.removed) {
    const ask = el("button", { type: "button", className: "quiet", textContent: "I'm in this, take it down" });
    ask.onclick = () => {
      if (confirm(`Ask ${nameOf(p.author)} to delete this post? They get a private message from you.`)) attempt(ask, async () => {
        await call("send", { kind: "chat", to: [p.author], subject: "", body: `Please delete your post from ${new Date(p.time).toLocaleString()}${p.body ? ` ("${p.body.slice(0, 80)}")` : ""}. I'm in it, and I don't want it shared.` });
        notice("Asked.");
      });
    };
    body.append(el("details", {}, el("summary", { textContent: "More" }), ask));
  }
  if (mine) {
    const remove = el("button", { type: "button", className: "quiet danger", textContent: "Delete" });
    remove.onclick = () => {
      if (confirm("Delete this post for everyone?")) attempt(remove, async () => { await call("unpost", { id: p.id }); await refresh(); });
    };
    body.append(remove, el("div", { className: "elsewhere" }));
  }
  body.append(el("div", { className: "under-post" }));
  return el("li", {}, faceOf(p.author), body);
}

// onlyToLookAt shows a friend's photo or video without any way to save or share
// it. It comes from the friend's own box each time.
function onlyToLookAt(p, kind, n) {
  const src = "/api/media?" + new URLSearchParams(p.from ? { author: p.from, message: p.id, n } : { author: p.author, post: p.id, n });
  const node = kind === "video"
    ? el("video", { src, controls: true, preload: "metadata", disablePictureInPicture: true, disableRemotePlayback: true })
    : el("img", { src, loading: "lazy", alt: `Photo from ${nameOf(p.author ?? p.from)}`, draggable: false });
  if (kind === "video") node.setAttribute("controlslist", "nodownload noremoteplayback");
  node.oncontextmenu = (event) => event.preventDefault();
  node.onerror = () => {
    const again = el("button", { type: "button", className: "missing", textContent: "Can't be shown right now. Try again" });
    again.onclick = () => again.replaceWith(onlyToLookAt(p, kind, n));
    node.replaceWith(again);
  };
  return node;
}

// Photos and videos chosen for the next post, or for the next chat message.
let attached = [];
let attachingTo = "post";
function attachTo(where) {
  if (where === attachingTo) return;
  attached = [];
  drawAttached();
  attachingTo = where;
}
function drawAttached() {
  $(`#${attachingTo}-media`).replaceChildren(...attached.map((item) => {
    const t = tile(item);
    t.title = "Remove " + item.name;
    t.setAttribute("aria-label", t.title);
    t.onclick = () => { attached = attached.filter((i) => i !== item); drawAttached(); };
    return t;
  }));
  $(`#${attachingTo}-note`).hidden = !attached.length;
  const allow = $(`#${attachingTo}-allow-box`), young = page.people.find((p) => p.id === page.person)?.adult;
  if (allow) allow.hidden = !attached.length || Boolean(young);
  if (allow && !attached.length) $("select", allow).value = "";
  $(`#${attachingTo}-body`).required = !attached.length;
  $("#write-young").hidden = !(attachingTo === "write" && page.people.find((p) => p.id === page.person)?.adult);
}
const shareable = (item) => item.kind === "photo" || item.kind === "video";
function attach(item) {
  if (attached.some((i) => i.id === item.id)) return;
  const most = attachingTo === "write" ? 20 : 10;
  if (attached.length >= most) throw new Error(`You can add up to ${most}.`);
  attached.push(item);
  drawAttached();
}
for (const where of ["post", "say", "write"]) $(`#${where}-add`).onclick = (event) => attempt(event.target, async () => {
  attachTo(where);
  const found = await Promise.all((where === "write" ? ["document", "photo", "video", "music", "other"] : ["photo", "video"]).map((kind) => call("library?" + new URLSearchParams({ kind, limit: 60 }))));
  const items = found.flatMap((f) => f.items).sort((a, b) => b.date.localeCompare(a.date));
  $("#picker-empty").hidden = items.length > 0;
  $("#picker-items").replaceChildren(...items.map((item) => {
    const t = tile(item);
    const mark = () => t.setAttribute("aria-pressed", String(attached.some((i) => i.id === item.id)));
    t.onclick = () => attempt(null, async () => {
      if (attached.some((i) => i.id === item.id)) { attached = attached.filter((i) => i.id !== item.id); drawAttached(); } else attach(item);
      mark();
    });
    mark();
    return t;
  }));
  $("#picker").showModal();
});
$("#picker-done").onclick = () => $("#picker").close();

// drawPeople lists friends to tick, and keeps the ones already ticked.
function drawPeople(root) {
  const picked = ticked(root);
  root.replaceChildren(...page.friends.map((f) =>
    el("label", {}, el("input", { type: "checkbox", name: "to", value: f.id, checked: picked.includes(f.id) }), faceOf(f.id), f.name)));
  if (!page.friends.length) root.append(el("a", { href: "#friends", textContent: "Add a friend first" }));
}

const lineNodes = new Map();
function drawLine(m) {
  if (m.kind === "missed") return el("li", {}, el("p", { className: "text", textContent: `Missed call from ${nameOf(m.from)}` }), when(m.sent));
  const line = el("li", { className: m.from === page.me ? "mine" : "" },
    m.to.length > 1 && m.from !== page.me ? el("span", { className: "name" }, nameOf(m.from)) : "");
  if (m.voice) line.append(voiceOf(m));
  if (m.body) line.append(el("p", { className: "text", textContent: m.body }));
  if (m.media?.length) line.append(el("div", { className: "seen" }, ...m.media.map((kind, n) => onlyToLookAt(m, kind, n))), mayKeep(m));
  line.append(when(m.sent));
  if (m.from === page.me) line.append(" ", el("span", { className: "small mark" }));
  return line;
}

// drawChats groups messages by who takes part. There is no separate record of
// a chat: the same people always means the same chat.
function drawChats() {
  const chats = new Map();
  for (const m of page.chat) {
    const key = participants(m).join();
    chats.delete(key); // most recent goes last
    chats.set(key, participants(m));
  }
  if (openChat && !chats.has(openChat.join())) chats.set(openChat.join(), openChat);
  const plus = el("button", { type: "button" }, el("span", { className: "face plus", textContent: "+" }), "New chat");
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
  $("#talk-call").hidden = openChat?.length !== 2;
  $("#talk-call").onclick = (event) => attempt(event.target, () => callFriend(others(openChat)[0]));
  $("#talk-video").hidden = openChat?.length !== 2;
  $("#talk-video").onclick = (event) => attempt(event.target, () => callFriend(others(openChat)[0], true));
  const list = $("#lines");
  // Lines stay in place, like posts, so photos are not fetched again.
  const nodes = (openChat ? page.chat.filter((m) => participants(m).join() === openChat.join()) : []).map((m) => {
    const key = m.from + m.id;
    if (!lineNodes.has(key)) lineNodes.set(key, drawLine(m));
    drawMark(m, $(".mark", lineNodes.get(key)));
    return lineNodes.get(key);
  });
  if (nodes.length !== list.children.length || nodes.some((node, i) => list.children[i] !== node)) {
    list.replaceChildren(...nodes);
    list.scrollTop = list.scrollHeight;
  }
  for (const line of document.querySelectorAll(".waiting")) {
    line.textContent = page.waiting ? `${page.waiting} not delivered yet. They'll arrive when your friends' boxes can be reached.` : "";
  }
}

// drawLetters draws Mail, and keeps open letters open.
function drawLetters() {
  drawPeople($("#write .people"));
  const open = new Set([...document.querySelectorAll(".letter[open]")].map((d) => d.dataset.key));
  $("#mailbox").replaceChildren(...page.mail.toReversed().map((m) => {
    const letter = el("details", { className: "letter", open: open.has(m.from + m.id) },
      el("summary", {}, faceOf(m.from), el("span", { className: "grow" }, el("span", { className: "name" }, m.subject), el("br"),
        el("span", { className: "small", textContent: `${nameOf(m.from)} to ${m.to.map(nameOf).join(", ")}, ` }), when(m.sent))),
      el("p", { className: "text", textContent: m.body }), mailFiles(m));
    letter.dataset.key = m.from + m.id;
    return letter;
  }));
  if (!page.mail.length) $("#mailbox").replaceChildren(el("p", { textContent: "No mail yet." }));
}

// drawApprovals shows friends who wait for an adult, to both sides.
function drawApprovals() {
  const adult = page.people.find((p) => p.id === page.people.find((q) => q.id === page.person)?.adult);
  $("#adult-note").hidden = !adult;
  if (adult) $("#adult-note").textContent = `${adult.name} approves your new friends. They see each new friend's name, but not your messages or posts.`;
  $("#asking").replaceChildren(...page.asking.map((a) => el("li", {}, a.name + " ", el("span", { className: "small", textContent: "Waiting for approval" }))));
  $("#approve").hidden = !page.approve.length;
  $("#approve-list").replaceChildren(...page.approve.map((a) => {
    const answer = (text, yes) => {
      const button = el("button", { type: "button", className: yes ? "" : "quiet danger", textContent: text });
      button.onclick = () => attempt(button, async () => { await call("young-answer", { young: a.young, friend: a.id, yes }); await refresh(); });
      return button;
    };
    return el("li", {}, el("span", {}, `${a.youngName} wants to add ${a.name} `), answer("Approve", true), answer("Turn away", false));
  }));
}

// drawFriends draws each friend with the switches for what they may do.
function drawFriends() {
  drawApprovals();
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
    const remove = el("button", { type: "button", className: "quiet danger", textContent: "Remove friend" });
    remove.onclick = () => {
      if (confirm(`Remove ${f.name}? They lose access to everything at once.`)) {
        attempt(remove, async () => { await call("remove", { id: f.id }); await refresh(); });
      }
    };
    const dial = el("button", { type: "button", className: "quiet", textContent: "Phone number" });
    dial.onclick = () => attempt(dial, async () => { const n = await numberOf(f.id); if (confirm(`Their number is ${n}. Call it with your phone line? Your phone company charges you.`)) await dialNumber(n); });
    const more = el("details", { open: open.has(f.id) }, el("summary", { textContent: "Permissions and safety number" }), switches, dial,
      el("h2", { textContent: "Safety number" }),
      el("p", { textContent: `Read this number to ${f.name} in person or on a call. It should match on both screens.` }),
      el("p", { className: "number", textContent: f.safetyNumber }), remove);
    more.dataset.key = f.id;
    const state = f.untold ? el("span", { className: "small", textContent: "Doesn't know your new identity yet. If this stays, remove them and send a new invite." })
      : f.connection === "near" ? el("span", { className: "linked", textContent: "Online, on your network. Works without internet" })
      : f.connection === "radio" ? el("span", { className: "linked", textContent: "Online, over your HopCell radios. Works without internet" })
      : f.connection === "direct" ? el("span", { className: "linked", textContent: "Online, connected directly" })
      : f.connection === "helped" ? el("span", { className: "linked", textContent: "Online, through a friend's box" })
      : neverHappened(f.seen) ? el("span", { className: "small", textContent: "Not connected yet" })
      : el("span", { className: "small" }, "Last online ", when(f.seen));
    return el("div", { className: "friend" }, faceOf(f.id),
      el("div", { className: "grow" }, el("span", { className: "name" }, f.name), el("br"), state, more));
  }));
  if (!page.friends.length) $("#people").replaceChildren(el("p", { className: "lead", textContent: "No friends yet. Add one to start." }));
}

onSubmit("#post", async (form, { body }) => {
  attachTo("post");
  const also = ticked($("#post-also"));
  const made = await call("post", { body, items: attached.map((i) => i.id), also, allow: $("#post-allow").value, poll: pollLines(), story: $("#post-story").checked });
  if (also.length) attempt(null, loadElsewhere);
  for (const box of document.querySelectorAll("#post-also input")) box.checked = false;
  form.reset();
  attached = [];
  drawAttached();
  await refresh();
  const failed = (made.sent ?? []).filter((s) => s.error);
  if (failed.length) notice(`Your friends have it. ${failed.map((s) => `${siteNamed(s.site)?.name ?? "A site"}: ${s.error}`).join(" ")}`);
  else if (also.length) notice("Posted everywhere you chose.");
});
onSubmit("#say", async (form, { body }) => {
  const items = attachingTo === "say" ? attached.map((i) => i.id) : [];
  await call("send", { kind: "chat", to: others(openChat), body, items, allow: items.length ? $("#say-allow").value : "" });
  form.reset();
  if (items.length) { attached = []; drawAttached(); }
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
  if (!to.length) throw new Error("Choose at least one friend.");
  const items = attachingTo === "write" ? attached.map((i) => i.id) : [];
  await call("send", { kind: "mail", to, subject, body, items });
  form.reset();
  if (items.length) { attached = []; drawAttached(); }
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
      notice("Copied.");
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
  notice("Friend added.");
});
onSubmit("#join", async (_, { code }) => {
  const reply = await call("join", { code, switches: everything() });
  $("#join-reply").value = reply.code;
  $("#join-answer").hidden = false;
  await refresh();
});
