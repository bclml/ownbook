"use strict";
// Sharing with other apps and sites through the person's own sign-in there, and
// what only the Android app can do. The app adds YourBookApp to the page.
if (inApp) { // the page was written for a computer
  const all = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
  while (all.nextNode()) all.currentNode.data = all.currentNode.data.replace(/this computer/g, "this phone").replace(/This computer/g, "This phone");
  for (const input of document.querySelectorAll("[placeholder]")) input.placeholder = input.placeholder.replace("this computer", "this phone");
}

// Each of these opens the site's own page for a new post, with the text in it.
// The person is usually signed in there already, and presses Post themself.
const postPages = [
  ["X", (text) => "https://x.com/intent/post?text=" + text],
  ["Facebook", null], // takes no text from elsewhere
  ["Bluesky", (text) => "https://bsky.app/intent/compose?text=" + text],
  ["Threads", (text) => "https://www.threads.net/intent/post?text=" + text],
  ["Reddit", null, redditPage],
  ["WhatsApp", (text) => "https://wa.me/?text=" + text],
];
// redditPage fills in a new post on Reddit, which wants a title and then the text.
function redditPage(text) {
  const [first, ...rest] = text.split("\n"), link = text.match(/https:\/\/\S+/)?.[0];
  const title = [...first.replace(link ?? "", "").trim()], body = rest.join("\n").trim();
  // A short post with a link becomes a link post.
  const q = link && !body && title.length <= 300 ? { type: "LINK", title: title.join(""), url: link }
    : title.length <= 300 && !link ? { type: "TEXT", title: title.join(""), text: body } : { type: "TEXT", text };
  return "https://www.reddit.com/submit?" + new URLSearchParams(q);
}
function copyText(text) { return navigator.clipboard.writeText(text).then(() => true, () => false); }
for (const [name, address, page] of postPages) {
  const button = el("button", { type: "button", textContent: name });
  button.onclick = () => {
    const text = $("#post-body").value.trim();
    window.open(page ? page(text) : address ? address(encodeURIComponent(text)) : "https://www.facebook.com/", "_blank", "noopener,noreferrer");
    attempt(null, async () => {
      const copied = text && await copyText(text);
      notice(`${name} is open. ${copied ? "Your text is copied too. " : ""}${attached.length ? "Add your photos there, and press Post." : "Check it, and press Post there."}`);
    });
  };
  $("#share-sites").append(button);
}
async function sharedFiles() {
  return Promise.all(attached.map(async (item, n) => {
    const answer = await fetch("/api/library/shared?id=" + encodeURIComponent(item.id));
    if (!answer.ok) throw new Error((await answer.json()).error);
    const video = item.kind === "video";
    return new File([await answer.blob()], `yourbook-${n + 1}.${video ? "mp4" : "jpg"}`, { type: video ? "video/mp4" : "image/jpeg" });
  }));
}
$("#share-app").hidden = !inApp && !navigator.share;
$("#share-app").onclick = (event) => attempt(event.target, async () => {
  const text = $("#post-body").value.trim();
  if (!text && !attached.length) throw new Error("Write something or add a photo first.");
  if (inApp) return inApp.share(text, JSON.stringify(attached.map((i) => ({ id: i.id, kind: i.kind }))));
  const what = { text, files: await sharedFiles() };
  if (!what.files.length) delete what.files;
  if (what.files && !navigator.canShare(what)) throw new Error("This computer can't share those photos. Use a button for a site.");
  try { await navigator.share(what); } catch (error) { if (error.name !== "AbortError") throw error; }
});

