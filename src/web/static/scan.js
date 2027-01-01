"use strict";
// Reading a QR code with this device's camera. Pictures go only to the YourBook
// program on this device, which looks for a code in them.
let scanning = null; // the camera in use
function stopScan() {
  scanning?.getTracks().forEach((t) => t.stop());
  scanning = null;
  $("#scanner").close();
}
async function scan(field) {
  if (!navigator.mediaDevices?.getUserMedia) throw new Error("This browser can't use a camera here.");
  const camera = await navigator.mediaDevices.getUserMedia({ video: { facingMode: "environment", width: { ideal: 1280 } } });
  scanning = camera;
  const video = $("#scanner-video");
  video.srcObject = camera;
  $("#scanner").showModal();
  await video.play();
  const canvas = document.createElement("canvas");
  while (scanning === camera) {
    const scale = Math.min(1, 840 / Math.max(video.videoWidth, video.videoHeight, 1));
    const w = canvas.width = Math.floor(video.videoWidth * scale), h = canvas.height = Math.floor(video.videoHeight * scale);
    if (w > 20 && h > 20) {
      const pen = canvas.getContext("2d", { willReadFrequently: true });
      pen.drawImage(video, 0, 0, w, h);
      const dots = pen.getImageData(0, 0, w, h).data;
      let gray = "";
      for (let i = 0; i < dots.length; i += 4) gray += String.fromCharCode((dots[i] * 3 + dots[i + 1] * 6 + dots[i + 2]) / 10);
      const { code } = await call("qr-read", { width: w, gray: btoa(gray) });
      if (code && scanning === camera) {
        field.value = code;
        stopScan();
        return;
      }
    }
    await new Promise((done) => setTimeout(done, 200));
  }
}
$("#scanner").onclose = () => { if (scanning) stopScan(); };
$("#scanner-stop").onclick = stopScan;
for (const button of document.querySelectorAll("[data-scan]")) {
  button.onclick = () => attempt(null, async () => {
    const field = $("#" + button.dataset.scan);
    const before = field.value;
    try { await scan(field); } catch (error) { if (scanning) stopScan(); throw error; }
    if (button.dataset.then && field.value && field.value !== before) $("#" + button.dataset.then).requestSubmit();
  });
}

// Using the household's box while away from home.
function drawElsewhere() {
  const now = page.here?.elsewhere;
  if (!now) return;
  $("#elsewhere").checked = now.on && now.mine;
  $("#elsewhere-note").textContent = now.problem || (now.on && !now.mine ? "Someone else uses this on this device. Switching it on for you switches it off for them." :
    now.now ? "Connected this way." : now.on && !now.helpers ? "None of your friends' boxes can help yet. If your home's internet is shared, such as Starlink, this may not connect." : "");
}
$("#elsewhere").onchange = (event) => attempt(event.target, async () => { await call("away-set", { on: event.target.checked }); await refresh(); });
