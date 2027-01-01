"use strict";
// Spreadsheets. A row of the body is one cell: { id: "B3", v: "what was typed" }.
// Formulas start with = and are worked out here by a small reader of its own.
// Nothing typed in a cell is ever run as a program.

const colName = (n) => { let s = ""; for (n++; n > 0; n = Math.floor((n - 1) / 26)) s = String.fromCharCode(65 + (n - 1) % 26) + s; return s; };
const colNumber = (s) => [...s].reduce((n, c) => n * 26 + c.charCodeAt(0) - 64, 0) - 1;
const cellAt = (id) => { const m = /^([A-Z]{1,3})(\d{1,5})$/.exec(id); return m && { col: colNumber(m[1]), row: Number(m[2]) - 1 }; };

class SheetError extends Error {}
const wrong = (text) => { throw new SheetError(text); };

// readFormula cuts a formula into words.
function readFormula(text) {
  const out = [];
  const re = /\s*(?:(\d+\.?\d*(?:[eE][+-]?\d+)?|\.\d+)|"((?:[^"]|"")*)"|(\$?[A-Za-z]{1,3}\$?\d{1,5})(?![A-Za-z(])|([A-Za-z]+)|(<=|>=|<>|[-+*/^%&=<>(),:;]))/y;
  while (re.lastIndex < text.length) {
    if (!text.slice(re.lastIndex).trim()) break;
    const at = re.lastIndex;
    const m = re.exec(text);
    if (!m) wrong(`Can't read "${text.slice(at, at + 8)}"`);
    if (m[1] !== undefined) out.push({ is: "number", v: Number(m[1]) });
    else if (m[2] !== undefined) out.push({ is: "text", v: m[2].replaceAll('""', '"') });
    else if (m[3]) out.push({ is: "cell", v: m[3].replaceAll("$", "").toUpperCase() });
    else if (m[4]) out.push({ is: "name", v: m[4].toUpperCase() });
    else out.push({ is: m[5] === ";" ? "," : m[5] });
  }
  return out;
}

const number = (v) => {
  if (Array.isArray(v)) v = v[0];
  if (v === "" || v === undefined) return 0;
  if (typeof v === "boolean") return v ? 1 : 0;
  const n = Number(v);
  return Number.isNaN(n) ? wrong("That is not a number") : n;
};
const one = (v) => Array.isArray(v) ? v[0] ?? "" : v;
const flat = (args) => args.flat(2);
const numbers = (args) => flat(args).filter((v) => typeof v === "number");
// fits is for SUMIF and COUNTIF: "text", 5, ">10".
function fits(v, want) {
  const m = /^(<=|>=|<>|=|<|>)(.*)$/.exec(String(want));
  const [how, what] = m ? [m[1], m[2]] : ["=", String(want)];
  const n = what.trim() !== "" && !Number.isNaN(Number(what)) ? Number(what) : what.toLowerCase();
  const x = typeof n === "number" ? v : String(v).toLowerCase();
  if (typeof n === "number" && typeof x !== "number") return how === "<>";
  return { "=": x === n, "<>": x !== n, "<": x < n, ">": x > n, "<=": x <= n, ">=": x >= n }[how];
}
const round = (x, places = 0) => { const f = 10 ** places; return Math.sign(x) * Math.round(Math.abs(x) * f + 1e-9) / f; };
const day = (v) => { const t = Date.parse(String(one(v)).slice(0, 10) + "T00:00Z"); return Number.isNaN(t) ? wrong("That is not a date") : t; };

