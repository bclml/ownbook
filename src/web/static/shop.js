"use strict";
// The Shop room: what friends sell, what I bought, and my own shop. The money
// goes straight from buyer to seller. YourBook only keeps the orders.

const goodsPrice = (cents, currency) => { try { return (cents / 100).toLocaleString([], { style: "currency", currency }); } catch { return `${money(cents / 100)} ${currency}`; } };
const orderStates = { asked: "Waiting for the seller", accepted: "Accepted. Time to pay", paid: "Paid", ready: "Sent, or ready to pick up", done: "Finished", cancelled: "Cancelled" };
let myShop = null, windows = [];

async function loadShop() {
  myShop = await call("shop", {});
  drawMyShop();
  drawBought();
  windows = await call("shop-visit", {});
  drawWindows();
}

function drawWindows() {
  $("#shop-none").hidden = windows.some((w) => w.listings.length);
  $("#shop-windows").replaceChildren(...windows.filter((w) => w.listings.length).map((w) => {
    const good = w.stamps.filter((s) => s.good).length;
    const box = el("section", {}, el("h2", { textContent: w.name }));
    if (w.front.about) box.append(el("p", { className: "text", textContent: w.front.about }));
    if (w.stamps.length) box.append(el("details", {}, el("summary", { textContent: `${good} of ${w.stamps.length} buyers were happy` }), el("ul", { className: "plain" }, ...w.stamps.map((s) =>
      el("li", {}, el("b", { textContent: `${s.good ? "Happy" : "Not happy"}: ${s.name}${s.known ? " (your friend)" : ""}` }), s.words ? ` ${s.words}` : "", " ", when(s.time))))));
    box.append(el("ul", { className: "goods" }, ...w.listings.map((l) => goods(w, l))));
    return box;
  }));
}
function goods(w, l) {
  const none = l.left === 0;
  const button = el("button", { type: "button", className: "film" }, l.items?.length ? el("img", { src: `/api/shop-photo?${new URLSearchParams({ seller: w.seller, listing: l.id, n: 0 })}`, alt: "", loading: "lazy" }) : el("span", { className: "blank" }, icon(l.file ? "document" : "tag")),
    el("b", { textContent: l.title }), el("span", { textContent: none ? "Sold out" : l.cents ? goodsPrice(l.cents, l.currency) : "Free" }));
  button.onclick = () => openGoods(w, l);
  return el("li", {}, button);
}
function openGoods(w, l) {
  const ask = $("#goods");
  $("#goods-title").textContent = l.title;
  $("#goods-photos").replaceChildren(...(l.items ?? []).map((_, n) => el("img", { src: `/api/shop-photo?${new URLSearchParams({ seller: w.seller, listing: l.id, n })}`, alt: "", loading: "lazy" })));
  $("#goods-text").textContent = l.text;
  $("#goods-price").textContent = `${l.cents ? goodsPrice(l.cents, l.currency) : "Free"}${l.left > 0 ? `, ${l.left} left` : ""}${l.file ? `. You get a file to download: ${l.fileName}` : ""}`;
  $("#goods-how").textContent = [w.front.pay && `How to pay: ${w.front.pay}`, !l.file && w.front.pickup && `How you get it: ${w.front.pickup}`].filter(Boolean).join("\n");
  const form = $("#goods-order");
  form.hidden = l.left === 0;
  form.reset();
  form.elements.count.max = l.left > 0 ? l.left : 10000;
  $("#goods-count").hidden = Boolean(l.file);
  form.dataset.id = crypto.randomUUID(); // the same if it has to be sent again
  form.order = { seller: w.seller, listing: l.id, cents: l.cents };
  ask.showModal();
}
onSubmit("#goods-order", async (form, { count, note }) => {
  const order = await call("shop-buy", { ...form.order, id: form.dataset.id, count: Number(count || 1), note });
  $("#goods").close();
  await loadShop();
  notice(order.state === "paid" ? "It's yours. Download it under What I ordered." : "Ordered. You hear from the seller here. Don't pay before they accept.");
});
$("#goods-close").onclick = () => $("#goods").close();

function orderLine(o, other, ...more) {
  return el("li", {}, el("div", { className: "grow" }, el("b", { textContent: `${o.count > 1 ? o.count + " × " : ""}${o.title}` }), ` ${o.cents ? goodsPrice(o.cents, o.currency) : "Free"}`, el("br"),
    el("span", { className: "small" }, `${other}, `, when(o.made), `. ${orderStates[o.state]}.`), ...(o.note ? [el("p", { className: "text", textContent: `Buyer: ${o.note}` })] : []), ...(o.words ? [el("p", { className: "text", textContent: `Seller: ${o.words}` })] : []),
    el("div", { className: "row" }, ...more)));
}
function drawBought() {
  $("#shop-bought-box").hidden = !myShop.bought.length;
  $("#shop-bought").replaceChildren(...myShop.bought.map((o) => {
    const more = [], front = windows.find((w) => w.seller === o.seller)?.front;
    if (o.state === "asked" || o.state === "accepted") {
      const cancel = el("button", { type: "button", className: "quiet danger", textContent: "Cancel" });
      cancel.onclick = () => { if (confirm("Cancel this order?")) attempt(cancel, async () => { await call("shop-cancel", { id: o.id }); await loadShop(); }); };
      if (o.state === "accepted" && front?.payLink) more.push(el("a", { className: "button", href: front.payLink, target: "_blank", rel: "noreferrer noopener", textContent: "Pay on " + new URL(front.payLink).host }));
      more.push(cancel);
    }
    if (o.file && ["paid", "ready", "done"].includes(o.state)) more.push(el("a", { className: "button", href: "/api/shop-file?id=" + encodeURIComponent(o.id), download: o.fileName, textContent: "Download" }));
    if (o.state === "done" && !o.stamp) for (const good of [true, false]) {
      const rate = el("button", { type: "button", textContent: good ? "I'm happy" : "I'm not happy" });
      rate.onclick = () => { const words = prompt("What should others know? You can leave it empty. Your name is shown with it.", ""); if (words !== null) attempt(rate, async () => { await call("shop-rate", { id: o.id, good, words }); await loadShop(); }); };
      more.push(rate);
    }
    return orderLine(o, `From ${nameOf(o.seller)}`, ...more);
  }));
}

