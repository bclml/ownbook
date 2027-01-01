"use strict";
// Computers that still run DOS: a disk for each, and files that go to them.
let dosAll = [];
async function loadDos() {
  dosAll = await call("dos", {});
  $("#dos-list").replaceChildren(...dosAll.map((c) => {
    const disk = el("a", { className: "button", href: "/api/dos-disk?id=" + encodeURIComponent(c.id), download: "yourbook-dos.zip", textContent: "Get its disk" });
    disk.onclick = (event) => {
      event.preventDefault();
      attempt(null, async () => {
        const answer = await fetch(disk.href);
        if (!answer.ok) throw new Error((await answer.json()).error);
        const url = URL.createObjectURL(await answer.blob()), link = el("a", { href: url, download: "yourbook-dos.zip" });
        link.click();
        setTimeout(() => URL.revokeObjectURL(url), 60000);
      });
    };
    const remove = el("button", { type: "button", className: "quiet danger", textContent: "Remove" });
    remove.onclick = () => attempt(remove, async () => { if (confirm(`Stop backing up ${c.name}? Its files stay in your library.`)) { await call("dos-remove", { id: c.id }); await loadDos(); } });
    return el("li", {}, el("span", { className: "grow", textContent: `${c.name}. ${c.last ? `Backed up ${new Date(c.last).toLocaleString()}, ${countFiles(c.files)}.` : "Not backed up yet."}${c.waiting.length ? ` ${countFiles(c.waiting.length)} wait for it.` : ""}` }), disk, remove);
  }));
}
$("#dos").ontoggle = () => { if ($("#dos").open) attempt(null, loadDos); };
onSubmit("#dos-form", async (form, { title }) => { await call("dos-add", { title }); form.reset(); await loadDos(); });

function drawDosGive(item) {
  const at = $("#viewer-dos");
  at.hidden = !item.id || !dosAll.length;
  at.replaceChildren(...(at.hidden ? [] : dosAll.map((c) => {
    const b = el("button", { type: "button", textContent: `Send to ${c.name}` });
    b.onclick = () => attempt(b, async () => { await call("dos-give", { id: item.id, to: c.id }); notice(`${c.name} gets it the next time OBSYNC runs there.`); });
    return b;
  })));
}