const functions = {
  SUM: (...a) => numbers(a).reduce((x, y) => x + y, 0),
  AVERAGE: (...a) => { const n = numbers(a); return n.length ? n.reduce((x, y) => x + y, 0) / n.length : wrong("Nothing to average"); },
  MIN: (...a) => { const n = numbers(a); return n.length ? n.reduce((x, y) => Math.min(x, y)) : 0; }, MAX: (...a) => { const n = numbers(a); return n.length ? n.reduce((x, y) => Math.max(x, y)) : 0; },
  COUNT: (...a) => numbers(a).length, COUNTA: (...a) => flat(a).filter((v) => v !== "").length,
  MEDIAN: (...a) => { const n = numbers(a).sort((x, y) => x - y); return n.length ? (n[(n.length - 1) >> 1] + n[n.length >> 1]) / 2 : wrong("No numbers"); },
  ROUND: (x, p) => round(number(x), number(p)), ABS: (x) => Math.abs(number(x)), SQRT: (x) => number(x) < 0 ? wrong("No root of a negative number") : Math.sqrt(number(x)),
  INT: (x) => Math.floor(number(x)), MOD: (x, y) => number(y) ? number(x) - number(y) * Math.floor(number(x) / number(y)) : wrong("Divided by zero"), POWER: (x, y) => number(x) ** number(y),
  AND: (...a) => flat(a).every(Boolean), OR: (...a) => flat(a).some(Boolean), NOT: (x) => !one(x),
  LEN: (x) => String(one(x)).length, UPPER: (x) => String(one(x)).toUpperCase(), LOWER: (x) => String(one(x)).toLowerCase(), TRIM: (x) => String(one(x)).trim(),
  LEFT: (x, n = 1) => String(one(x)).slice(0, number(n)), RIGHT: (x, n = 1) => number(n) ? String(one(x)).slice(-number(n)) : "", MID: (x, from, n) => String(one(x)).slice(number(from) - 1, number(from) - 1 + number(n)),
  CONCAT: (...a) => flat(a).join(""), TODAY: () => today(), YEAR: (x) => new Date(day(x)).getUTCFullYear(), MONTH: (x) => new Date(day(x)).getUTCMonth() + 1, DAY: (x) => new Date(day(x)).getUTCDate(),
  DAYS: (to, from) => Math.round((day(to) - day(from)) / 86400e3),
  SUMIF: (range, want, sum = range) => { const s = flat([sum]); return flat([range]).reduce((t, v, n) => t + (fits(v, one(want)) && typeof s[n] === "number" ? s[n] : 0), 0); },
  COUNTIF: (range, want) => flat([range]).filter((v) => fits(v, one(want))).length,
  VLOOKUP: (want, table, col) => { const r = table.find?.((r) => Array.isArray(r) && String(r[0]).toLowerCase() === String(one(want)).toLowerCase()); return r ? r[number(col) - 1] ?? wrong("No such column") : wrong("Not found"); },
  PMT: (rate, n, worth) => { const r = number(rate), k = number(n), p = number(worth); return k ? r ? -p * r / (1 - (1 + r) ** -k) : -p / k : wrong("Divided by zero"); },
};

