"use strict";
// Draws street maps from the box. The tiles hold lines and areas, not pictures,
// so the map is sharp at every size and follows the light or dark look.

const mapLooks = {
  light: { land: "#f3f1ec", water: "#a9d2ea", green: "#d3e7c5", town: "#eae6de", building: "#ddd7cd", road: "#ffffff", edge: "#cfc8bc", big: "#f7d08a", rail: "#a8a39a", border: "#9a8fa5", text: "#33373a", halo: "#ffffffd9" },
  dark: { land: "#1d2124", water: "#16384a", green: "#22332a", town: "#23272a", building: "#2d3236", road: "#4a5157", edge: "#1a1d1f", big: "#8a6a2f", rail: "#5a5f63", border: "#6d6478", text: "#dfe5e8", halo: "#14171ad9" },
};
const mapView = { z: 2, x: .5, y: .35, tiles: new Map(), most: 15, track: null, here: null, picked: null, ruler: null };
let mapQueued = false;

// readTile unpacks the lines, areas and names of a tile (MVT).
function readTile(buffer) {
  const data = new Uint8Array(buffer), text = new TextDecoder(), view = new DataView(buffer);
  const walk = (at, end, each) => {
    const next = () => { let v = 0, m = 1, b; do { if (at >= end) throw new Error("damaged tile"); b = data[at++]; v += (b & 127) * m; m *= 128; } while (b > 127); return v; };
    while (at < end) {
      const key = next(), kind = key & 7;
      if (kind === 0) each(key >> 3, next(), 0, 0);
      else if (kind === 2) { const size = next(); each(key >> 3, 0, at, at + size); at += size; }
      else { const size = kind === 5 ? 4 : 8; each(key >> 3, size, at, at + size); at += size; }
    }
  };
  const numbers = (at, end) => { const out = []; while (at < end) { let v = 0, m = 1, b; do { b = data[at++]; v += (b & 127) * m; m *= 128; } while (b > 127 && at < end); out.push(v); } return out; };
  const layers = {};
  walk(0, data.length, (n, _, from, to) => {
    if (n !== 3) return;
    const l = { features: [], extent: 4096 }, keys = [], values = [], raw = [];
    walk(from, to, (n, v, a, b) => {
      if (n === 1) l.name = text.decode(data.subarray(a, b));
      if (n === 2) raw.push([a, b]);
      if (n === 3) keys.push(text.decode(data.subarray(a, b)));
      if (n === 4) walk(a, b, (n, v, a, b) => values.push(n === 1 ? text.decode(data.subarray(a, b)) : n === 2 ? view.getFloat32(a, true) : n === 3 ? view.getFloat64(a, true) : n === 6 ? (v % 2 ? -(v + 1) / 2 : v / 2) : n === 7 ? Boolean(v) : v));
      if (n === 5) l.extent = v;
    });
    for (const [a, b] of raw) {
      const f = { tags: {}, shapes: [] };
      walk(a, b, (n, v, a, b) => {
        if (n === 2) { const t = numbers(a, b); for (let i = 0; i + 1 < t.length; i += 2) f.tags[keys[t[i]]] = values[t[i + 1]]; }
        if (n === 3) f.type = v;
        if (n === 4) f.raw = [a, b];
      });
      if (!f.raw) continue;
      const g = numbers(...f.raw), undo = (v) => v % 2 ? -(v + 1) / 2 : v / 2;
      let x = 0, y = 0, line;
      for (let i = 0; i < g.length;) {
        const kind = g[i] & 7, count = g[i++] >> 3;
        for (let n = 0; n < count; n++) {
          if (kind === 7) { if (line?.length) line.push(line[0], line[1]); continue; }
          x += undo(g[i++]); y += undo(g[i++]);
          if (kind === 1) f.shapes.push(line = []);
          line?.push(x / l.extent, y / l.extent);
        }
      }
      l.features.push(f);
    }
    layers[l.name] = l.features;
  });
  return layers;
}