const moves = { asked: [["accepted", "Accept"], ["cancelled", "Turn down"]], accepted: [["paid", "The money arrived"], ["cancelled", "Cancel"]], paid: [["ready", "Sent, or ready"], ["done", "Finished"], ["cancelled", "Cancel"]], ready: [["done", "Finished"]] };
function drawMyShop() {
  const { front, listings, sold } = myShop, form = $("#shop-front");
  if (!form.contains(document.activeElement)) { for (const key of ["about", "pay", "payLink", "pickup"]) form.elements[key].value = front[key]; form.elements.open.checked = front.open; }
  const open = sold.filter((o) => o.state in moves);
  $("#shop-sold-box").hidden = !sold.length;
  $("#shop-sold").replaceChildren(...[...open, ...sold.filter((o) => !(o.state in moves)).slice(0, 30)].map((o) => orderLine(o, `For ${nameOf(o.buyer)}`, ...(moves[o.state] ?? []).map(([state, text]) => {
    const b = el("button", { type: "button", textContent: text, className: state === "cancelled" ? "quiet danger" : "" });
    b.onclick = () => { const words = prompt("A message to the buyer. You can leave it empty.", ""); if (words !== null) attempt(b, async () => { await call("shop-move", { id: o.id, state, words }); await loadShop(); }); };
    return b;
  }))));
  $("#shop-mine").replaceChildren(...listings.map((l) => {
    const edit = el("button", { type: "button", textContent: "Change" });
    edit.onclick = () => editListing(l);
    return el("li", {}, el("span", { className: "grow" }, el("b", { textContent: l.title }), ` ${l.cents ? goodsPrice(l.cents, l.currency) : "Free"}${l.left >= 0 ? `, ${l.left} left` : ""}${l.hidden ? ", hidden" : ""}`), edit);
  }));
}
onSubmit("#shop-front", async (form, v) => {
  await call("shop-front", { about: v.about, pay: v.pay, payLink: v.payLink, pickup: v.pickup, open: form.elements.open.checked });
  await loadShop();
  notice(form.elements.open.checked ? "Your shop is open for friends who have the Shop switch on." : "Your shop is closed.");
});

let listing = null;
function editListing(l) {
  listing = copyOf(l);
  const form = $("#listing");
  form.reset();
  form.elements.title.value = l.title ?? "";
  form.elements.text.value = l.text ?? "";
  form.elements.price.value = l.cents ? (l.cents / 100).toFixed(2) : "";
  form.elements.currency.value = l.currency ?? localStorage.getItem("ownbook-currency") ?? "CAD";
  form.elements.left.value = l.left >= 0 ? l.left : "";
  form.elements.hidden.checked = Boolean(l.hidden);
  $("#listing-drop").hidden = !l.id;
  drawListing();
  $("#listing-box").showModal();
}
function drawListing() {
  $("#listing-photos").replaceChildren(...(listing.items ?? []).map((id) => {
    const b = el("button", { type: "button", className: "tile", title: "Remove this photo" }, el("img", { src: "/api/library/small?id=" + encodeURIComponent(id), alt: "Photo. Press to remove it" }));
    b.onclick = () => { listing.items = listing.items.filter((i) => i !== id); drawListing(); };
    return b;
  }));
  $("#listing-file").textContent = listing.file ? `Download: ${listing.fileName || "chosen"}. Change it` : "Add a file the buyer downloads";
}
$("#listing-new").onclick = () => editListing({ left: 1, items: [] });
$("#listing-photo").onclick = () => pickOne((item) => { if (item?.kind === "photo" && !(listing.items ??= []).includes(item.id)) listing.items.push(item.id); drawListing(); });
$("#listing-file").onclick = () => pickOne((item) => { listing.file = item?.id ?? ""; listing.fileName = item?.name ?? ""; drawListing(); });
$("#listing-close").onclick = () => $("#listing-box").close();
$("#listing-drop").onclick = (event) => { if (confirm("Take this out of your shop?")) attempt(event.target, async () => { await call("shop-drop", { id: listing.id }); $("#listing-box").close(); await loadShop(); }); };
onSubmit("#listing", async (form, v) => {
  const currency = v.currency.trim().toUpperCase();
  localStorage.setItem("ownbook-currency", currency);
  await call("shop-put", { ...listing, title: v.title, text: v.text, cents: Math.round(Number(v.price || 0) * 100), currency, left: v.left === "" ? -1 : Number(v.left), hidden: form.elements.hidden.checked });
  $("#listing-box").close();
  await loadShop();
});
