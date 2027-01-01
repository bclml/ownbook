"use strict";
// Replies and likes under posts, files with mail, and voice messages.

// drawUnder fills the space under one post. It only redraws when something
// changed, so a half-written reply isn't lost.
function drawUnder(p, root) {
  const all = page.reactions.filter((r) => r.author === p.author && r.post === p.id);
  const now = JSON.stringify(all);
  if (root.dataset.shown === now) return;
  root.dataset.shown = now;
  const likes = all.filter((r) => r.id === "like");
  const replies = all.filter((r) => r.id !== "like");
  const mine = likes.some((r) => r.from === page.me);
  const who = (r) => r.from === page.me ? "You" : page.friends.find((f) => f.id === r.from)?.name ?? r.name;
  const send = (button, extra) => attempt(button, async () => { await call("react", { author: p.author, post: p.id, ...extra }); await refresh(); });

  const like = el("button", { type: "button", className: "quiet like", title: likes.map(who).join(", "), ariaLabel: mine ? "Take back your like" : "Like" },
    icon("heart"), likes.length ? String(likes.length) : "Like");
  like.setAttribute("aria-pressed", String(mine));
  like.onclick = () => send(like, { like: !mine });
  const answer = el("button", { type: "button", className: "quiet", textContent: "Reply" });
  const draft = $("textarea", root)?.value ?? "";
  const form = el("form", { className: "reply", hidden: !draft },
    el("textarea", { name: "body", rows: 1, maxLength: 500, required: true, placeholder: "Your reply", ariaLabel: "Your reply", value: draft }),
    el("button", { className: "go", textContent: "Reply" }),
    el("p", { className: "small", textContent: p.author === page.me ? "Everyone who can see this post can read your reply." : `Everyone who can see ${nameOf(p.author)}'s post can read your reply, with your name.` }));
  answer.onclick = () => { form.hidden = !form.hidden; if (!form.hidden) $("textarea", form).focus(); };
  form.onsubmit = (event) => {
    event.preventDefault();
    const field = $("textarea", form), body = field.value;
    field.value = "";
    attempt($("button", form), async () => {
      try { await call("react", { author: p.author, post: p.id, body }); } catch (error) { field.value = body; throw error; }
      await refresh();
    });
  };
  root.replaceChildren(el("div", { className: "under" }, like, answer),
    el("ol", { className: "plain replies" }, ...replies.map((r) => {
      const line = el("li", {}, face(r.from, r.name), el("div", { className: "grow" }, el("span", { className: "name", textContent: who(r) }), " ",
        r.waiting ? el("span", { className: "small", textContent: "Not delivered yet" }) : when(r.time), el("p", { className: "text", textContent: r.body })));
      if (r.from === page.me || p.author === page.me) {
        const remove = el("button", { type: "button", className: "quiet danger", textContent: "Delete" });
        remove.onclick = () => { if (confirm("Delete this reply?")) send(remove, { from: r.from, id: r.id }); };
        line.append(remove);
      }
      return line;
    })), form);
}

const sizeOf = (bytes) => bytes < 1e6 ? `${Math.max(1, Math.round(bytes / 1e3))} KB` : bytes < 1e9 ? `${(bytes / 1e6).toFixed(1)} MB` : `${(bytes / 1e9).toFixed(1)} GB`;

// mailFiles lists what came with a mail. Each is fetched when it is saved.
function mailFiles(m) {
  if (!m.files?.length) return "";
  return el("ul", { className: "plain files" }, ...m.files.map((f, n) => el("li", {},
    el("a", { className: "button", href: "/api/mail-file?" + new URLSearchParams({ author: m.from, message: m.id, n }), download: f.name }, icon("document"), ` ${f.name} (${sizeOf(f.size)})`))),
  m.from === page.me ? "" : el("li", { className: "small", textContent: `Saving works while ${nameOf(m.from)}'s box is on.` }));
}

const lengthOf = (seconds) => `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`;
const voiceOf = (m) => el("div", { className: "spoken" }, el("span", { className: "small", textContent: `Voice message, ${lengthOf(m.voice.seconds)}` }),
  el("audio", { controls: true, preload: "none", src: "/api/voice-message?" + new URLSearchParams({ author: m.from, message: m.id }) }));

// record makes a voice message of up to two minutes.
const longest = 120;
async function record(to, title) {
  const kind = ["audio/webm;codecs=opus", "audio/ogg;codecs=opus", "audio/mp4"].find((k) => window.MediaRecorder?.isTypeSupported(k));
  if (!kind) throw new Error("This browser can't record sound.");
  let mic;
  try {
    mic = await navigator.mediaDevices.getUserMedia({ audio: { noiseSuppression: true, echoCancellation: true } });
  } catch {
    throw new Error("Ownbook needs your permission to use the microphone.");
  }
  const parts = [], recorder = new MediaRecorder(mic, { mimeType: kind, audioBitsPerSecond: 16000 });
  const began = Date.now(), seconds = () => Math.min(longest, Math.round((Date.now() - began) / 1000));
  let length = 0;
  recorder.ondataavailable = (event) => parts.push(event.data);
  const ended = new Promise((resolve) => { recorder.onstop = resolve; });
  const stop = () => { if (recorder.state !== "inactive") { length = Math.max(1, seconds()); recorder.stop(); } };
  recorder.start();
  $("#recorder-title").textContent = title;
  const clock = setInterval(() => { $("#recorder-time").textContent = lengthOf(seconds()); if (seconds() >= longest) stop(); }, 250);
  $("#recorder-time").textContent = "0:00";
  $("#recorder-send").disabled = false;
  let keep = false;
  $("#recorder-send").onclick = () => { keep = true; stop(); };
  $("#recorder").onclose = stop;
  $("#recorder-cancel").onclick = () => $("#recorder").close();
  $("#recorder").showModal();
  await ended;
  clearInterval(clock);
  for (const track of mic.getTracks()) track.stop();
  // At the limit it stops by itself, and waits for the person to choose.
  if (!keep && $("#recorder").open) await new Promise((resolve) => {
    $("#recorder-send").onclick = () => { keep = true; resolve(); };
    $("#recorder").onclose = resolve;
  });
  $("#recorder").onclose = null;
  $("#recorder").close();
  if (!keep) return;
  const bytes = new Uint8Array(await new Blob(parts).arrayBuffer());
  let text = "";
  for (const b of bytes) text += String.fromCharCode(b);
  await call("send-voice", { to, voice: { type: kind.split(";")[0], seconds: length, sound: btoa(text) } });
  await refresh();
  notice("Voice message sent.");
}
$("#say-record").onclick = (event) => attempt(event.target, () => record(others(openChat), `Voice message to ${titleOf(openChat)}`));

// offerVoicemail follows a call that nobody answered.
function offerVoicemail(id) {
  $("#voicemail-title").textContent = `${nameOf(id)} didn't answer`;
  $("#voicemail-record").onclick = () => { $("#voicemail").close(); attempt(null, () => record([id], `Voice message to ${nameOf(id)}`)); };
  $("#voicemail-no").onclick = () => $("#voicemail").close();
  $("#voicemail").showModal();
}
