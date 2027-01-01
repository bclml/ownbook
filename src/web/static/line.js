"use strict";
// Ordinary phone numbers, through the person's own phone company.
const lineRate = 8000;
let lineNow = null, lineSound = null;

async function loadPhone() {
  const n = lineNow = await call("phone", {}), a = n.account, form = $("#phone-form").elements;
  drawExtensions(n);
  $("#phone-state").textContent = !a.on ? "Connect an account from a phone company for internet calls, such as VoIP.ms, to call any number. They charge you, usually about a cent a minute. YourBook takes nothing." : n.ready ? `Your line is ready${a.number ? `. Your number is ${a.number}` : ""}.` : n.problem || "Connecting…";
  $("#phone-dial").hidden = !a.on;
  if (!$("#phone-form").contains(document.activeElement)) {
    for (const k of ["server", "user", "login", "password", "way", "number", "seconds"]) form[k].value = a[k] || (k === "way" ? "udp" : k === "seconds" ? "25" : "");
    if (a.server && a.seconds === 0) form.seconds.value = "0";
    form.on.checked = a.on;
  }
  $("#phone-greet-state").textContent = n.greets ? "Callers hear your greeting." : "Callers hear a short text in the computer's voice, and a beep.";
  $("#phone-past").replaceChildren(...n.past.slice(0, 60).map((p) => {
    const again = el("button", { type: "button", textContent: "Call" }), drop = el("button", { type: "button", className: "quiet", textContent: "Delete" });
    again.onclick = () => attempt(again, () => dialNumber(p.number));
    drop.onclick = () => attempt(drop, async () => { await call("phone-forget", { id: p.id }); await loadPhone(); });
    const li = el("li", {}, el("div", { className: "grow" }, el("b", { textContent: p.name ? `${p.name}, ${p.number}` : p.number }), el("br"), el("span", { className: p.missed ? "small bad" : "small", textContent: `${p.missed ? "Missed" : p.in ? "They called" : "You called"}, ${new Date(p.start).toLocaleString()}${p.seconds ? `, ${Math.ceil(p.seconds / 60)} min` : ""}` })));
    if (p.voice) {
      li.firstChild.append(el("br"), el("audio", { controls: true, preload: "none", src: "/api/phone-voice?" + new URLSearchParams({ id: p.id }) }));
      if (p.about) li.firstChild.append(el("p", { className: "small", textContent: p.about }));
      if (p.text) li.firstChild.append(el("p", { textContent: p.text }));
      else { const read = el("button", { type: "button", className: "quiet", textContent: "Turn into text" }); read.onclick = () => attempt(read, async () => { await call("phone-text", { id: p.id }); await loadPhone(); }); li.append(read); }
    }
    li.append(again, drop);
    return li;
  }));
}
$("#phone").ontoggle = () => { if ($("#phone").open) attempt(null, loadPhone); };
onSubmit("#phone-form", async (form, v) => {
  await call("phone-set", { server: v.server, user: v.user, login: v.login, password: v.password, way: v.way, number: v.number, on: form.elements.on.checked, seconds: Number(v.seconds) });
  setTimeout(() => loadPhone().catch(() => {}), 2500);
  await loadPhone();
});
onSubmit("#phone-dial", (form, { number }) => dialNumber(number));

// Emergency numbers go to the phone's own dialer. YourBook never calls them.
async function dialNumber(number) {
  const { emergency } = await call("phone-dial", { number });
  if (emergency) {
    $("#emergency-call").href = `tel:${emergency}`;
    $("#emergency-call").textContent = `Call ${emergency} with this phone`;
    $("#emergency").showModal();
    return;
  }
  try { await openLine(); } catch (error) { await call("phone-end", {}); throw error; }
  await refresh();
}
$("#emergency-close").onclick = () => $("#emergency").close();

