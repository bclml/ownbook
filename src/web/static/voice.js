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
    throw new Error("Ownbook needs your permission to use the microphone.");
  }
  const sound = new AudioContext({ sampleRate: rate });
  const speakers = new Map();
  const stop = new AbortController();
  let muted = false, sending = 0, closed = false;
  const room = {
    title, people: [],
    get muted() { return muted; },
    mute(on) { muted = on; drawRoom(); },
    volume(seat, value) { speakerFor(seat).volume.gain.value = value; },
    close() {
      if (closed) return;
      closed = true;
      stop.abort();
      for (const track of mic.getTracks()) track.stop();
      for (const s of speakers.values()) s.close();
      sound.close();
      if (inRoom === room) { inRoom = null; drawRoom(); call("voice-leave", {}).catch(() => {}); }
    },
  };
  const speakerFor = (seat) => {
    if (!speakers.has(seat)) speakers.set(seat, speaker(sound));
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
      if (muted || closed) return;
      const piece = new AudioData({ format: "f32-planar", sampleRate: rate, numberOfFrames: data.length, numberOfChannels: 1, timestamp: time, data });
      time += 20000;
      encoder.encode(piece);
      piece.close();
    };
    sound.createMediaStreamSource(mic).connect(worklet);
    await call("voice-enter", { group, channel });
    const response = await fetch("/api/voice-hear", { signal: stop.signal });
    if (!response.ok) throw new Error((await response.json()).error);
    inRoom = room;
    drawRoom();
    listenTo(response.body, (piece) => {
      if (piece[0] === 0) {
        const people = JSON.parse(new TextDecoder().decode(piece.subarray(1)));
        if (!group && room.people.length > people.length) return room.close(); // the other one hung up
        room.people = people;
        for (const [seat, s] of speakers) if (!people.some((p) => p.seat === seat)) { s.close(); speakers.delete(seat); }
        drawRoom();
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
  if (!inRoom) return;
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
      const volume = el("input", { type: "range", min: 0, max: 2, step: 0.1, value: 1, ariaLabel: `Volume of ${p.name}` });
      volume.oninput = () => inRoom?.volume(p.seat, Number(volume.value));
      row.append(volume);
    }
    return row;
  }));
  $("#voice-mute").textContent = inRoom.muted ? "Unmute" : "Mute";
  $("#voice-mute").setAttribute("aria-pressed", String(inRoom.muted));
}
$("#voice-mute").onclick = () => inRoom?.mute(!inRoom.muted);
$("#voice-leave").onclick = () => inRoom?.close();

// callFriend rings someone and waits in the room.
async function callFriend(id) {
  let room;
  try {
    ({ room } = await call("call", { who: id }));
  } catch {
    return offerVoicemail(id); // their box is off, and the message waits for it
  }
  await enterRoom("", room, `Calling ${nameOf(id)}`, id);
}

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