function mapTile(z, x, y) {
  const key = `${z}/${x}/${y}`;
  let t = mapView.tiles.get(key);
  if (!t) {
    t = { at: 0 };
    mapView.tiles.set(key, t);
    fetch(`/api/maps-tile?z=${z}&x=${x}&y=${y}`).then(async (r) => {
      const buffer = r.ok ? await r.arrayBuffer() : new ArrayBuffer(0);
      t.layers = buffer.byteLength ? readTile(buffer) : null;
    }).catch(() => { t.layers = null; setTimeout(() => { mapView.tiles.delete(key); drawMap(); }, 15000); }).finally(() => { t.done = true; drawMap(); });
    if (mapView.tiles.size > 400) { const [old] = [...mapView.tiles].sort((a, b) => a[1].at - b[1].at)[0]; mapView.tiles.delete(old); }
  }
  t.at = performance.now();
  return t;
}

const lonLat = (x, y) => [x * 360 - 180, Math.atan(Math.sinh(Math.PI * (1 - 2 * y))) * 180 / Math.PI];
const onMap = (lon, lat) => { const r = Math.max(-85.05, Math.min(85.05, lat)) * Math.PI / 180; return [(lon + 180) / 360, (1 - Math.log(Math.tan(r) + 1 / Math.cos(r)) / Math.PI) / 2]; };

function drawMap() {
  if (mapQueued) return;
  mapQueued = true;
  requestAnimationFrame(() => { mapQueued = false; paintMap(); });
}

