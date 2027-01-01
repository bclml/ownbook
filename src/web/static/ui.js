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
  box.textContent = text;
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
  if (button) button.disabled = true;
  try {
    await action();
  } catch (error) {
    notice(error.message);
  } finally {
    if (button) button.disabled = false;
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

function checkbox(text, name, value, checked) {
  return el("label", {}, el("input", { type: "checkbox", name, value, checked }), text);
}

const ticked = (root) => [...root.querySelectorAll("input:checked")].map((input) => input.value);