// openLine connects the microphone and the speaker to the line.
async function openLine() {
  lineSound?.close();
  let mic;
  try { mic = await navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true, channelCount: 1 } }); } catch { throw new Error("YourBook needs your permission to use the microphone."); }
  inApp?.talking(true);
  const sound = new AudioContext({ sampleRate: rate }), stop = new AbortController(), line = lineSound = { muted: false, close() {
    stop.abort();
    for (const t of mic.getTracks()) t.stop();
    sound.close().catch(() => {});
    inApp?.talking(false);
    if (lineSound === line) lineSound = null;
  } };
  try {
    await sound.audioWorklet.addModule("mic.js");
    const worklet = new AudioWorkletNode(sound, "mic", { numberOfOutputs: 0 }), low = sound.createBiquadFilter(), step = rate / lineRate;
    low.type = "lowpass";
    low.frequency.value = 3400;
    let sending = 0, held = [];
    worklet.port.onmessage = ({ data }) => {
      for (let i = 0; i + step <= data.length; i += step) {
        let sum = 0;
        for (let j = 0; j < step; j++) sum += data[i + j];
        held.push(line.muted ? 0 : Math.max(-1, Math.min(1, sum / step)) * 32767);
      }
      if (held.length < 320) return;
      const piece = Int16Array.from(held);
      held = [];
      if (sending > 5) return; // old sound is useless
      sending++;
      fetch("/api/phone-say", { method: "POST", body: piece }).catch(() => {}).finally(() => { sending--; });
    };
    sound.createMediaStreamSource(mic).connect(low).connect(worklet);
    const response = await fetch("/api/phone-hear", { signal: stop.signal });
    if (!response.ok) throw new Error((await response.json()).error);
    let next = 0;
    listenTo(response.body, (piece) => {
      const samples = new Int16Array(piece.slice().buffer), buffer = sound.createBuffer(1, samples.length, lineRate), out = buffer.getChannelData(0), source = sound.createBufferSource();
      samples.forEach((s, i) => { out[i] = s / 32768; });
      source.buffer = buffer;
      source.connect(sound.destination);
      if (next < sound.currentTime) next = sound.currentTime + ahead;
      if (next > sound.currentTime + 0.5) return;
      source.start(next);
      next += buffer.duration;
    }).catch(() => {}).finally(() => { line.close(); refresh().catch(() => {}); if ($("#phone").open) loadPhone().catch(() => {}); });
  } catch (error) {
    line.close();
    throw error;
  }
}

// drawPhoneBar shows the phone call going on, or ringing.
function drawPhoneBar() {
  const c = page.line, bar = $("#line-bar");
  bar.hidden = !c;
  if (!c) return;
  const who = c.name || c.number, inside = (lineNow?.people ?? []).some((p) => p.extension === c.number);
  $("#line-who").textContent = c.state === "voicemail" ? `${who} is leaving a message` : c.state === "talking" ? `In a call with ${who}` : c.in ? inside ? `${who} is calling` : `${who} is calling your number` : `Calling ${who}…`;
  $("#line-about").textContent = c.about ?? "";
  $("#line-about").hidden = !c.about;
  drawThrough(c);
  $("#line-answer").hidden = !(c.in && c.state === "ringing");
  $("#line-keys").hidden = $("#line-mute").hidden = c.state !== "talking" || !lineSound;
  $("#line-end").textContent = c.in && c.state === "ringing" ? "Decline" : "Hang up";
  $("#line-mute").textContent = lineSound?.muted ? "Unmute" : "Mute";
}
$("#line-answer").onclick = (event) => attempt(event.target, async () => { const { id } = page.line; await openLine(); await call("phone-answer", { id }); await refresh(); });
$("#line-end").onclick = (event) => attempt(event.target, async () => { await call("phone-end", { id: page.line?.id ?? "" }); lineSound?.close(); await refresh(); });
$("#line-mute").onclick = () => { if (lineSound) lineSound.muted = !lineSound.muted; drawPhoneBar(); };
$("#line-keys").append(...[..."123456789*0#"].map((key) => { const b = el("button", { type: "button", textContent: key }); b.onclick = () => attempt(null, () => call("phone-press", { id: page.line.id, key })); return b; }));

$("#phone-greet").onclick = (event) => attempt(null, async () => {
  if (hearing) { hearing.stop(); return; }
  await recordShort(event.target, "Done", "Record a greeting", async (sound) => { await call("phone-greeting", { sound }); await loadPhone(); });
});
$("#phone-greet-drop").onclick = (event) => attempt(event.target, async () => { await call("phone-greeting", { sound: null }); await loadPhone(); });

// numberOf asks a friend's box for their number.
async function numberOf(id) {
  const { number } = await call("phone-of", { id });
  if (!number) throw new Error("They have no number here.");
  return number;
}