// Making room on the phone.
const freeDays = () => Number($("#free-days").value);
async function lookForRoom() {
  if (!inApp || !page.remote) return;
  const room = await call("free-look", { days: freeDays() });
  $("#free-room").textContent = room.files ? `${countFiles(room.files)}, ${sizeText(room.bytes)}, are backed up on your box and still on this phone.` : "Nothing to remove. Back up first, or choose a shorter time.";
  $("#free-start").disabled = !room.files;
  $("#free-one-copy").hidden = Boolean(page.status.plan.second);
}
$("#free-days").onchange = () => attempt(null, lookForRoom);
$("#free-start").onclick = (event) => attempt(event.target, async () => {
  await call("free-check", { days: freeDays() });
  let now;
  do {
    await new Promise((done) => setTimeout(done, 1000));
    now = await call("free-ready", {});
    $("#free-room").textContent = now.total ? `Your box is reading its copies back: ${now.checked} of ${now.total}.` : "Checking.";
  } while (now.busy);
  if (now.problems.length) throw new Error(now.problems[0]);
  if (!now.ready.length) throw new Error("Nothing was removed, because no copy on your box was the same.");
  const skipped = now.total - now.ready.length;
  const bytes = now.ready.reduce((sum, f) => sum + f.size, 0);
  $("#free-room").textContent = `${countFiles(now.ready.length)}, ${sizeText(bytes)}, are complete on your box.${skipped ? ` ${skipped} others stay on this phone, because their copies couldn't be confirmed.` : ""}`;
  inApp.remove(JSON.stringify(now.ready.map((f) => ({ path: f.path, size: f.size, modified: Date.parse(f.modified) }))));
});
// The app calls this when the person answered its question.
async function yourbookRemoved(removed, trashed) {
  await attempt(null, lookForRoom);
  notice(removed ? `Removed ${countFiles(removed)}. They stay in your library.${trashed ? " Photos and videos can also be brought back from your phone's trash for 30 days." : ""}` : "Nothing was removed.");
}
if (inApp) $("#free-all-files").onclick = () => inApp.allFiles();

// Android hides photos from an app that may not see them, without an error. So
// an empty backup would look fine. The app knows what is allowed.
function photosHidden() {
  const now = inApp?.photos ? inApp.photos() : "all";
  return now === "all" ? "" : now;
}
const photoFolders = () => places.folders.filter((f) => ["DCIM", "Pictures"].includes(f.name)).map((f) => f.path);
function drawPhotos(plan, busy) {
  const hidden = photosHidden();
  $("#photos-hidden").hidden = !hidden;
  $("#photos-why").textContent = hidden === "some" ? "Android shows YourBook only some of your photos, so the rest aren't backed up. Choose \"Always allow all\"."
    : "Android hides your photos from YourBook, so they aren't backed up. Choose \"Always allow all\".";
  const start = Boolean(inApp) && page.remote && !plan.folders?.length;
  $("#photos-start").hidden = !start || Boolean(hidden) || busy;
  $("#safe-now").hidden = start;
}
$("#photos-allow").onclick = () => inApp.askPhotos();
// startPhotos begins the backup, or first asks Android to show the photos.
async function startPhotos() {
  if (backupState().plan.folders?.length) return;
  const folders = photoFolders();
  if (!folders.length) return;
  await changePlan({ folders });
  if (photosHidden()) inApp.askPhotos(); // and yourbookPhotos goes on
  else $("#safe-now").click();
}
$("#photos-start").onclick = (event) => attempt(event.target, startPhotos);
// The app calls this when someone may have changed what YourBook can see.
let couldSee = photosHidden() === "";
function yourbookPhotos() {
  if (!page?.ready || $("#app").hidden) return; // it is called again when the page is there
  const can = photosHidden() === "", news = can && !couldSee;
  couldSee = can;
  drawSafe();
  if (news && backupState().plan.folders?.length) $("#safe-now").click();
}
$("#free").ontoggle = () => { if ($("#free").open) attempt(null, lookForRoom); };

// The phone's own browser, next to this page.
$("#browse").onclick = () => inApp.browse();
$("#browse-box").hidden = !inApp?.browse;
// The app calls this with a page that someone chose to save while browsing. It
// says whether it took it.
function yourbookKeep(url) {
  if (!page?.ready || $("#app").hidden) return false;
  attempt(null, async () => { await call("pages-save", { url }); notice("Saved. You find it again with Search."); });
  return true;
}
