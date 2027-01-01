"use strict";
// Calls and voice rooms. The browser records and plays; the box only carries
// the sound. See src/voice for what the pieces mean.
const rate = 48000;
const ahead = 0.08; // seconds of sound kept ready, to smooth out a shaky connection
let inRoom = null; // { title, close, mute, people }

// listenTo splits what the box sends into pieces.
async function listenTo(stream, each) {
  const reader = stream.getReader();
  let rest = new Uint8Array(0);
  for (;;) {
    const { done, value } = await reader.read();
    if (done) return;
    const all = new Uint8Array(rest.length + value.length);
    all.set(rest);
    all.set(value, rest.length);
    let at = 0;
    while (all.length - at >= 2) {
      const size = all[at] << 8 | all[at + 1];
      if (all.length - at - 2 < size) break;
      each(all.subarray(at + 2, at + 2 + size));
      at += 2 + size;
    }
    rest = all.slice(at);
  }
}

// speaker plays one person's sound.
function speaker(sound) {
  const volume = sound.createGain();
  volume.connect(sound.destination);
  let next = 0, time = 0;
  const decoder = new AudioDecoder({
    error: () => {},
    output: (data) => {
      const buffer = sound.createBuffer(1, data.numberOfFrames, data.sampleRate);
      data.copyTo(buffer.getChannelData(0), { planeIndex: 0, format: "f32-planar" });
      data.close();
      const source = sound.createBufferSource();
      source.buffer = buffer;
      source.connect(volume);
      // Start again a little later after a gap, and skip if too far behind.
      if (next < sound.currentTime) next = sound.currentTime + ahead;
      if (next > sound.currentTime + 0.5) return;
      source.start(next);
      next += buffer.duration;
    },
  });
  decoder.configure({ codec: "opus", sampleRate: rate, numberOfChannels: 1 });
  return {
    volume,
    play(data) {
      decoder.decode(new EncodedAudioChunk({ type: "key", timestamp: time, data }));
      time += 20000;
    },
    close() { decoder.close(); volume.disconnect(); },
  };
}

