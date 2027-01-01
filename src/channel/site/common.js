"use strict";
// Shared by the viewers' page and the studio. Text is only ever shown as text.
const $ = (selector, root = document) => root.querySelector(selector);
function el(tag, props = {}, ...children) {
  const node = Object.assign(document.createElement(tag), props);
  node.append(...children);
  return node;
}
function notice(text) {
  const box = $("#notice");
  box.textContent = text.charAt(0).toUpperCase() + text.slice(1);
  box.hidden = false;
  clearTimeout(notice.timer);
  notice.timer = setTimeout(() => { box.hidden = true; }, 9000);
}
// ask sends JSON, or raw bytes if the body is a Blob.
async function ask(path, body) {
  const options = {};
  if (body !== undefined) Object.assign(options, { method: "POST", body: body instanceof Blob ? body : JSON.stringify(body) });
  let response;
  try {
    response = await fetch(path, options);
  } catch {
    throw new Error("The channel can't be reached right now.");
  }
  const data = await response.json();
  if (!response.ok) throw Object.assign(new Error(data.error), { status: response.status });
  return data;
}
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
    attempt($("button:not([type=button])", form), () => action(Object.fromEntries(new FormData(form)), form));
  });
}
const signed = async (path) => {
  const { data } = await ask(path);
  return JSON.parse(new TextDecoder().decode(Uint8Array.from(atob(data), (c) => c.charCodeAt(0))));
};
const money = (cents, currency) => new Intl.NumberFormat([], { style: "currency", currency: currency.toUpperCase() }).format(cents / 100);
const clock = (s) => s ? `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}` : "";
const day = (time) => new Date(time).toLocaleDateString([], { dateStyle: "medium" });
