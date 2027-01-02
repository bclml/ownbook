"use strict";
// The Radio room: text messages over a MeshCore radio on the box. They travel
// from radio to radio, without internet. Everyone has their own nickname.
let air = null, openAir = "", airTimer;
const airBytes = (text) => new TextEncoder().encode(text).length;
const airStates = { waiting: "Waiting for its turn", sent: "Sent", delivered: "Delivered", lost: "No answer" };

async function loadRadio() {
  clearTimeout(airTimer);
  air = await call("radio", {});
  drawRadio();
  if (roomNow() === "radio" && air.new && !document.hidden) await call("radio-seen", {});
  if (roomNow() === "radio") airTimer = setTimeout(() => loadRadio().catch(() => {}), 2500);
}

function drawRadio() {
  const r = air.radio, named = Boolean(air.name);
  $("#radio-state").textContent = !r.port ? "No radio is connected to the box. People at home can still write to each other here."
    : !r.on ? r.problem ? `${r.problem[0].toUpperCase()}${r.problem.slice(1)}.` : "Connecting to the radio…"
    : r.resting ? "The radio used its share of the air for this hour. Your messages go out a little later."
    : named ? `You are on the air as ${air.name}.` : "The radio is ready.";
  $("#radio-state").className = r.port && !r.on && r.problem ? "bad" : "small";
  $("#radio-start").hidden = named;
  if (!named && !$("#radio-start input").value && document.activeElement !== $("#radio-start input")) $("#radio-start input").value = page.status.name.split(" ")[0];
  $("#radio-talk").hidden = !named;
  if (!named) return;
  const chat = air.chats.find((c) => c.id === openAir) ?? air.chats[0];
  openAir = chat?.id ?? "";
  const focused = document.activeElement?.closest("#radio-chats button")?.dataset.id;
  $("#radio-chats").replaceChildren(...air.chats.map((c) => {
    const button = el("button", { type: "button" }, c.open ? el("span", { className: "tile" }, icon("channel")) : face(c.id, c.name), el("span", { textContent: c.name }));
    button.dataset.id = c.id;
    button.setAttribute("aria-pressed", String(c.id === openAir));
    if (c.new && c.id !== openAir) button.append(el("span", { className: "count", textContent: c.new, title: `${c.new} new` }));
    button.onclick = () => { openAir = c.id; drawRadio(); $("#radio-lines").scrollTop = 1e9; };
    return el("li", {}, button);
  }));
  if (focused) [...document.querySelectorAll("#radio-chats button")].find((b) => b.dataset.id === focused)?.focus();
  $("#radio-nobody").hidden = air.chats.some((c) => !c.open);
  $("#radio-chat").hidden = !chat;
  if (!chat) return;
  $("#radio-title").textContent = chat.name;
  $("#radio-about").textContent = chat.open ? "Anyone nearby with a MeshCore radio can read this and write here." : chat.home ? "At home, on this box." : chat.blocked ? "You blocked them." : `On the radio. Last heard ${new Date(chat.heard).toLocaleString([], { dateStyle: "medium", timeStyle: "short" })}. Only the two of you can read this.`;
  const list = $("#radio-lines"), atEnd = list.scrollHeight - list.scrollTop - list.clientHeight < 60;
  list.replaceChildren(...air.lines.filter((l) => l.chat === chat.id).map((l) => el("li", { className: l.mine ? "mine" : "" }, face(l.mine ? page.me : chat.open ? l.from || "?" : chat.id, l.mine ? air.name : l.from || "?"),
    el("div", {}, el("span", { className: "name", textContent: l.mine ? "You" : l.from || "Someone" }), " ", when(l.at), el("p", { className: "text", textContent: l.text }),
      l.mine ? el("span", { className: l.state === "lost" ? "small bad" : "small", textContent: airStates[l.state] ?? "" }) : ""))));
  if (atEnd) list.scrollTop = list.scrollHeight;
  $("#radio-say").hidden = chat.blocked;
  airRoom();
  const extra = [];
  if (!chat.open && !chat.home) {
    const block = el("button", { type: "button", className: "quiet", textContent: chat.blocked ? "Unblock" : "Block" });
    block.onclick = () => attempt(block, async () => { await call("radio-block", { chat: chat.id, on: !chat.blocked }); await loadRadio(); });
    extra.push(block);
  }
  if (chat.id !== "Public" && !chat.home) {
    const drop = el("button", { type: "button", className: "quiet danger", textContent: chat.open ? "Leave this channel" : "Remove" });
    drop.onclick = () => { if (confirm(`Remove ${chat.name} and what was said there?`)) attempt(drop, async () => { await call("radio-drop", { chat: chat.id }); openAir = ""; await loadRadio(); }); };
    extra.push(drop);
  }
  $("#radio-chat-more").replaceChildren(...extra);
}

// airRoom tells how much still fits. Radio messages are short.
function airRoom() {
  const chat = air?.chats.find((c) => c.id === openAir), left = (air?.max ?? 0) - (chat?.open ? airBytes(air.name) + 2 : 0) - airBytes($("#radio-say textarea").value.trim());
  $("#radio-left").textContent = left < 0 ? `${-left} too long` : left < 40 ? `${left} left` : "";
  $("#radio-left").className = left < 0 ? "small bad" : "small";
}
$("#radio-say textarea").oninput = airRoom;
onSubmit("#radio-start", async (form, { name }) => { await call("radio-name", { name }); await loadRadio(); });
onSubmit("#radio-rename", async (form, { name }) => { await call("radio-name", { name }); form.reset(); await loadRadio(); notice("You have a new nickname."); });
onSubmit("#radio-join", async (form, { name, key }) => { await call("radio-join", { name, key }); openAir = key ? name.trim() : name.trim().toLowerCase(); form.reset(); await loadRadio(); });
onSubmit("#radio-say", async (form, { body }) => { await call("radio-say", { chat: openAir, body }); form.reset(); await loadRadio(); $("#radio-lines").scrollTop = 1e9; });
$("#radio-hello").onclick = (event) => attempt(event.target, async () => { await call("radio-hello", {}); notice("Radios nearby now learn who you are."); });

