"use strict";
// Small helpers. Text from friends is only ever shown as text, never as HTML.
const $ = (selector, root = document) => root.querySelector(selector);

function el(tag, props = {}, ...children) {
  const node = Object.assign(document.createElement(tag), props);
  node.append(...children);
  return node;
}

let noticeTimer;
function notice(text) {
  const box = $("#notice");
  box.textContent = text.charAt(0).toUpperCase() + text.slice(1);
  box.hidden = false;
  clearTimeout(noticeTimer);
  noticeTimer = setTimeout(() => { box.hidden = true; }, 9000);
}

async function call(path, body) {
  const options = body === undefined ? {} : {
    method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body),
  };
  let response;
  try {
    response = await fetch("/api/" + path, options);
  } catch {
    throw new Error("Ownbook isn't running. Start it again on this computer.");
  }
  if (response.status === 401) throw new Error("This page is out of date. Open the link Ownbook printed when it last started.");
  const data = await response.json();
  if (!response.ok) throw new Error(data.error);
  return data;
}

// attempt runs an action with its button disabled, and shows any error.
async function attempt(button, action) {
  if (button) {
    button.disabled = true;
    button.setAttribute("aria-busy", "true");
  }
  $("#notice").hidden = true; // the last message is about something else
  try {
    await action();
  } catch (error) {
    notice(error.message);
  } finally {
    if (button) {
      button.disabled = false;
      button.removeAttribute("aria-busy");
    }
  }
}

function onSubmit(selector, action) {
  const form = $(selector);
  form.addEventListener("submit", (event) => {
    event.preventDefault();
    attempt($("button:not([type=button])", form), () => action(form, Object.fromEntries(new FormData(form))));
  });
}

const countFiles = (n) => n === 1 ? "1 file" : `${n} files`;
const neverHappened = (time) => !time || time.startsWith("0001-");

function when(time) {
  return el("time", { dateTime: time, textContent: new Date(time).toLocaleString([], { dateStyle: "medium", timeStyle: "short" }) });
}

function svg(tag, attributes = {}, ...children) {
  const node = document.createElementNS("http://www.w3.org/2000/svg", tag);
  for (const [name, value] of Object.entries(attributes)) node.setAttribute(name, value);
  node.append(...children);
  return node;
}

const icon = (name) => svg("svg", { viewBox: "0 0 64 64", "aria-hidden": "true" }, svg("use", { href: "#i-" + name }));

// face draws the same friendly face for the same person every time.
function face(seed, extra = "") {
  let n = 7;
  for (const c of seed) n = (n * 31 + c.codePointAt(0)) >>> 0;
  const pick = (list) => { const item = list[n % list.length]; n = Math.floor(n / list.length); return item; };
  const dark = "#1b1b2b";
  const back = pick(["#ffd23f", "#ff9173", "#7cc4ff", "#ffa6cf", "#7fe0c3", "#c3b1ff"]);
  const skin = pick(["#ffe0c2", "#f3c19a", "#d79a6b", "#a86f45", "#7a4b2c"]);
  const hair = pick([dark, "#6b3f1d", "#e0a13a", "#c8553d", "#f5f3ff"]);
  const top = pick([
    "M22 42c0-22 56-22 56 0-14-8-42-8-56 0z",
    "M20 50c-4-34 64-34 60 0-4-10-10-14-16-16-12 6-32 6-44 16z",
    "M24 40l6-18 9 9 11-14 11 14 9-9 6 18c-16-8-36-8-52 0z",
    "M18 66c-6-54 70-54 64 0h-9c2-16-1-24-5-29-12 5-28 5-36 0-4 5-7 13-5 29z",
  ]);
  const mouth = pick(["M39 65c5 7 17 7 22 0", "M40 64h20c0 12-20 12-20 0z", "M42 67c5 4 11 3 16-2"]);
  const line = { fill: mouth.includes("z") ? dark : "none", stroke: dark, "stroke-width": 3.5, "stroke-linecap": "round", "stroke-linejoin": "round" };
  const drawing = svg("svg", { viewBox: "0 0 100 100", "aria-hidden": "true" },
    svg("circle", { cx: 50, cy: 50, r: 50, fill: back }),
    svg("circle", { cx: 50, cy: 55, r: 29, fill: skin }),
    svg("path", { d: top, fill: hair }),
    svg("circle", { cx: 40, cy: 54, r: 3.6, fill: dark }), svg("circle", { cx: 60, cy: 54, r: 3.6, fill: dark }),
    svg("path", { d: mouth, ...line }));
  return el("span", { className: "face " + extra }, drawing);
}

function checkbox(text, name, value, checked) {
  return el("label", { className: "check" }, el("input", { type: "checkbox", name, value, checked }), text);
}

// card is a big picture button that can be chosen.
function card(type, name, value, checked, picture, title, note = "") {
  const label = el("label", {}, el("input", { type, name, value, checked }), icon(picture), title);
  if (note) label.append(el("small", { textContent: note }));
  return label;
}

const ticked = (root) => [...root.querySelectorAll("input:checked")].map((input) => input.value);
