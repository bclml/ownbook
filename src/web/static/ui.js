"use strict";
// Small helpers. Text from friends is only ever shown as text, never as HTML.
const $ = (selector, root = document) => root.querySelector(selector);

// el builds a piece of the page. Text given to it can never become HTML.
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

// call asks the box for something, or with a body tells it to do something.
async function call(path, body) {
  const options = body === undefined ? {} : {
    method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body),
  };
  let response;
  try {
    response = await fetch("/api/" + path, options);
  } catch {
    throw new Error(`YourBook isn't running. Start it again on ${thisDevice}.`);
  }
  if (response.status === 401) throw new Error("This page is out of date. Open the link YourBook printed when it last started.");
  const data = await response.json();
  if (!response.ok) throw Object.assign(new Error(data.error), { away: data.away });
  return data;
}

// inApp is the Android app's side of the page, or null in a browser.
const inApp = typeof YourBookApp === "object" ? YourBookApp : null;
// ownRadio: this phone can have a MeshCore radio of its own, over Bluetooth.
const ownRadio = Boolean(inApp?.radio?.());
const thisDevice = inApp ? "this phone" : "this computer";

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
    if (inApp && /permission denied|operation not permitted/i.test(error.message)) inApp.allFiles();
  } finally {
    if (button) {
      button.disabled = false;
      button.removeAttribute("aria-busy");
    }
  }
}

// mode sets the page's look, and hides what only works on the box's computer.
function mode(name) {
  document.body.className = name + (inApp ? " in-app" : "") + (page.remote ? " remote" : "") + (page.browser ? " browser" : "") + (page.machine ? " machine" : "");
}

// onSubmit runs an action with the values of a form.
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

const icon = (name) => svg("svg", { viewBox: "0 0 24 24", "aria-hidden": "true" }, svg("use", { href: "#i-" + name }));

// face is a round badge with someone's initials, in the same colour every time.
function face(seed, name, extra = "") {
  let n = 7;
  for (const c of seed) n = (n * 31 + c.codePointAt(0)) >>> 0;
  const colours = ["#b3261e", "#9a4a00", "#1f6f43", "#0b6b75", "#1e5bb8", "#6a3fb5", "#a12a6b", "#4a5568"];
  const letters = name.trim().split(/\s+/).slice(0, 2).map((word) => [...word][0] ?? "").join("").toUpperCase();
  const text = svg("text", { x: 50, y: 52, fill: "#fff", "font-size": letters.length > 1 ? 36 : 44, "font-weight": 600, "text-anchor": "middle", "dominant-baseline": "central" }, letters || "?");
  return el("span", { className: "face " + extra },
    svg("svg", { viewBox: "0 0 100 100", "aria-hidden": "true" }, svg("circle", { cx: 50, cy: 50, r: 50, fill: colours[n % colours.length] }), text));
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
