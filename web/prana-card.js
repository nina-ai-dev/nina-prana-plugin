// nina-prana-card: the prana plugin's card on her Settings: the Prana units, each one's room in her home (the user,
// 2026-12-06: "as in case of Tuya… we should be able to assign ventilation to the room"). It extends her card frame
// (window.Nina from nina-cards.js) and talks to the plugin's own process through her panel: plugin_call to its /ui/...,
// its state back as plugin events ({"ev": "plugin", "plugin": "prana", "event": "prana_state", ...}). A unit's room
// joins her home's map at her next start. "Look for units" (the maintainer, 2026-12-16): Nina looks on the local
// network for units announcing themselves (_prana._tcp; its plugin follows her look and tells this card), each found
// shown with its name in Prana's app, a room and Add.
await customElements.whenDefined("nina-whatsapp-card"); // nina-cards.js loaded: window.Nina is there
const { Base, api, stream } = window.Nina;
const call = (path, body) => api("/api/do", { action: "plugin_call", arg: JSON.stringify({ plugin: "prana", path, body: body || {} }) });
const esc = (s) => String(s ?? "").replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c]);

class NinaPranaCard extends Base {
  get css() {
    return `
      .units { display: flex; flex-direction: column; gap: 6px; margin: 6px 0; }
      .s { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; background: rgba(0,0,0,.35); border-radius: 10px; padding: 8px 12px; }
      .s .n { flex: 1; min-width: 10em; } .s .n b { font-weight: 600; } .s .n .id { opacity: .6; font-size: .82em; }
      .s button { padding: 6px 12px; background: rgba(255,255,255,.12); } .s select, .s input.nr { max-width: 11em; }
      .msg { min-height: 1.2em; } .err { color: #f0a08a; } h4 { margin: 10px 0 2px; font-weight: 600; font-size: .95em; }`;
  }
  setConfig(c) {
    this.c = c || {};
    if (this.root) return;
    const el = this.frame("weather", 2, "mdi:fan", this.c.title || "Prana ventilation", this.c.subtitle || "your Prana units on your Wi-Fi, each in its room");
    el.innerHTML = `
      <div class="units"></div>
      <h4>Add a unit</h4>
      <div class="row"><button class="scan">Look for units on your Wi-Fi</button></div>
      <div class="units found"></div>
      <div class="row"><input class="host" placeholder="its address on your Wi-Fi (192.168.1.130)" spellcheck="false" autocomplete="off">
        <input class="room" placeholder="its room (bedroom)" style="flex: .5"><button class="add">Add</button></div>
      <div class="note msg"></div>`;
    const q = (x) => this.root.querySelector(x);
    q(".scan").addEventListener("click", () => this.act("looking for Prana units on your Wi-Fi…", "/ui/scan"));
    q(".add").addEventListener("click", () => this.act("looking for the unit…", "/ui/add", { host: q(".host").value.trim(), room: q(".room").value.trim() },
      () => { q(".host").value = q(".room").value = ""; }));
  }
  getCardSize() { return 4; }
  async act(wait, path, body, done) {
    const m = this.root.querySelector(".msg");
    m.classList.remove("err"); m.textContent = wait;
    const r = await call(path, body).catch((e) => ({ error: String(e) }));
    if (r?.error) { m.classList.add("err"); m.textContent = String(r.error).replace(/^plugin_call: /, ""); return; }
    done?.();
  }
  connectedCallback() {
    if (this.listening) return;
    this.listening = true;
    stream().addEventListener("ev", (m) => { const e = JSON.parse(m.data); if (e.ev === "plugin" && e.plugin === "prana" && e.event === "prana_state") this.take(e); });
    call("/ui/state").then((r) => { if (r?.error) this.root.querySelector(".msg").textContent = "the prana plugin is not running: " + r.error; });
  }
  take(st) {
    const q = (x) => this.root.querySelector(x), box = q(".units:not(.found)");
    this.takeFound(st, q(".found"));
    q(".scan").disabled = !!st.scanning;
    q(".scan").textContent = st.scanning ? "Looking…" : "Look for units on your Wi-Fi";
    if (st.note) { const m = q(".msg"); m.classList.remove("err"); m.textContent = st.note; }
    box.replaceChildren();
    if (!(st.units || []).length) { const d = document.createElement("div"); d.className = "note"; d.textContent = st.link === "unset" ? `not set up yet: ${st.link_why}. Add one by its address below.` : "no unit yet: add one by its address"; box.append(d); }
    for (const u of st.units || []) {
      const d = document.createElement("div"); d.className = "s";
      const what = u.answering === false ? "not answering" : u.on ? `running · ${u.preset || "normal"}${u.speed ? ` · speed ${u.speed}` : ""}` : "stopped";
      const out = u.outside != null ? ` · outside ${Number(u.outside).toFixed(1)}°` : "";
      d.innerHTML = `<div class="n"><b>${esc(u.label || u.host)}</b><div class="id">${esc(u.host)} · ${esc(what)}${esc(out)}</div></div>`;
      // its room: one of her home's rooms, or another typed in place (no dialog); in her home at her next start
      const rooms = [...(st.rooms || [])];
      if (u.room && !rooms.includes(u.room)) rooms.push(u.room);
      const sel = document.createElement("select"); sel.title = "its room in her home";
      for (const [v, label] of [["", "no room"], ...rooms.map((r) => [r, r]), ["+", "another room…"]]) {
        const o = document.createElement("option"); o.value = v; o.textContent = label; o.selected = v === (u.room || ""); sel.append(o);
      }
      const nr = document.createElement("input"); nr.className = "nr"; nr.placeholder = "the room's name"; nr.style.display = "none";
      sel.addEventListener("change", () => {
        if (sel.value === "+") { nr.style.display = ""; nr.focus(); return; }
        nr.style.display = "none";
        this.act("its room…", "/ui/room", { host: u.host, room: sel.value });
      });
      nr.addEventListener("keydown", (ev) => { if (ev.key === "Enter" && nr.value.trim()) this.act("its room…", "/ui/room", { host: u.host, room: nr.value.trim() }); });
      const rm = document.createElement("button"); rm.textContent = "Remove";
      rm.addEventListener("click", () => this.act("taking it out…", "/ui/remove", { host: u.host }));
      d.append(sel, nr, rm); box.append(d);
    }
  }
}
// takeFound: the units her last look found that are not here yet, each with a room and Add (by its address, as typed).
NinaPranaCard.prototype.takeFound = function (st, box) {
  box.replaceChildren();
  const here = new Set((st.units || []).map((u) => u.host));
  for (const f of st.found || []) {
    if (here.has(f.host)) continue;
    const d = document.createElement("div"); d.className = "s";
    d.innerHTML = `<div class="n"><b>${esc(f.label || f.name || f.host)}</b><div class="id">${esc(f.host)} · found on your Wi-Fi</div></div>`;
    const sel = document.createElement("select"); sel.title = "its room in her home";
    for (const [v, label] of [["", "its room…"], ...(st.rooms || []).map((r) => [r, r]), ["+", "another room…"]]) {
      const o = document.createElement("option"); o.value = v; o.textContent = label; sel.append(o);
    }
    const nr = document.createElement("input"); nr.className = "nr"; nr.placeholder = "the room's name"; nr.style.display = "none";
    sel.addEventListener("change", () => { nr.style.display = sel.value === "+" ? "" : "none"; if (sel.value === "+") nr.focus(); });
    const add = document.createElement("button"); add.textContent = "Add";
    add.addEventListener("click", () => {
      const room = sel.value === "+" ? nr.value.trim() : sel.value;
      this.act("adding " + (f.label || f.host) + "…", "/ui/add", { host: f.host, room });
    });
    d.append(sel, nr, add); box.append(d);
  }
};
customElements.define("nina-prana-card", NinaPranaCard);
