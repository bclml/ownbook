"use strict";
// Records: cards with the same few fields, such as a maintenance log. Each kind
// is described by a list of fields and, if useful, facts about the whole.

const recordKinds = {
  logbook: {
    info: [["thing", "What is it?", "text", "2014 Civic, furnace, roof"], ["serial", "Serial or plate number", "text"], ["bought", "Bought", "date"]],
    fields: [["day", "Day", "date"], ["what", "What was done", "text", "Oil change"], ["cost", "Cost", "money"], ["reading", "Kilometres or hours", "number"], ["who", "Done by", "text"], ["next", "Next time", "text", "Oil change"], ["due", "Due", "date"], ["item", "Receipt or photo", "item"], ["note", "Notes", "long"]],
    title: (r) => r.what, add: "Add an entry", start: () => ({ day: today() }), sum: ["cost"], newest: "day",
    help: "For a car, furnace, roof or machine. Print it or save a file to hand over when you sell.",
  },
  warranties: {
    fields: [["name", "What", "text", "Fridge, passport, insurance"], ["due", "Ends on", "date"], ["bought", "Bought or started", "date"], ["cost", "Cost", "money"], ["who", "Company", "text"], ["phone", "Phone or website", "text"], ["item", "Receipt or photo", "item"], ["note", "Notes", "long"], ["done", "Dealt with", "tick"]],
    title: (r) => r.name, add: "Add one", start: () => ({}), newest: "due", help: "You see them at the top of Documents a month before they end.",
  },
  parts: {
    fields: [["name", "What", "text", "Living room paint, furnace filter"], ["size", "Size, colour or part number", "text"], ["place", "Where it is used", "text"], ["shop", "Where to buy it", "text"], ["left", "How many are left", "number"], ["item", "Photo", "item"], ["note", "Notes", "long"]],
    title: (r) => r.name, add: "Add one", start: () => ({}),
  },
  expenses: {
    info: [["rate", "Paid per kilometre", "money"]],
    fields: [["day", "Day", "date"], ["what", "What for", "text"], ["job", "Job or customer", "text"], ["cost", "Cost", "money"], ["km", "Kilometres driven", "number"], ["item", "Receipt", "item"], ["note", "Notes", "long"]],
    title: (r) => r.what, add: "Add one", start: () => ({ day: today() }), sum: ["cost", "km"], newest: "day",
    extra: (body, sums) => Number(body.info.rate) && sums.km ? `Driving at ${money(body.info.rate)} each: ${money(sums.km * Number(body.info.rate))}. Together: ${money(sums.cost + sums.km * Number(body.info.rate))}.` : "",
  },
  places: {
    fields: [["name", "Name", "text", "Campsite, trail head, water tap"], ["lat", "Latitude", "number"], ["lon", "Longitude", "number"], ["note", "Notes", "long"], ["item", "Photo", "item"]],
    title: (r) => r.name, add: "Add a place", start: () => ({}), sorted: true, help: "They show under the map in Maps. Touch the map there to add one.",
  },
  contacts: {
    fields: [["name", "Name", "text"], ["phone", "Phone", "tel"], ["email", "Email", "email"], ["address", "Address", "long"], ["birthday", "Birthday", "date"], ["work", "Work", "text"], ["note", "Notes", "long"]],
    title: (r) => r.name, add: "Add someone", start: () => ({}), sorted: true,
    help: "People who don't have YourBook too. Only you see this.",
  },
};
const money = (n) => (Number(n) || 0).toLocaleString([], { minimumFractionDigits: 2, maximumFractionDigits: 2 });

function fieldBox(row, [key, label, type, hint], id) {
  const value = row[key];
  const common = { oninput: changed, onchange: changed };
  let box, read;
  if (type === "tick") {
    box = el("input", { type: "checkbox", checked: Boolean(value), ...common });
    read = () => box.checked;
  } else if (type === "item") {
    let item = value ?? "";
    const look = el("a", { target: "_blank", className: "button", textContent: "Open" });
    const pick = el("button", { type: "button" });
    const draw = () => { pick.textContent = item ? "Change" : "Choose from my library"; look.hidden = !item; if (item) look.href = "/api/library/file?id=" + encodeURIComponent(item); };
    pick.onclick = () => pickOne((i) => { item = i?.id ?? ""; draw(); changed(); if (item) attempt(null, () => readReceipt(item, id)); });
    draw();
    return { node: el("div", { className: "field" }, el("span", { className: "label", textContent: label }), look, " ", pick), read: () => item };
  } else if (type === "long") {
    box = el("textarea", { value: value ?? "", rows: 2, maxLength: 5000, ...common });
    read = () => box.value;
  } else {
    const kind = { money: "number", number: "number", date: "date", tel: "tel", email: "email" }[type] ?? "text";
    box = el("input", { type: kind, value: value ?? "", placeholder: hint ?? "", maxLength: 300, ...common });
    if (kind === "number") box.step = type === "money" ? "0.01" : "any";
    read = () => box.value;
  }
  box.dataset.row = id;
  box.dataset.field = key;
  return { node: el("label", { className: type === "tick" ? "check" : "field" }, ...(type === "tick" ? [box, label] : [label, box])), read };
}

