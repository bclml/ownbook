"use strict";
// Stories, polls and bookmarks. Stories are posts that disappear after a day.

const isStory = (p) => Boolean(p.until);
const isSaved = (p) => page.saved.some(([author, id]) => author === p.author && id === p.id);

// drawStories puts everyone with a story in a row above the feed.
function drawStories() {
  const people = new Map();
  for (const p of page.feed.filter(isStory).reverse()) people.set(p.author, [...people.get(p.author) ?? [], p]);
  const seen = new Set(JSON.parse(localStorage.getItem("ownbook-stories") ?? "[]"));
  const row = $("#stories"), now = JSON.stringify([...people].map(([who, all]) => [who, all.map((p) => [p.id, seen.has(p.id)])]));
  row.hidden = !people.size;
  if (row.dataset.shown === now) return;
  row.dataset.shown = now;
  row.replaceChildren(...[...people].map(([who, all]) => {
    const b = el("button", { type: "button", className: all.every((p) => seen.has(p.id)) ? "" : "fresh" }, faceOf(who), nameOf(who));
    b.onclick = () => showStories(all, Math.max(0, all.findIndex((p) => !seen.has(p.id))));
    return el("li", {}, b);
  }));
}
function showStories(all, n) {
  const box = $("#story");
  let timer;
  const draw = () => {
    clearTimeout(timer);
    const p = all[n];
    if (!p) return box.close();
    const seen = JSON.parse(localStorage.getItem("ownbook-stories") ?? "[]");
    localStorage.setItem("ownbook-stories", JSON.stringify([...new Set([...seen, p.id])].slice(-300)));
    const media = (p.media ?? []).map((kind, i) => onlyToLookAt(p, kind, i));
    const film = media.find((m) => m.nodeName === "VIDEO");
    if (film) { film.autoplay = true; film.onended = () => { n++; draw(); }; } else timer = setTimeout(() => { n++; draw(); }, 8000);
    $("#story-who").replaceChildren(nameOf(p.author), " ", when(p.time));
    $("#story-stage").replaceChildren(...media, ...(p.body ? [el("p", { className: "text", textContent: p.body })] : []));
    const remove = $("#story-delete");
    remove.hidden = p.author !== page.me;
    remove.onclick = () => attempt(remove, async () => { clearTimeout(timer); await call("unpost", { id: p.id }); box.close(); await refresh(); });
    $("#story-say").hidden = p.author === page.me;
    $("#story-say").onsubmit = (event) => {
      event.preventDefault();
      const field = $("#story-say input");
      attempt($("#story-say button"), async () => { await call("send", { kind: "chat", to: [p.author], subject: "", body: `About your story${p.body ? ` "${p.body.slice(0, 60)}"` : ""}: ${field.value}` }); field.value = ""; notice("Sent as a private message."); });
    };
    $("#story-say input").onfocus = () => clearTimeout(timer);
  };
  $("#story-next").onclick = () => { n++; draw(); };
  $("#story-back").onclick = () => { n = Math.max(0, n - 1); draw(); };
  $("#story-close").onclick = () => box.close();
  box.onclose = () => { clearTimeout(timer); $("#story-stage").replaceChildren(); drawStories(); };
  box.showModal();
  draw();
}

// drawPoll shows the choices, and how many chose each once this person voted.
function drawPoll(p, root) {
  const votes = page.reactions.filter((r) => r.author === p.author && r.post === p.id && r.id === "vote");
  const mine = votes.find((r) => r.from === page.me)?.body, now = JSON.stringify(votes.map((v) => [v.from, v.body]));
  if (root.dataset.shown === now) return;
  root.dataset.shown = now;
  const open = mine !== undefined || p.author === page.me;
  root.replaceChildren(...p.poll.map((choice, n) => {
    const count = votes.filter((v) => v.body === String(n)).length;
    const b = el("button", { type: "button", className: "choice" }, el("span", { className: "grow", textContent: choice }));
    b.setAttribute("aria-pressed", String(mine === String(n)));
    if (open) b.append(el("progress", { max: Math.max(1, votes.length), value: count, ariaLabel: "Votes" }), el("span", { textContent: count }));
    b.onclick = () => attempt(b, async () => { await call("react", { author: p.author, post: p.id, vote: n }); await refresh(); });
    return b;
  }), el("p", { className: "small", textContent: `${votes.length === 1 ? "1 vote" : `${votes.length} votes`}. Everyone who can see the post can see how you voted.` }));
}

// bookmark is the Save button under a post.
function bookmark(p) {
  const on = isSaved(p), b = el("button", { type: "button", className: "quiet", textContent: on ? "Saved" : "Save" });
  b.setAttribute("aria-pressed", String(on));
  b.onclick = () => attempt(b, async () => { await call("post-save", { author: p.author, post: p.id, like: !on }); await refresh(); });
  return b;
}
let onlySaved = false;
$("#news-saved").onclick = () => { onlySaved = !onlySaved; $("#news-saved").setAttribute("aria-pressed", String(onlySaved)); $("#news-saved").textContent = onlySaved ? "Show everything" : "Show what I saved"; drawNews(); };

const pollLines = () => [...document.querySelectorAll("#post-poll input")].map((i) => i.value.trim()).filter(Boolean);
$("#post-poll-box").ontoggle = () => { if (!$("#post-poll").children.length) for (let n = 1; n <= 4; n++) $("#post-poll").append(el("input", { maxLength: 100, placeholder: `Choice ${n}${n > 2 ? ", if you like" : ""}`, ariaLabel: `Choice ${n}` })); };