// workOut gives the value of every cell that has one.
function workOut(cells) {
  const done = new Map(), busy = new Set();
  const value = (id) => {
    if (done.has(id)) { const v = done.get(id); if (v instanceof SheetError) throw v; return v; }
    const typed = cells.get(id) ?? "";
    let v;
    try {
      if (busy.has(id)) wrong("This cell depends on itself");
      busy.add(id);
      v = typed.startsWith("=") ? one(formula(typed.slice(1))) : plain(typed);
      if (typeof v === "number" && !Number.isFinite(v)) wrong("The number is too big");
    } catch (error) {
      v = error instanceof SheetError ? error : new SheetError("Too much depends on each other");
    }
    busy.delete(id);
    done.set(id, v);
    if (v instanceof SheetError) throw v;
    return v;
  };
  const plain = (typed) => {
    const t = typed.trim();
    const m = /^([-+]?)[$€£]?\s*(\d{1,3}(?:,\d{3})+|\d+)?(\.\d+)?(%?)$/.exec(t);
    return m && (m[2] || m[3]) ? Number(m[1] + (m[2] ?? "0").replaceAll(",", "") + (m[3] ?? "")) / (m[4] ? 100 : 1) : typed;
  };
  function formula(text) {
    const words = readFormula(text);
    let at = 0;
    const next = (is) => words[at]?.is === is && ++at;
    const level = (signs, lower, do_) => () => {
      let left = lower();
      while (signs.includes(words[at]?.is)) { const sign = words[at++].is; left = do_(sign, left, lower()); }
      return left;
    };
    const atom = () => {
      const w = words[at++];
      if (!w) wrong("The formula isn't finished");
      if (w.is === "number" || w.is === "text") return w.v;
      if (w.is === "(") { const v = all(); next(")") || wrong("A bracket is missing"); return v; }
      if (w.is === "cell") {
        if (!next(":")) return value(w.v);
        const to = words[at++];
        if (to?.is !== "cell") wrong("The range isn't finished");
        const [a, b] = [cellAt(w.v), cellAt(to.v)];
        const rows = [];
        if (Math.abs(a.row - b.row) * Math.abs(a.col - b.col) > 100_000) wrong("That range is too big");
        for (let r = Math.min(a.row, b.row); r <= Math.max(a.row, b.row); r++) {
          const row = [];
          for (let c = Math.min(a.col, b.col); c <= Math.max(a.col, b.col); c++) row.push(value(colName(c) + (r + 1)));
          rows.push(row);
        }
        return rows;
      }
      if (w.is === "name") {
        if (w.v === "TRUE" || w.v === "FALSE") return w.v === "TRUE";
        next("(") || wrong(`What is ${w.v}?`);
        if (w.v === "IF") { // only the side that counts is worked out, but both must be read
          const yes = one(all()); next(",") || wrong("IF needs more");
          const side = () => { const from = at; try { return { v: all() }; } catch (error) { if (!(error instanceof SheetError)) throw error; skip(from); return { error }; } };
          const a = side(), b = next(",") ? side() : { v: false };
          next(")") || wrong("A bracket is missing");
          const chosen = yes ? a : b;
          if (chosen.error) throw chosen.error;
          return chosen.v;
        }
        if (w.v === "IFERROR") {
          const from = at; let v, failed = false;
          try { v = one(all()); } catch (error) { if (!(error instanceof SheetError)) throw error; failed = true; skip(from); }
          next(",") || wrong("IFERROR needs more");
          const other = all();
          next(")") || wrong("A bracket is missing");
          return failed ? other : v;
        }
        const args = [];
        if (!next(")")) { do args.push(all()); while (next(",")); next(")") || wrong("A bracket is missing"); }
        return Object.hasOwn(functions, w.v) ? functions[w.v](...args) : wrong(`There is no ${w.v}`);
      }
      return wrong("The formula isn't right");
    };
    // skip moves past an argument that could not be worked out.
    const skip = (from) => {
      at = from;
      for (let deep = 0; at < words.length; at++) {
        if (words[at].is === "(") deep++;
        else if (words[at].is === ")" && deep-- === 0) return;
        else if (words[at].is === "," && deep === 0) return;
      }
    };
    const percent = () => { let v = atom(); while (next("%")) v = number(v) / 100; return v; };
    const power = () => { const v = percent(); return next("^") ? number(v) ** number(sign()) : v; };
    const sign = () => next("-") ? -number(sign()) : next("+") ? sign() : power();
    const times = level(["*", "/"], sign, (s, a, b) => s === "*" ? number(a) * number(b) : number(b) ? number(a) / number(b) : wrong("Divided by zero"));
    const plus = level(["+", "-"], times, (s, a, b) => s === "+" ? number(a) + number(b) : number(a) - number(b));
    const join = level(["&"], plus, (_, a, b) => `${one(a)}${one(b)}`);
    const all = level(["=", "<>", "<", ">", "<=", ">="], join, (s, a, b) => {
      [a, b] = [one(a), one(b)];
      if (typeof a === "string" && typeof b === "string") [a, b] = [a.toLowerCase(), b.toLowerCase()];
      return { "=": a === b, "<>": a !== b, "<": a < b, ">": a > b, "<=": a <= b, ">=": a >= b }[s];
    });
    const v = all();
    if (at < words.length) wrong("There is too much in this formula");
    return v;
  }
  for (const id of cells.keys()) try { value(id); } catch (error) { if (!(error instanceof SheetError)) throw error; }
  return done;
}

const shownValue = (v, typed) => v instanceof SheetError ? "!" : typeof v === "boolean" ? v ? "Yes" : "No"
  : typeof v === "number" && typed.startsWith("=") ? String(Number(v.toPrecision(12))) : typed.startsWith("=") ? String(v) : typed;