for (const [kind, k] of Object.entries(recordKinds)) {
  const order = (rows) => k.newest ? rows.toSorted((a, b) => String(b[k.newest] ?? "").localeCompare(String(a[k.newest] ?? ""))) : k.sorted ? rows.toSorted((a, b) => String(a.name ?? "").localeCompare(String(b.name ?? ""))) : rows;
  editors[kind] = {
    make: () => ({ info: {}, rows: [] }),
    show(body, root) {
      const about = (k.info ?? []).map((f) => [f[0], fieldBox(body.info, f, "info")]);
      const cards = [];
      const list = el("ul", { className: "plain records" }), sum = el("p", { role: "status" });
      const read = () => ({
        info: { ...body.info, ...Object.fromEntries(about.map(([key, f]) => [key, f.read()])) },
        rows: cards.map((c) => ({ ...c.row, ...Object.fromEntries(c.fields.map(([key, f]) => [key, f ? f.read() : c.row[key]]).filter(([, v]) => v !== "" && v !== undefined)) })),
      });
      const count = () => {
        const now = read(), sums = Object.fromEntries((k.sum ?? []).map((key) => [key, now.rows.reduce((t, r) => t + (Number(r[key]) || 0), 0)]));
        sum.textContent = k.sum && now.rows.length ? `Total cost: ${money(sums.cost)}${"km" in sums ? `, ${sums.km} km` : ""}. ${k.extra?.(now, sums) ?? ""}` : "";
      };
      const add = (row, first) => {
        const title = el("b"), note = el("small");
        const box = el("details", { open: Boolean(first) }, el("summary", {}, title, " ", note));
        const c = { row, fields: k.fields.map((f) => [f[0], null]), box };
        const name = () => {
          const now = Object.fromEntries(c.fields.map(([key, f]) => [key, f ? f.read() : row[key]]));
          title.textContent = k.title(now) || "New";
          note.textContent = [now.day && dated(now.day + "T12:00"), now.due && "due " + dated(now.due + "T12:00"), now.phone, now.size, now.cost && money(now.cost)].filter(Boolean).join(", ");
        };
        // The fields are only made when a card is opened, so long lists stay quick.
        const open = () => {
          if (!box.open || c.fields[0][1]) return;
          c.fields = k.fields.map((f) => [f[0], fieldBox(row, f, row.id)]);
          const gone = el("button", { type: "button", className: "quiet danger", textContent: "Delete" });
          gone.onclick = () => { if (confirm(`Delete "${title.textContent}"?`)) { cards.splice(cards.indexOf(c), 1); li.remove(); count(); changed(); } };
          box.append(el("div", { className: "fields" }, ...c.fields.map(([, f]) => f.node)), gone);
          box.addEventListener("input", () => { name(); count(); });
        };
        box.ontoggle = open;
        open();
        name();
        const li = el("li", {}, box);
        first ? list.prepend(li) : list.append(li);
        first ? cards.unshift(c) : cards.push(c);
        return c;
      };
      for (const r of order(body.rows)) add(r);
      const more = el("button", { type: "button", className: "go", textContent: k.add });
      more.onclick = () => { const c = add({ id: newID(), ...k.start() }, true); c.fields[1]?.[1]?.node.querySelector("input,textarea")?.focus(); count(); changed(); };
      const facts = el("div", { className: "fields" }, ...about.map(([, f]) => f.node));
      facts.addEventListener("input", count);
      root.append(...(k.help ? [el("p", { className: "small", textContent: k.help })] : []), facts, more, sum, list);
      count();
      return read;
    },
    file(body) {
      const quote = (v) => /[",\r\n]/.test(v) ? `"${v.replaceAll('"', '""')}"` : v;
      const fields = k.fields.filter(([, , type]) => type !== "item");
      const lines = [fields.map(([, label]) => label), ...order(body.rows).map((r) => fields.map(([key]) => r[key] === true ? "Yes" : String(r[key] ?? "")))];
      return { end: "csv", type: "text/csv", text: "\ufeff" + lines.map((l) => l.map(quote).join(",")).join("\r\n") + "\r\n" };
    },
  };
}

// An invoice or a quote. Printing it, or saving it as a PDF, is how it is sent.
editors.bill = {
  make: () => ({ info: { type: "Invoice", day: today(), number: "1", tax: "", taxName: "GST" }, rows: [{ id: newID(), what: "", count: "1", price: "" }] }),
  show(body, root) {
    const type = el("select", { ariaLabel: "Kind", onchange: changed }, ...["Invoice", "Quote", "Receipt"].map((t) => el("option", { textContent: t })));
    type.value = body.info.type ?? "Invoice";
    const facts = [["number", "Number", "text"], ["day", "Date", "date"], ["pay", "Pay before", "date"], ["from", "From (your name, address and tax number)", "long"], ["to", "To", "long"], ["taxName", "Name of the tax", "text"], ["tax", "Tax in %", "number"], ["currency", "Currency", "text", "CAD"], ["note", "How to pay, or other notes", "long"]].map((f) => [f[0], fieldBox(body.info, f, "info")]);
    const lines = [];
    const table = el("tbody"), totals = el("tfoot");
    const read = () => ({ info: { ...body.info, type: type.value, ...Object.fromEntries(facts.map(([key, f]) => [key, f.read()])) }, rows: lines.map((l) => ({ id: l.id, what: l.what.value, count: l.count.value, price: l.price.value })) });
    const count = () => {
      const { info, rows } = read();
      const cents = rows.map((r) => Math.round((Number(r.count) || 0) * (Number(r.price) || 0) * 100));
      lines.forEach((l, n) => { l.sum.textContent = money(cents[n] / 100); });
      const sub = cents.reduce((a, b) => a + b, 0), tax = Math.round(sub * (Number(info.tax) || 0) / 100);
      const row = (name, n) => el("tr", {}, el("td", { colSpan: 3, textContent: name }), el("td", { className: "n", textContent: money(n / 100) }), el("td"));
      totals.replaceChildren(...(tax ? [row("Before tax", sub), row(`${info.taxName || "Tax"} ${info.tax}%`, tax)] : []), row(`Total ${info.currency ?? ""}`, sub + tax));
    };
    const add = (r) => {
      const input = (key, label, type = "text") => { const i = el("input", { type, value: r[key] ?? "", ariaLabel: label, maxLength: 300 }); if (type === "number") i.step = "any"; i.dataset.row = r.id; i.dataset.field = key; return i; };
      const l = { id: r.id, what: input("what", "What"), count: input("count", "How many", "number"), price: input("price", "Price each", "number"), sum: el("td", { className: "n" }) };
      const gone = el("button", { type: "button", className: "quiet no-print", textContent: "×", ariaLabel: "Remove this line" });
      const tr = el("tr", {}, el("td", {}, l.what), el("td", {}, l.count), el("td", {}, l.price), l.sum, el("td", {}, gone));
      gone.onclick = () => { lines.splice(lines.indexOf(l), 1); tr.remove(); count(); changed(); };
      lines.push(l);
      table.append(tr);
      return l;
    };
    for (const r of body.rows) add(r);
    const more = el("button", { type: "button", className: "no-print", textContent: "Add a line" });
    more.onclick = () => { add({ id: newID(), count: "1" }).what.focus(); count(); changed(); };
    root.append(type, el("div", { className: "fields" }, ...facts.map(([, f]) => f.node)),
      el("table", { className: "bill" }, el("thead", {}, el("tr", {}, ...["What", "How many", "Price each", "Total", ""].map((textContent) => el("th", { textContent })))), table, totals), more);
    root.oninput = () => { count(); changed(); };
    count();
    return read;
  },
  file: (body, title) => ({ end: "csv", type: "text/csv", text: "\ufeffWhat,How many,Price each\r\n" + body.rows.map((r) => [r.what, r.count, r.price].map((v) => `"${String(v ?? "").replaceAll('"', '""')}"`).join(",")).join("\r\n") + "\r\n" }),
};

// readReceipt fills in the cost and day of a receipt, where they are still
// empty. Without the helper program that reads pictures, nothing happens.
async function readReceipt(item, row) {
  const empty = (field) => { const box = document.querySelector(`[data-row="${CSS.escape(String(row))}"][data-field="${field}"]`); return box && !box.value ? box : null; };
  const cost = empty("cost"), day = empty("day") ?? empty("bought");
  if (!cost && !day) return;
  let text;
  try { ({ text } = await call("library-text", { id: item })); } catch { return; }
  const amount = (line) => [...line.matchAll(/(\d{1,3}(?:[ ,]\d{3})+|\d+)[.,](\d{2})(?!\d)/g)].map((m) => Number(m[1].replace(/[ ,]/g, "") + "." + m[2])).at(-1);
  const totals = text.split("\n").filter((l) => /total|amount due|montant|balance due/i.test(l) && !/sub|sous/i.test(l)).map(amount).filter(Boolean);
  const date = text.match(/\b(20\d\d)[-/.](0[1-9]|1[0-2])[-/.](0[1-9]|[12]\d|3[01])\b/);
  const filled = [];
  if (cost && totals.length) { cost.value = Math.max(...totals).toFixed(2); filled.push("the total"); }
  if (day && date) { day.value = date.slice(1).join("-"); filled.push("the day"); }
  if (!filled.length) return;
  changed();
  notice(`Filled in ${filled.join(" and ")} from the receipt. Check that it is right.`);
}

// pickOne lets someone choose one file from their library.
function pickOne(then) {
  attempt(null, async () => {
    const found = await Promise.all(["photo", "document"].map((kind) => call("library?" + new URLSearchParams({ kind, limit: 60 }))));
    const items = found.flatMap((f) => f.items).sort((a, b) => b.date.localeCompare(a.date));
    const done = (item) => { $("#picker").close(); then(item); };
    const none = el("button", { type: "button", className: "tile", textContent: "None" });
    none.onclick = () => done(null);
    $("#picker-empty").hidden = items.length > 0;
    $("#picker-items").replaceChildren(none, ...items.map((item) => { const t = tile(item); t.onclick = () => done(item); return t; }));
    $("#picker").showModal();
  });
}

// Everyday helpers that need no internet.
const units = {
  Length: { millimetres: .001, centimetres: .01, metres: 1, kilometres: 1000, inches: .0254, feet: .3048, yards: .9144, miles: 1609.344 },
  Weight: { grams: .001, kilograms: 1, tonnes: 1000, ounces: .028349523125, pounds: .45359237 },
  Volume: { millilitres: .001, litres: 1, "teaspoons (US)": .00492892159375, "tablespoons (US)": .01478676478125, "cups (US)": .2365882365, "pints (US)": .473176473, "gallons (US)": 3.785411784, "gallons (UK)": 4.54609 },
  Area: { "square metres": 1, "square feet": .09290304, acres: 4046.8564224, hectares: 10000, "square kilometres": 1e6 },
  Speed: { "km/h": 1 / 3.6, mph: .44704, knots: 1852 / 3600, "m/s": 1 },
  Temperature: { Celsius: [1, 273.15], Fahrenheit: [5 / 9, 459.67 * 5 / 9], Kelvin: [1, 0] },
};
{
  const kind = $("#unit-kind"), from = $("#unit-from"), to = $("#unit-to"), n = $("#unit-n");
  const work = () => {
    const all = units[kind.value], [a, b] = [all[from.value], all[to.value]];
    const base = Array.isArray(a) ? Number(n.value) * a[0] + a[1] : Number(n.value) * a;
    const out = Array.isArray(b) ? (base - b[1]) / b[0] : base / b;
    $("#unit-out").textContent = `${Number(out.toPrecision(7))} ${to.value}`;
  };
  kind.replaceChildren(...Object.keys(units).map((textContent) => el("option", { textContent })));
  kind.onchange = () => { for (const [s, at] of [[from, 0], [to, 1]]) { s.replaceChildren(...Object.keys(units[kind.value]).map((textContent) => el("option", { textContent }))); s.selectedIndex = at; } work(); };
  from.onchange = to.onchange = n.oninput = work;
  kind.onchange();
  const zone = $("#zone-to"), at = $("#zone-at");
  const names = Intl.supportedValuesOf?.("timeZone") ?? ["UTC", "Europe/London", "America/Toronto", "America/Vancouver"];
  zone.replaceChildren(...names.map((name) => el("option", { value: name, textContent: name.replaceAll("_", " ") })));
  const tell = () => { $("#zone-out").textContent = at.value ? new Date(at.value).toLocaleString([], { timeZone: zone.value, dateStyle: "full", timeStyle: "short" }) : ""; };
  at.value = new Date(Date.now() - new Date().getTimezoneOffset() * 60_000).toISOString().slice(0, 16);
  zone.onchange = at.oninput = tell;
  tell();
  const rate = () => { $("#money-out").textContent = money(Number($("#money-n").value) * Number($("#money-rate").value)); };
  $("#money-rate").value = localStorage.getItem("ownbook-rate") ?? "1";
  $("#money-n").oninput = rate;
  $("#money-rate").oninput = () => { localStorage.setItem("ownbook-rate", $("#money-rate").value); rate(); };
  rate();
}
