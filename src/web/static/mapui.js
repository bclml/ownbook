"use strict";
// What goes around the map: searching, saving places, tracks, and choosing
// which regions are on the box.

let mapTimer;
async function loadMaps() {
  const { maps, now, folder, may } = await call("maps", {});
  mapView.have = maps;
  mapView.may = may;
  const first = !mapView.ready, before = mapView.had;
  mapView.had = maps.map((m) => m.id).join();
  mapView.ready = true;
  if (before !== undefined && before !== mapView.had) mapView.tiles.clear();
  mapView.most = Math.max(0, ...maps.filter((m) => m.vector).map((m) => m.detail));
  if (first) {
    const old = JSON.parse(localStorage.getItem("map") ?? "null"), b = maps[0]?.box;
    if (old) goMap(...old); else if (b) goMap((b[0] + b[2]) / 2, (b[1] + b[3]) / 2, Math.min(13, Math.log2(360 / Math.max(.001, b[2] - b[0])) + 1));
  }
  $("#maps-get").hidden = !may;
  $("#maps-folder").textContent = folder && !inApp ? `You can also put .pmtiles files in ${folder}.` : "";
  $("#maps-list").replaceChildren(...maps.map((m) => {
    const go = el("button", { type: "button", className: "quiet", textContent: "Show" }), drop = el("button", { type: "button", className: "quiet danger", textContent: "Delete", hidden: !may });
    go.onclick = () => { goMap((m.box[0] + m.box[2]) / 2, (m.box[1] + m.box[3]) / 2, Math.log2(360 / Math.max(.001, m.box[2] - m.box[0])) + 1); scrollTo(0, 0); };
    drop.onclick = () => { if (confirm(`Delete the map "${m.name}"? You can download it again.`)) attempt(drop, async () => { await call("maps-drop", { id: m.id }); await loadMaps(); }); };
    return el("li", {}, el("span", { className: "grow" }, el("b", { textContent: m.name }), el("span", { className: "small", textContent: ` ${sizeOf(m.size)}${m.vector ? "" : ", pictures only: can't be shown yet"}${m.find ? "" : ", names can't be searched"}` })), go, drop);
  }));
  let busy = Boolean(now.step);
  if (!busy && may && await nextMap(maps, now.problem)) return loadMaps();
  mapView.busy = busy;
  $("#map-none").hidden = maps.length > 0;
  $("#map-none").textContent = busy ? "Getting your map. The world comes first, and shows here in a minute or two." : may ? "There is no map yet." : "There is no map yet. The person who runs this box can get one by opening Maps.";
  $("#map-world").hidden = busy || maps.length > 0 || !may;
  $("#maps-now").textContent = now.problem ? `${now.name}: ${now.problem}` : busy ? `${now.name}: ${{ looking: "looking what is there", downloading: "downloading", names: "making the names searchable" }[now.step]}, ${Math.round(now.part * 100)}%` : "";
  $("#maps-stop").hidden = !busy;
  $("#maps-form button.go").hidden = busy;
  clearTimeout(mapTimer);
  if (busy && roomNow() === "maps") mapTimer = setTimeout(() => attempt(null, loadMaps), 2000);
  drawMap();
}
$("#maps-stop").onclick = (event) => attempt(event.target, async () => { mapView.next = null; mapView.asked = true; await call("maps-stop", {}); await loadMaps(); });

