"use strict";
// Cameras and shared screens in a call. The browser makes and shows the
// pictures (VP8); see src/voice/pictures.go for how they travel.
const wholeEvery = 3000; // milliseconds
const looks = {
  camera: { width: 640, height: 360, rate: 15, bits: 450_000 },
  screen: { width: 1280, height: 720, rate: 8, bits: 900_000 },
};

// watcher shows what one person sends.
function watcher(name) {
  const canvas = el("canvas", { title: `${name}. Click to make it big.`, ariaLabel: `Picture from ${name}` });
  canvas.onclick = () => canvas.requestFullscreen?.().catch(() => {});
  const paint = canvas.getContext("2d");
  let parts = [], expected = -1, ready = false, time = 0;
  const decoder = new VideoDecoder({
    error: () => {},
    output: (frame) => {
      if (canvas.width !== frame.displayWidth || canvas.height !== frame.displayHeight) { canvas.width = frame.displayWidth; canvas.height = frame.displayHeight; }
      paint.drawImage(frame, 0, 0);
      frame.close();
    },
  });
  decoder.configure({ codec: "vp8", optimizeForLatency: true });
  return {
    canvas,
    part(piece) { // flags, number, data
      const flags = piece[0], number = piece[1] << 8 | piece[2];
      if (number !== expected) { ready = false; parts = []; } // something was lost
      expected = (number + 1) & 0xffff;
      if (flags & 2) { parts = []; if (flags & 1) ready = true; }
      if (!ready) return;
      parts.push(piece.slice(3));
      if (!(flags & 4)) return;
      const data = new Uint8Array(parts.reduce((n, p) => n + p.length, 0));
      let at = 0;
      for (const p of parts) { data.set(p, at); at += p.length; }
      parts = [];
      if (decoder.state !== "configured") return;
      decoder.decode(new EncodedVideoChunk({ type: flags & 1 ? "key" : "delta", timestamp: time += 1000, data }));
    },
    close() { if (decoder.state !== "closed") decoder.close(); canvas.remove(); },
  };
}

// show sends this person's camera or screen until it is stopped.
async function showPictures(kind, ended) {
  if (!window.VideoEncoder) throw new Error("This browser can't send pictures. Use a current version of Chrome, Edge or Firefox.");
  const look = looks[kind];
  let stream;
  try {
    stream = kind === "screen"
      ? await navigator.mediaDevices.getDisplayMedia({ video: { frameRate: look.rate }, audio: false })
      : await navigator.mediaDevices.getUserMedia({ video: { width: look.width, height: look.height, frameRate: look.rate } });
  } catch {
    throw new Error(kind === "screen" ? "No screen was chosen." : "YourBook needs your permission to use the camera.");
  }
  const own = el("video", { muted: true, autoplay: true, playsInline: true, srcObject: stream, title: "What you show" });
  const canvas = el("canvas");
  const paint = canvas.getContext("2d", { alpha: false });
  const waiting = [];
  let sending = false, stopped = false, last = 0, time = 0;
  // One after the other, because pictures build on the one before.
  const send = async () => {
    if (sending) return;
    sending = true;
    while (waiting.length && !stopped) await fetch("/api/voice-show", { method: "POST", body: waiting.shift() }).catch(() => {});
    sending = false;
  };
  const encoder = new VideoEncoder({
    error: () => stop(),
    output: (chunk) => {
      const data = new Uint8Array(chunk.byteLength + 1);
      data[0] = chunk.type === "key" ? 1 : 0;
      chunk.copyTo(data.subarray(1));
      waiting.push(data);
      send();
    },
  });
  const timer = setInterval(() => {
    // A slow connection gets fewer pictures, not late ones.
    if (!own.videoWidth || waiting.length > 2 || encoder.encodeQueueSize > 1) return;
    const scale = Math.min(1, look.width / own.videoWidth, look.height / own.videoHeight);
    const width = Math.round(own.videoWidth * scale / 2) * 2, height = Math.round(own.videoHeight * scale / 2) * 2;
    if (canvas.width !== width || canvas.height !== height || encoder.state === "unconfigured") {
      canvas.width = width; canvas.height = height;
      encoder.configure({ codec: "vp8", width, height, bitrate: look.bits, framerate: look.rate, latencyMode: "realtime" });
      last = 0;
    }
    paint.drawImage(own, 0, 0, width, height);
    const frame = new VideoFrame(canvas, { timestamp: time += Math.round(1e6 / look.rate) });
    const whole = Date.now() - last > wholeEvery;
    if (whole) last = Date.now();
    encoder.encode(frame, { keyFrame: whole });
    frame.close();
  }, 1000 / look.rate);
  function stop() {
    if (stopped) return;
    stopped = true;
    clearInterval(timer);
    for (const track of stream.getTracks()) track.stop();
    if (encoder.state !== "closed") encoder.close();
    own.remove();
    fetch("/api/voice-show", { method: "POST", body: new Uint8Array([0]) }).catch(() => {});
    ended();
  }
  stream.getVideoTracks()[0].onended = stop;
  return { kind, own, stop, whole() { last = 0; } };
}