// shifted moves the cells named in a formula along when it is copied.
const shifted = (typed, cols, rows) => !typed.startsWith("=") ? typed : typed.replace(/"[^"]*"|(\$?)([A-Za-z]{1,3})(\$?)(\d{1,5})(?![\d(A-Za-z])/g, (all, fixCol, col, fixRow, row) => {
  if (!col) return all;
  const c = colNumber(col.toUpperCase()) + (fixCol ? 0 : cols), r = Number(row) + (fixRow ? 0 : rows);
  return c < 0 || r < 1 ? all : fixCol + colName(c) + fixRow + r;
});

// readTable reads lines pasted from another program, or a CSV file.
function readTable(text, comma) {
  text = text.replace(/\r\n?/g, "\n");
  const rows = [[]];
  const re = new RegExp(`(?:"((?:[^"]|"")*)"|([^${comma}\\r\\n]*))(${comma}|\\r?\\n|$)`, "y");
  while (re.lastIndex < text.length) {
    const m = re.exec(text);
    if (!m) break;
    rows.at(-1).push(m[1] !== undefined ? m[1].replaceAll('""', '"') : m[2]);
    if (m[3] !== comma && re.lastIndex < text.length) rows.push([]);
    else if (!m[0]) break;
  }
  return rows;
}