// enter goes into a group's voice room, or a call when group is empty.
async function enterRoom(group, channel, title, who = "") {
  if (!window.AudioEncoder || !navigator.mediaDevices) throw new Error("This browser can't do calls. Use a current version of Chrome, Edge or Firefox.");
  inRoom?.close();
  let mic;
  try {
    mic = await navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true, channelCount: 1 } });
  } catch {
    throw new Error("YourBook needs your permission to use the microphone.");
  }
  inApp?.talking(true);
  const sound = new AudioContext({ sampleRate: rate });
  const speakers = new Map();
  const stop = new AbortController();
  let muted = false, deaf = false, sending = 0, closed = false, showing = null;
  const watchers = new Map();
  const loud = new Map(); // chosen volumes
  const hear = (seat) => { speakerFor(seat).volume.gain.value = deaf ? 0 : loud.get(seat) ?? 1; };
  const room = {
    title, people: [],
    get muted() { return muted; },
    mute(on) { muted = on; drawRoom(); },
    get deaf() { return deaf; },
    // Who can't hear the others doesn't want to be heard either.
    deafen(on) { deaf = on; muted = on; for (const seat of speakers.keys()) hear(seat); drawRoom(); },
    volume(seat, value) { loud.set(seat, value); hear(seat); },
    loudness: (seat) => loud.get(seat) ?? 1,
    get showing() { return showing; },
    async show(kind) {
      const before = showing;
      showing?.stop();
      if (before?.kind === kind) return;
      const mine = await showPictures(kind, () => { if (showing === mine) showing = null; if (inRoom === room) drawRoom(); });
      if (closed) return mine.stop();
      showing = mine;
      drawRoom();
    },
    pictures: () => [...(showing ? [showing.own] : []), ...[...watchers.values()].map((w) => w.canvas)],
    close() {
      if (closed) return;
      closed = true;
      showing?.stop();
      for (const w of watchers.values()) w.close();
      stop.abort();
      for (const track of mic.getTracks()) track.stop();
      for (const s of speakers.values()) s.close();
      sound.close();
      inApp?.talking(false);
      if (inRoom === room) { inRoom = null; drawRoom(); call("voice-leave", {}).catch(() => {}); }
    },
  };
  const speakerFor = (seat) => {
    if (!speakers.has(seat)) speakers.set(seat, speaker(sound)), hear(seat);
    return speakers.get(seat);
  };
  try {
    await sound.audioWorklet.addModule("mic.js");
    const encoder = new AudioEncoder({
      error: () => room.close(),
      output: (chunk) => {
        if (sending > 5) return; // old sound is useless
        const data = new Uint8Array(chunk.byteLength);
        chunk.copyTo(data);
        sending++;
        fetch("/api/voice-say", { method: "POST", body: data }).catch(() => {}).finally(() => { sending--; });
      },
    });
    encoder.configure({ codec: "opus", sampleRate: rate, numberOfChannels: 1, bitrate: 32000 });
    const worklet = new AudioWorkletNode(sound, "mic", { numberOfOutputs: 0 });
    let time = 0;
    worklet.port.onmessage = ({ data }) => {
      if (muted || closed || !talkKey.open) return;
      const piece = new AudioData({ format: "f32-planar", sampleRate: rate, numberOfFrames: data.length, numberOfChannels: 1, timestamp: time, data });
      time += 20000;
      encoder.encode(piece);
      piece.close();
    };
    sound.createMediaStreamSource(mic).connect(worklet);
    const { slow } = await call("voice-enter", { group, channel });
    // Over radios there is a third of the room, and each piece costs extra.
    if (slow) encoder.configure({ codec: "opus", sampleRate: rate, numberOfChannels: 1, bitrate: 16000, opus: { frameDuration: 60000 } });
    const response = await fetch("/api/voice-hear", { signal: stop.signal });
    if (!response.ok) throw new Error((await response.json()).error);
    inRoom = room;
    drawRoom();
    listenTo(response.body, (piece) => {
      if (piece[0] === 0) {
        const people = JSON.parse(new TextDecoder().decode(piece.subarray(1)));
        if (!group && room.people.length > people.length) return room.close(); // the other one hung up
        room.people = people;
        for (const [seat, s] of speakers) if (!people.some((p) => p.seat === seat)) { s.close(); speakers.delete(seat); loud.delete(seat); }
        for (const [seat, w] of watchers) if (!people.some((p) => p.seat === seat)) { w.close(); watchers.delete(seat); }
        showing?.whole(); // so that someone new sees it at once
        drawRoom();
      } else if (piece[0] === 4 && piece.length > 4) {
        const seat = piece[1];
        if (piece[2] & 8) { watchers.get(seat)?.close(); watchers.delete(seat); return drawRoom(); }
        if (!window.VideoDecoder) return;
        if (!watchers.has(seat)) { watchers.set(seat, watcher(room.people.find((p) => p.seat === seat)?.name ?? "")); drawRoom(); }
        watchers.get(seat).part(piece.subarray(2));
      } else if (piece[0] === 3) {
        room.close();
        if (who) offerVoicemail(who);
      } else if (piece[0] === 1 && piece.length > 2) {
        speakerFor(piece[1]).play(piece.slice(2));
        room.people.find((p) => p.seat === piece[1])?.talked?.();
      }
    }).catch(() => {}).finally(() => room.close());
  } catch (error) {
    room.close();
    throw error;
  }
}

// drawRoom shows the bar at the bottom while in a call or voice room.
function drawRoom() {
  const bar = $("#voice-bar");
  bar.hidden = !inRoom;
  talkKey.listen();
  if (!inRoom) return $("#voice-pictures").replaceChildren();
  $("#voice-title").textContent = inRoom.title;
  $("#voice-people").replaceChildren(...inRoom.people.map((p) => {
    const row = el("li", {}, face(p.id, p.name), el("span", { textContent: p.id === page.me ? "You" : p.name }));
    let quiet;
    p.talked = () => {
      row.classList.add("talking");
      clearTimeout(quiet);
      quiet = setTimeout(() => row.classList.remove("talking"), 250);
    };
    if (p.id !== page.me) {
      const volume = el("input", { type: "range", min: 0, max: 2, step: 0.1, value: inRoom.loudness(p.seat), ariaLabel: `Volume of ${p.name}` });
      volume.oninput = () => inRoom?.volume(p.seat, Number(volume.value));
      row.append(volume);
    }
    return row;
  }));
  const pictures = inRoom.pictures(), shown = [...$("#voice-pictures").children];
  if (pictures.length !== shown.length || pictures.some((p, i) => p !== shown[i])) $("#voice-pictures").replaceChildren(...pictures);
  bar.classList.toggle("wide", pictures.length > 0);
  $("#voice-deaf").textContent = inRoom.deaf ? "Hear again" : "Deafen";
  $("#voice-deaf").setAttribute("aria-pressed", String(inRoom.deaf));
  $("#voice-camera").textContent = inRoom.showing?.kind === "camera" ? "Stop camera" : "Camera";
  $("#voice-screen").textContent = inRoom.showing?.kind === "screen" ? "Stop sharing" : "Share screen";
  $("#voice-screen").hidden = !navigator.mediaDevices.getDisplayMedia;
  $("#voice-mute").textContent = inRoom.muted ? "Unmute" : "Mute";
  $("#voice-mute").setAttribute("aria-pressed", String(inRoom.muted));
}
$("#voice-mute").onclick = () => inRoom?.mute(!inRoom.muted);
$("#voice-deaf").onclick = () => inRoom?.deafen(!inRoom.deaf);
$("#voice-camera").onclick = (event) => attempt(event.target, () => inRoom?.show("camera"));
$("#voice-screen").onclick = (event) => attempt(event.target, () => inRoom?.show("screen"));
$("#voice-leave").onclick = () => inRoom?.close();