// Maps come by themselves: first a rough one of the world, then the streets
// where someone wants them. Not by a phone's paid connection, unless asked.
async function nextMap(maps, problem) {
  const paid = !page.remote && navigator.connection?.type === "cellular";
  if (!maps.length && !mapView.asked && !problem && !paid) {
    mapView.asked = true; // once, and not again after Stop
    await getWorld();
    return true;
  }
  const next = mapView.next;
  mapView.next = null;
  if (!next || hasStreets(...next.at)) return false;
  await call("maps-fetch", next.map);
  return true;
}
const getWorld = () => call("maps-fetch", { name: "World", box: [-180, -85, 180, 85], detail: 5 });
$("#map-world").onclick = (event) => attempt(event.target, async () => { await getWorld(); await loadMaps(); });
const hasStreets = (lon, lat) => (mapView.have ?? []).some((m) => m.vector && m.detail >= 13 && lon > m.box[0] && lon < m.box[2] && lat > m.box[1] && lat < m.box[3]);
// getStreets fetches about 15 km each way, or waits until the last one is done.
async function getStreets(lon, lat, name) {
  const high = .14, wide = Math.min(2, high / Math.cos(lat * Math.PI / 180));
  const box = [Math.max(-180, lon - wide), Math.max(-85, lat - high), Math.min(180, lon + wide), Math.min(85, lat + high)];
  mapView.next = { at: [lon, lat], map: { name, box, detail: 15 } };
  notice("Getting the streets here. They show when they are ready.");
  await loadMaps();
}
function offerStreets() {
  const at = lonLat(mapView.x, mapView.y);
  $("#map-streets").hidden = !mapView.may || mapView.busy || Boolean(mapView.next) || mapView.z < 8 || hasStreets(...at);
}
$("#map-streets").onclick = (event) => attempt(event.target, () => {
  const [lon, lat] = lonLat(mapView.x, mapView.y);
  return getStreets(lon, lat, mapView.town ?? `Around ${lat.toFixed(2)}, ${lon.toFixed(2)}`);
});

// What is on the screen is what gets downloaded.
function shownBox() {
  const canvas = $("#map"), world = 256 * 2 ** mapView.z, dx = canvas.clientWidth / 2 / world, dy = canvas.clientHeight / 2 / world;
  const [west, north] = lonLat(Math.max(0, mapView.x - dx), Math.max(0, mapView.y - dy)), [east, south] = lonLat(Math.min(1, mapView.x + dx), Math.min(1, mapView.y + dy));
  return [west, Math.max(-85, south), east, Math.min(85, north)];
}
onSubmit("#maps-form", async (form, { name, detail }) => {
  const box = shownBox(), count = await call("maps-count", { box, detail: Number(detail) });
  // About 12 KB a tile where there are streets; much less elsewhere.
  if (!confirm(`Download what the map shows now? It has up to ${count.toLocaleString()} pieces, at most about ${sizeOf(count * 12000)}. It comes from the Protomaps project.`)) return;
  await call("maps-fetch", { name, box, detail: Number(detail) });
  form.reset();
  await loadMaps();
});
onSubmit("#maps-start", async (form, { lon, lat }) => {
  if (!lon || !lat) return;
  goMap(Number(lon), Number(lat), 11);
});

onSubmit("#map-find", async (form, { words }) => {
  const at = words.match(/^\s*(-?\d{1,2}(?:\.\d+)?)[,\s]+(-?\d{1,3}(?:\.\d+)?)\s*$/);
  if (at) { goMap(Number(at[2]), Number(at[1]), 15); pickSpot([Number(at[2]), Number(at[1])]); return; }
  const near = lonLat(mapView.x, mapView.y), all = await call("maps-find", { words, near });
  $("#map-found").replaceChildren(...all.map((s) => {
    const b = el("button", { type: "button", className: "row-link" }, el("b", { textContent: s.name }), ` ${s.kind.replaceAll("_", " ")}, ${far(apart(near, [s.lon, s.lat]))} away`);
    b.onclick = () => { goMap(s.lon, s.lat, ["locality", "region", "country"].includes(s.kind) ? 12 : 16); $("#map-found").replaceChildren(); pickSpot([s.lon, s.lat], s.name); };
    return el("li", {}, b);
  }));
  if (!all.length) notice("That name isn't on your maps. House numbers can't be searched.");
});

$("#map-in").onclick = () => zoomMap(1);
$("#map-out").onclick = () => zoomMap(-1);
$("#map-here").onclick = (event) => attempt(event.target, async () => {
  const p = await new Promise((yes, no) => navigator.geolocation ? navigator.geolocation.getCurrentPosition(yes, (e) => no(new Error(e.code === 1 ? "Allow YourBook to see your location, then press Me again." : "Your location isn't known right now. Check that location is switched on.")), { enableHighAccuracy: true, timeout: 20000 }) : no(new Error("This device doesn't say where it is.")));
  mapView.here = [p.coords.longitude, p.coords.latitude];
  goMap(...mapView.here, Math.max(mapView.z, 15));
  if (mapView.may && !hasStreets(...mapView.here)) await getStreets(...mapView.here, "Around me");
});
$("#map-ruler").onclick = (event) => {
  mapView.ruler = mapView.ruler ? null : [];
  event.target.setAttribute("aria-pressed", String(Boolean(mapView.ruler)));
  $("#map-said").textContent = mapView.ruler ? "Touch the map point by point to measure." : "";
  drawMap();
};
$("#map-spot-close").onclick = () => { $("#map-spot").hidden = true; mapView.picked = null; drawMap(); };