editors.sheet = {
  make: () => ({ info: { cols: 10, rows: 30 }, rows: [] }),
  show(body, root) {
    const cells = new Map(body.rows.map((r) => [r.id, String(r.v ?? "")]));
    let cols = Math.min(100, Math.max(1, body.info.cols ?? 10)), rows = Math.min(2000, Math.max(1, body.info.rows ?? 30));
    let here = "A1";
    const line = el("input", { ariaLabel: "What is in the cell", className: "grow", spellcheck: false });
    const where = el("b", { textContent: here }), why = el("p", { className: "small", role: "status" });
    const table = el("table", { className: "sheet" });
    let values = workOut(cells);
    const boxes = new Map();
    const paint = () => {
      values = workOut(cells);
      for (const [id, box] of boxes) {
        const typed = cells.get(id) ?? "", v = values.get(id);
        if (document.activeElement !== box) box.value = shownValue(v, typed);
        box.className = v instanceof SheetError ? "bad" : typeof v === "number" ? "n" : "";
      }
      const v = values.get(here);
      why.textContent = v instanceof SheetError ? v.message + "." : "";
    };
    const set = (id, text) => { text ? cells.set(id, text) : cells.delete(id); };
    const edit = (id, text) => { if ((cells.get(id) ?? "") !== text) { set(id, text); paint(); changed(); } };
    const go = (id, by = [0, 0]) => { const at = cellAt(id); const to = boxes.get(colName(Math.max(0, at.col + by[0])) + Math.max(1, at.row + 1 + by[1])); to?.focus(); to?.select(); };
    const draw = () => {
      boxes.clear();
      const head = el("tr", {}, el("th"), ...Array.from({ length: cols }, (_, c) => el("th", { textContent: colName(c), scope: "col" })));
      table.replaceChildren(head, ...Array.from({ length: rows }, (_, r) => el("tr", {}, el("th", { textContent: r + 1, scope: "row" }), ...Array.from({ length: cols }, (_, c) => {
        const id = colName(c) + (r + 1);
        const box = el("input", { ariaLabel: id, spellcheck: false });
        box.dataset.row = id;
        boxes.set(id, box);
        return el("td", {}, box);
      }))));
      paint();
    };
    table.addEventListener("focusin", (event) => { const id = event.target.dataset.row; if (!id) return; here = id; where.textContent = id; line.value = event.target.value = cells.get(id) ?? ""; const v = values.get(id); why.textContent = v instanceof SheetError ? v.message + "." : ""; });
    table.addEventListener("input", (event) => { line.value = event.target.value; deskState("Not saved yet"); });
    table.addEventListener("focusout", (event) => { const id = event.target.dataset.row; if (id) { edit(id, event.target.value); paint(); const typed = cells.get(id) ?? ""; event.target.value = shownValue(values.get(id), typed); } });
    table.addEventListener("keydown", (event) => {
      const id = event.target.dataset.row, whole = event.target.selectionStart === 0 && event.target.selectionEnd === event.target.value.length;
      const way = { Enter: event.shiftKey ? [0, -1] : [0, 1], ArrowDown: [0, 1], ArrowUp: [0, -1], ArrowLeft: whole && [-1, 0], ArrowRight: whole && [1, 0] }[event.key];
      if (event.key === "Escape") { event.target.value = cells.get(id) ?? ""; event.target.select(); }
      if (way) { event.preventDefault(); go(id, way); }
      if (event.ctrlKey && event.key.toLowerCase() === "d") { // copy down, as in other programs
        event.preventDefault();
        const at = cellAt(id);
        if (at.row) { const text = shifted(cells.get(colName(at.col) + at.row) ?? "", 0, 1); event.target.value = text; edit(id, text); }
      }
    });
    table.addEventListener("paste", (event) => {
      const text = event.clipboardData.getData("text/plain");
      if (!/[\t\n]/.test(text.trimEnd())) return;
      event.preventDefault();
      fill(readTable(text, "\t"), cellAt(event.target.dataset.row));
    });
    const fill = (lines, at) => {
      rows = Math.min(2000, Math.max(rows, at.row + lines.length));
      cols = Math.min(100, Math.max(cols, at.col + Math.max(...lines.map((l) => l.length))));
      lines.forEach((l, r) => l.forEach((text, c) => { if (at.row + r < rows && at.col + c < cols) set(colName(at.col + c) + (at.row + r + 1), text); }));
      draw();
      changed();
    };
    line.oninput = () => { const box = boxes.get(here); if (box) box.value = line.value; edit(here, line.value); };
    line.onkeydown = (event) => { if (event.key === "Enter") { event.preventDefault(); go(here, [0, 1]); } };
    const button = (textContent, onclick) => el("button", { type: "button", textContent, onclick });
    const file = el("input", { type: "file", accept: ".csv,text/csv", hidden: true });
    file.onchange = () => attempt(null, async () => {
      const f = file.files[0];
      file.value = "";
      if (!f) return;
      if (f.size > 500_000) throw new Error("That file is too big for one sheet.");
      const text = (await f.text()).replace(/^\ufeff/, "");
      fill(readTable(text, text.split("\n")[0].includes(";") && !text.split("\n")[0].includes(",") ? ";" : ","), { row: 0, col: 0 });
    });
    root.append(el("div", { className: "bar" }, where, line), why, el("div", { className: "sheet-box" }, table),
      button("More rows", () => { rows = Math.min(2000, rows + 20); draw(); changed(); }), button("More columns", () => { cols = Math.min(100, cols + 5); draw(); changed(); }),
      button("Open a CSV file", () => file.click()), file,
      el("details", {}, el("summary", { textContent: "What formulas can do" }), el("p", { textContent: "Start with =, such as =B2*1.05 or =SUM(B2:B10). Ctrl+D copies the cell above. You can use:" }), el("p", { className: "small", textContent: ["IF", "IFERROR", ...Object.keys(functions)].sort().join(", ") })));
    draw();
    return () => {
      const box = document.activeElement?.closest?.(".sheet input");
      if (box && table.contains(box)) set(box.dataset.row, box.value);
      return { info: { ...body.info, cols, rows }, rows: [...cells].filter(([, v]) => v).map(([id, v]) => ({ id, v })) };
    };
  },
  file(body) {
    const cells = new Map(body.rows.map((r) => [r.id, String(r.v ?? "")])), values = workOut(cells);
    let right = 0, down = 0;
    for (const id of cells.keys()) { const at = cellAt(id); if (at) { right = Math.max(right, at.col); down = Math.max(down, at.row); } }
    const lines = Array.from({ length: down + 1 }, (_, r) => Array.from({ length: right + 1 }, (_, c) => {
      const id = colName(c) + (r + 1), text = cells.has(id) ? shownValue(values.get(id), cells.get(id)) : "";
      return /[",\r\n]/.test(text) ? `"${text.replaceAll('"', '""')}"` : text;
    }).join(","));
    return { end: "csv", type: "text/csv", text: "\ufeff" + lines.join("\r\n") + "\r\n" };
  },
};