// callFriend rings someone and waits in the room.
async function callFriend(id, camera = false) {
  let room;
  try {
    ({ room } = await call("call", { who: id }));
  } catch {
    return offerVoicemail(id); // their box is off, and the message waits for it
  }
  await enterRoom("", room, `Calling ${nameOf(id)}`, id);
  if (camera) await inRoom?.show("camera");
}

// talkKey is push-to-talk. The page sees the key while it is in front, and
// YourBook on this computer sees it while a game is.
const talkKey = {
  names: { "": "No key, I'm always heard", Mouse4: "Mouse side button, back", Mouse5: "Mouse side button, forward", CapsLock: "Caps Lock", ControlLeft: "Left Ctrl", ControlRight: "Right Ctrl", AltLeft: "Left Alt", ShiftLeft: "Left Shift", Backquote: "The key left of 1", KeyV: "V", KeyT: "T", F8: "F8", F9: "F9" },
  key: localStorage.getItem("ownbook-talk-key") ?? "",
  here: false, outside: false, stop: null,
  get open() { return !this.key || this.here || this.outside; },
  async listen() {
    if (!inRoom || !this.key) { this.stop?.abort(); this.stop = null; this.here = this.outside = false; return; }
    if (this.stop) return;
    const stop = this.stop = new AbortController();
    try {
      const response = await fetch("/api/talk-key?" + new URLSearchParams({ key: this.key }), { signal: stop.signal });
      const everywhere = response.ok && response.status !== 204;
      $("#talk-key-note").textContent = everywhere ? "This works while a game is on screen too." : "On this device, this works while the YourBook page is in front.";
      if (!everywhere) return;
      const reader = response.body.getReader();
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        this.outside = value[value.length - 1] === 49; // "1"
      }
    } catch { /* the call ended */ }
    if (this.stop === stop) this.outside = false;
  },
};
$("#talk-key").replaceChildren(...Object.entries(talkKey.names).map(([value, textContent]) => el("option", { value, textContent })));
$("#talk-key").value = talkKey.key;
$("#talk-key").onchange = (event) => {
  talkKey.key = event.target.value;
  localStorage.setItem("ownbook-talk-key", talkKey.key);
  talkKey.stop?.abort();
  talkKey.stop = null;
  talkKey.here = talkKey.outside = false;
  talkKey.listen();
};
const typing = () => document.activeElement?.matches("input:not([type=range],[type=checkbox]),textarea");
for (const [name, down] of [["keydown", true], ["keyup", false]]) {
  addEventListener(name, (event) => { if (inRoom && event.code === talkKey.key && !(down && typing())) talkKey.here = down; });
}
for (const [name, down] of [["mousedown", true], ["mouseup", false]]) {
  addEventListener(name, (event) => { if (inRoom && talkKey.key === { 3: "Mouse4", 4: "Mouse5" }[event.button]) { talkKey.here = down; event.preventDefault(); } });
}
addEventListener("blur", () => { talkKey.here = false; });

// drawCalls shows who is ringing.
function drawCalls() {
  const ringing = page.calls[0];
  $("#ringing").hidden = !ringing;
  if (!ringing) return;
  const name = nameOf(ringing.from);
  $("#ringing-name").textContent = `${name} is calling`;
  $("#ringing-answer").onclick = (event) => attempt(event.target, async () => { $("#ringing").hidden = true; await enterRoom("", ringing.room, `Call with ${name}`); });
  $("#ringing-decline").onclick = (event) => attempt(event.target, async () => { await call("call-decline", { room: ringing.room }); await refresh(); });
}