// Tracks are the files hiking watches and apps make. They stay in this page.
$("#map-track").onclick = () => $("#map-track-file").click();
$("#map-track-file").onchange = (event) => attempt(null, async () => {
  const file = event.target.files[0];
  event.target.value = "";
  if (!file) return;
  const xml = new DOMParser().parseFromString(await file.text(), "text/xml");
  const points = [...xml.querySelectorAll("trkpt, rtept")], line = points.map((p) => [Number(p.getAttribute("lon")), Number(p.getAttribute("lat"))]).filter((p) => p.every(Number.isFinite));
  if (line.length < 2) throw new Error("There is no track in that file. Choose a .gpx file.");
  const heights = points.map((p) => Number(p.querySelector("ele")?.textContent)).filter(Number.isFinite);
  let climb = 0;
  heights.reduce((a, b) => { if (Math.abs(b - a) < 3) return a; if (b > a) climb += b - a; return b; }, heights[0]);
  mapView.track = line;
  const xs = line.map((p) => p[0]), ys = line.map((p) => p[1]), wide = Math.max(Math.max(...xs) - Math.min(...xs), Math.max(...ys) - Math.min(...ys), .001);
  goMap((Math.max(...xs) + Math.min(...xs)) / 2, (Math.max(...ys) + Math.min(...ys)) / 2, Math.min(17, Math.log2(360 / wide) + .5));
  $("#map-said").textContent = `${xml.querySelector("trk > name")?.textContent ?? file.name}: ${far(along(line))}${climb ? `, ${Math.round(climb)} m up` : ""}.`;
});

// Saved places are an ordinary document, so they can be shared and printed.
onSubmit("#map-save", async (form, { name }) => {
  const papers = await call("desk", {}), old = papers.find((p) => p.kind === "places");
  const paper = old ? await call("desk-open", { owner: "", id: old.id }) : { id: "", kind: "places", title: "Places", body: { info: {}, rows: [] }, version: 0 };
  paper.body.rows = [...(paper.body.rows ?? []), { id: newID(), name, lat: mapView.picked[1].toFixed(5), lon: mapView.picked[0].toFixed(5) }];
  await call("desk-save", { owner: "", paper });
  $("#map-spot").hidden = true;
  notice(`Saved in your document "${paper.title}".`);
  await drawPlaces();
});
async function drawPlaces() {
  const papers = (await call("desk", {})).filter((p) => p.kind === "places");
  const rows = (await Promise.all(papers.map((p) => call("desk-open", { owner: "", id: p.id })))).flatMap((p) => p.body.rows ?? []);
  $("#map-places").replaceChildren(...rows.filter((r) => Number(r.lat) && Number(r.lon)).map((r) => {
    const b = el("button", { type: "button", className: "quiet", textContent: r.name || `${r.lat}, ${r.lon}` });
    b.onclick = () => { goMap(Number(r.lon), Number(r.lat), 15); pickSpot([Number(r.lon), Number(r.lat)], r.name); };
    return b;
  }));
}

// The books. They are searched from the Search room.
async function loadBooks() {
  const { books, folder, may } = await call("books", {});
  $("#books-list").replaceChildren(...books.map((b) => {
    const open = el("a", { className: "button", href: `/api/book/${b.id}/${b.home.split("/").map(encodeURIComponent).join("/")}`, target: "_blank", textContent: "Open" });
    const drop = el("button", { type: "button", className: "quiet", textContent: "Take off the shelf", hidden: !may });
    drop.onclick = () => attempt(drop, async () => { await call("books-remove", { id: b.id }); await loadBooks(); });
    return el("li", {}, el("span", { className: "grow" }, el("b", { textContent: b.title }), el("br"), el("span", { className: "small", textContent: [b.about, b.date, sizeOf(b.size)].filter(Boolean).join(" · ") })), open, drop);
  }));
  $("#books-add").hidden = !may;
  $("#books-folder").textContent = folder ? `Or put the file in ${folder}.` : "";
}
onSubmit("#books-add", async (form, { path }) => { await call("books-add", { path }); form.reset(); await loadBooks(); });