function paintMap() {
  const canvas = $("#map"), c = canvas.getContext("2d"), ratio = devicePixelRatio || 1;
  const w = canvas.clientWidth, h = canvas.clientHeight;
  if (!w) return;
  if (canvas.width !== Math.round(w * ratio)) { canvas.width = Math.round(w * ratio); canvas.height = Math.round(h * ratio); }
  c.setTransform(ratio, 0, 0, ratio, 0, 0);
  const look = mapLooks[matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light"], v = mapView;
  c.fillStyle = look.land;
  c.fillRect(0, 0, w, h);
  const world = 256 * 2 ** v.z, z = Math.max(0, Math.min(v.most, Math.floor(v.z))), size = world / 2 ** z;
  const left = v.x * world - w / 2, top = v.y * world - h / 2, n = 2 ** z, seen = [];
  for (let y = Math.max(0, Math.floor(top / size)); y <= Math.min(n - 1, Math.floor((top + h) / size)); y++) {
    for (let x = Math.max(0, Math.floor(left / size)); x <= Math.min(n - 1, Math.floor((left + w) / size)); x++) {
      // Until a tile is here, the part of a bigger one is shown.
      let t = mapTile(z, x, y), up = 0;
      while (!t.layers && up < 12 && z - up > 0) { up++; t = t.done === undefined || t.layers === null ? mapTile(z - up, x >> up, y >> up) : t; }
      if (t.layers) seen.push({ layers: t.layers, x: (x >> up) * size * 2 ** up - left, y: (y >> up) * size * 2 ** up - top, size: size * 2 ** up, clip: [x * size - left, y * size - top, size] });
    }
  }
  const areas = (name, pick) => each(name, (t, f) => { const fill = pick(f.tags); if (fill && f.type === 3) { path(t, f); c.fillStyle = fill; c.fill("evenodd"); } });
  const path = (t, f) => { c.beginPath(); for (const s of f.shapes) for (let i = 0; i < s.length; i += 2) { const px = t.x + s[i] * t.size, py = t.y + s[i + 1] * t.size; i ? c.lineTo(px, py) : c.moveTo(px, py); } };
  const each = (name, go) => { for (const t of seen) { if (!t.layers[name]) continue; c.save(); c.beginPath(); c.rect(t.clip[0] - .3, t.clip[1] - .3, t.clip[2] + .6, t.clip[2] + .6); c.clip(); for (const f of t.layers[name]) go(t, f); c.restore(); } };
  const greens = ["park", "forest", "wood", "grass", "nature_reserve", "national_park", "golf_course", "cemetery", "farmland", "meadow", "recreation_ground", "protected_area", "garden", "pitch", "grassland", "scrub"];
  areas("landcover", (g) => greens.includes(g.kind) ? look.green : "");
  areas("landuse", (g) => greens.includes(g.kind) ? look.green : ["residential", "industrial", "commercial", "school", "hospital", "university", "urban_area"].includes(g.kind) ? look.town : "");
  areas("water", () => look.water);
  each("water", (t, f) => { if (f.type === 2) { path(t, f); c.strokeStyle = look.water; c.lineWidth = Math.max(1, v.z - 11); c.stroke(); } });
  if (v.z > 13.5) areas("buildings", () => look.building);
  c.lineJoin = c.lineCap = "round";
  const width = (g) => ({ highway: 4.5, major_road: 3.2, medium_road: 2.4, minor_road: 1.6, path: .7 }[g.kind] ?? 0) * 2 ** Math.max(-2, Math.min(4, (v.z - 13) * .6));
  for (const under of [true, false]) {
    each("roads", (t, f) => {
      const g = f.tags, line = width(g);
      if (g.kind === "rail") { if (!under) { path(t, f); c.strokeStyle = look.rail; c.lineWidth = 1; c.stroke(); } return; }
      if (!line || v.z < 11 && (g.kind === "minor_road" || g.kind === "path")) return;
      path(t, f);
      if (g.kind === "path") { if (under) return; c.setLineDash([4, 4]); c.strokeStyle = look.rail; c.lineWidth = Math.max(1, line); c.stroke(); c.setLineDash([]); return; }
      c.strokeStyle = under ? look.edge : g.kind === "highway" || g.kind === "major_road" ? look.big : look.road;
      c.lineWidth = Math.max(.6, line) + (under ? 1.6 : 0);
      c.stroke();
    });
  }
  each("boundaries", (t, f) => { path(t, f); c.strokeStyle = look.border; c.lineWidth = 1; c.setLineDash([6, 4]); c.stroke(); c.setLineDash([]); });
  paintNames(c, look, seen, w, h);
  paintMarks(c, world, left, top, w, h);
  offerStreets();
  $("#map-scale").textContent = mapScale(w);
}

// Names must not cover each other, so bigger places come first.
function paintNames(c, look, seen, w, h) {
  const taken = [], written = new Set();
  const write = (text, x, y, size, bold, turn = 0) => {
    c.font = `${bold ? 650 : 500} ${size}px "Segoe UI",system-ui,sans-serif`;
    const half = c.measureText(text).width / 2 + 3, reach = turn ? half * Math.max(.5, Math.abs(Math.cos(turn))) : half, tall = turn ? Math.max(size, half * Math.abs(Math.sin(turn))) : size;
    if (x - reach < 0 || x + reach > w || y - tall < 0 || y + tall > h || taken.some((b) => x - reach < b[2] && x + reach > b[0] && y - tall < b[3] && y + tall > b[1])) return;
    taken.push([x - reach, y - tall, x + reach, y + tall]);
    c.save(); c.translate(x, y); c.rotate(turn); c.textAlign = "center"; c.textBaseline = "middle"; c.lineWidth = 3; c.strokeStyle = look.halo; c.strokeText(text, 0, 0); c.fillStyle = look.text; c.fillText(text, 0, 0); c.restore();
  };
  const language = navigator.language.split("-")[0], nameOfPlace = (g) => g["name:" + language] ?? g.name;
  const places = seen.flatMap((t) => (t.layers.places ?? []).map((f) => ({ t, f }))).sort((a, b) => (b.f.tags.population_rank ?? 0) - (a.f.tags.population_rank ?? 0));
  mapView.town = places.find(({ f }) => f.tags.kind === "locality")?.f.tags.name;
  for (const { t, f } of places) {
    const g = f.tags, name = nameOfPlace(g), key = `${name}|${g.kind}`;
    if (!name || written.has(key) || !f.shapes[0]) continue;
    written.add(key);
    write(name, t.x + f.shapes[0][0] * t.size, t.y + f.shapes[0][1] * t.size, g.kind === "country" ? 15 : Math.min(17, 11 + (g.population_rank ?? 0) * .45), g.kind !== "neighbourhood");
  }
  if (mapView.z < 13) return;
  for (const t of seen) {
    for (const f of t.layers.roads ?? []) {
      const s = f.shapes[0], name = nameOfPlace(f.tags);
      if (!name || !s || s.length < 4) continue;
      const i = Math.floor(s.length / 4) * 2, a = Math.max(0, i - 2), dx = s[i] - s[a], dy = s[i + 1] - s[a + 1];
      let turn = Math.atan2(dy, dx);
      if (Math.abs(turn) > Math.PI / 2) turn += turn > 0 ? -Math.PI : Math.PI;
      const x = t.x + s[i] * t.size, y = t.y + s[i + 1] * t.size, key = `${name}|${Math.round(x / 300)}|${Math.round(y / 300)}`;
      if (written.has(key)) continue;
      written.add(key);
      write(name, x, y, 11, false, turn);
    }
    if (mapView.z > 15) for (const f of t.layers.pois ?? []) if (f.tags.name && f.shapes[0]) write(nameOfPlace(f.tags), t.x + f.shapes[0][0] * t.size, t.y + f.shapes[0][1] * t.size, 10, false);
  }
}

function paintMarks(c, world, left, top) {
  const at = ([lon, lat]) => { const [x, y] = onMap(lon, lat); return [x * world - left, y * world - top]; };
  for (const line of [mapView.track, mapView.ruler]) {
    if (!line?.length) continue;
    c.beginPath();
    line.forEach((p, i) => i ? c.lineTo(...at(p)) : c.moveTo(...at(p)));
    c.strokeStyle = "#d93a1c"; c.lineWidth = 4; c.stroke();
  }
  const dot = (p, colour, size) => { c.beginPath(); c.arc(...at(p), size, 0, 7); c.fillStyle = colour; c.fill(); c.strokeStyle = "#fff"; c.lineWidth = 2.5; c.stroke(); };
  for (const p of mapView.ruler ?? []) dot(p, "#d93a1c", 5);
  if (mapView.here) dot(mapView.here, "#1d72e8", 8);
  if (mapView.picked) dot(mapView.picked, "#d93a1c", 9);
}

function apart([lon1, lat1], [lon2, lat2]) { // metres
  const r = Math.PI / 180, a = Math.sin((lat2 - lat1) * r / 2) ** 2 + Math.cos(lat1 * r) * Math.cos(lat2 * r) * Math.sin((lon2 - lon1) * r / 2) ** 2;
  return 2 * 6371000 * Math.asin(Math.sqrt(a));
}
const far = (m) => m < 1000 ? `${Math.round(m)} m` : `${(m / 1000).toLocaleString([], { maximumFractionDigits: m < 10000 ? 2 : 1 })} km`;
const along = (line) => (line ?? []).reduce((sum, p, i) => i ? sum + apart(line[i - 1], p) : 0, 0);
function mapScale(w) {
  const [lon, lat] = lonLat(mapView.x, mapView.y), degrees = 100 / (256 * 2 ** mapView.z) * 360;
  return w ? `100 dots = ${far(apart([lon, lat], [lon + degrees, lat]))}. Map data © OpenStreetMap contributors` : "";
}

function goMap(lon, lat, z) {
  [mapView.x, mapView.y] = onMap(lon, lat);
  mapView.z = Math.max(1, Math.min(19, z));
  localStorage.setItem("map", JSON.stringify([lon, lat, mapView.z]));
  drawMap();
}
function zoomMap(by, px, py) {
  const canvas = $("#map"), before = 256 * 2 ** mapView.z, dx = (px ?? canvas.clientWidth / 2) - canvas.clientWidth / 2, dy = (py ?? canvas.clientHeight / 2) - canvas.clientHeight / 2;
  const z = Math.max(1, Math.min(19, mapView.z + by)), after = 256 * 2 ** z;
  const x = mapView.x + dx / before - dx / after, y = mapView.y + dy / before - dy / after;
  goMap(...lonLat(Math.max(0, Math.min(1, x)), Math.max(0, Math.min(1, y))), z);
}
{
  const canvas = $("#map"), fingers = new Map();
  let moved = 0;
  const spot = (e) => { const b = canvas.getBoundingClientRect(); return [e.clientX - b.left, e.clientY - b.top]; };
  canvas.onpointerdown = (e) => { canvas.setPointerCapture(e.pointerId); fingers.set(e.pointerId, spot(e)); if (fingers.size === 1) moved = 0; };
  canvas.onpointermove = (e) => {
    const old = fingers.get(e.pointerId);
    if (!old) return;
    const now = spot(e);
    if (fingers.size === 2) {
      const other = [...fingers].find(([id]) => id !== e.pointerId)[1], wide = (p) => Math.hypot(p[0] - other[0], p[1] - other[1]) || 1;
      zoomMap(Math.log2(wide(now) / wide(old)), (now[0] + other[0]) / 2, (now[1] + other[1]) / 2);
    }
    const world = 256 * 2 ** mapView.z, part = fingers.size;
    moved += Math.hypot(now[0] - old[0], now[1] - old[1]);
    mapView.x = Math.max(0, Math.min(1, mapView.x - (now[0] - old[0]) / world / part));
    mapView.y = Math.max(0, Math.min(1, mapView.y - (now[1] - old[1]) / world / part));
    fingers.set(e.pointerId, now);
    drawMap();
  };
  canvas.onpointerup = canvas.onpointercancel = (e) => {
    fingers.delete(e.pointerId);
    if (e.type === "pointerup" && moved < 6 && !fingers.size) {
      const [x, y] = spot(e), world = 256 * 2 ** mapView.z;
      pickSpot(lonLat(mapView.x + (x - canvas.clientWidth / 2) / world, mapView.y + (y - canvas.clientHeight / 2) / world));
    }
    goMap(...lonLat(mapView.x, mapView.y), mapView.z);
  };
  canvas.addEventListener("wheel", (e) => { e.preventDefault(); zoomMap(-Math.sign(e.deltaY) * .5, ...spot(e)); }, { passive: false });
  canvas.onkeydown = (e) => {
    const step = { ArrowLeft: [-80, 0], ArrowRight: [80, 0], ArrowUp: [0, -80], ArrowDown: [0, 80] }[e.key], world = 256 * 2 ** mapView.z;
    if (e.key === "+" || e.key === "=") zoomMap(1); else if (e.key === "-") zoomMap(-1); else if (step) goMap(...lonLat(mapView.x + step[0] / world, mapView.y + step[1] / world), mapView.z); else return;
    e.preventDefault();
  };
  new ResizeObserver(drawMap).observe(canvas);
}

function pickSpot(p, name = "") {
  if (mapView.ruler) { mapView.ruler.push(p); $("#map-said").textContent = `${far(along(mapView.ruler))} in a straight line from point to point.`; drawMap(); return; }
  mapView.picked = p;
  $("#map-spot").hidden = false;
  $("#map-spot-name").value = name;
  $("#map-spot-at").textContent = `${p[1].toFixed(5)}, ${p[0].toFixed(5)}${mapView.here ? `, ${far(apart(mapView.here, p))} from you in a straight line` : ""}`;
  drawMap();
}