// Connecting the radio, in the Hardware room, for whoever runs the box.
async function loadRadioSetup() {
  const s = await call("radio-setup", {}).catch(() => null);
  $("#radio-setup").hidden = $("#link-setup").hidden = !s;
  if (!s) return;
  const r = s.radio, where = $("#radio-region");
  const use = async (port, region = where.value) => { await call("radio-use", { port, region }); setTimeout(() => loadRadioSetup().catch(() => {}), 2500); await refresh(); await loadRadioSetup(); };
  if (!where.options.length) where.append(el("option", { value: "", textContent: "Choose" }), ...s.regions.map((g) => el("option", { value: g.id, textContent: g.name })));
  if (document.activeElement !== where) where.value = r.region ?? "";
  where.onchange = () => { if (r.port) attempt(where, () => use(r.port)); };
  const needs = r.modem || /where you live/.test(r.problem ?? "");
  $("#radio-region-box").hidden = !needs;
  $("#radio-now").textContent = !r.port ? "Plug a MeshCore or HopCell radio into the box, and everyone here can text with radios nearby, without internet." : r.on ? `${r.name || "Your radio"} works${r.mhz ? `, on ${r.mhz} MHz` : ""}. ${r.heard ? `Last heard something ${new Date(r.heard).toLocaleTimeString([], { timeStyle: "short" })}.` : "Nothing heard yet."}` : r.problem ? `${r.problem[0].toUpperCase()}${r.problem.slice(1)}.` : "Connecting…";
  $("#radio-ports").replaceChildren(...(r.port ? [] : s.ports).map((p) => {
    const go = el("button", { type: "button", textContent: "This is my radio" });
    go.onclick = () => attempt(go, () => use(p.id));
    return el("li", {}, el("span", { className: "grow", textContent: p.name }), go);
  }));
  const stop = $("#radio-stop");
  stop.hidden = !r.port;
  stop.onclick = () => attempt(stop, () => use(""));
  $("#radio-wifi").hidden = Boolean(r.port);
  drawLink(s.link);
  clearTimeout(radioAgain); // or each look would start a round of its own
  if (roomNow() === "gear") radioAgain = setTimeout(() => { if (roomNow() === "gear") loadRadioSetup().catch(() => {}); }, r.port && !r.on || s.link.set && !s.link.on ? 3000 : 15000);
}
let radioAgain;

// Neighbours with a box and a HopCell radio, see src/neighbour.
const linkWords = ["Waiting. Their box and their radio have to be on", "Connected", "A tower between you doesn't carry this. Its owner can turn it on", "The tower is saving power, or there is an emergency", "Out of reach of your tower"];
function drawLink(link) {
  const again = !link.set || Boolean(link.problem) && !link.waiting;
  $("#link-pair").hidden = !again;
  $("#link-scan-me").hidden = !link.waiting;
  // The picture stays the same until a radio has it.
  if (link.waiting && !linkDrawn) showLink().catch(() => {});
  if (!link.waiting) linkDrawn = false;
  $("#link-now").textContent = !link.set ? "With a HopCell radio on your Wi-Fi, you and your neighbours can call, back up and share without internet."
    : link.problem ? `${link.problem[0].toUpperCase()}${link.problem.slice(1)}.`
    : link.waiting ? "Waiting for your phone. This changes by itself once you have scanned it."
    : !link.on ? "Connecting…"
    : !link.tower ? "Your radio works, but it isn't on a tower now."
    : link.people.length ? "Your radio works. Friends who live there show up by themselves." : "Your radio works. Add your neighbour under Friends. Once you're friends and they have a radio too, the radios link by themselves.";
  $("#link-people").replaceChildren(...link.people.map((p) => el("li", {}, el("span", { className: "name", textContent: p.name }), el("br"), el("span", { className: p.state === 1 ? "linked" : "small", textContent: linkWords[p.state] ?? "" }))));
  $("#link-by-hand").hidden = !again && !link.waiting;
  $("#link-where").hidden = !link.problem;
  $("#link-stop").hidden = !link.set;
  $("#link-stop").textContent = link.waiting ? "Cancel" : "Stop using it";
}
let linkDrawn = false;
async function showLink() {
  linkDrawn = true;
  try { await drawCode($("#link-qr"), (await call("radio-pair", {})).code); } catch (error) { linkDrawn = false; throw error; }
}
$("#link-pair").onclick = (event) => attempt(event.target, async () => { await showLink(); await loadRadioSetup(); });
onSubmit("#link-form", async (form, { code, port }) => { await call("radio-link", { code, port }); form.reset(); setTimeout(() => loadRadioSetup().catch(() => {}), 2500); await loadRadioSetup(); });
$("#link-stop").onclick = (event) => attempt(event.target, async () => { await call("radio-link", {}); await loadRadioSetup(); });
onSubmit("#radio-wifi form", async (form, { address }) => { await call("radio-use", { port: /:\d/.test(address) ? address.trim() : address.trim() + ":5000", region: $("#radio-region").value }); await loadRadioSetup(); await refresh(); });
