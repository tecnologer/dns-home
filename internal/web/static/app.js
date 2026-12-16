// Progressive enhancement only: every page works without this file.
(() => {
  const messages = JSON.parse(document.currentScript.dataset.messages);
  const tr = (text) => messages[text] || text;
  const root = document.documentElement;

  // Theme: "light", "dark" or absent (follow the OS). Runs before first paint (blocking <script> in <head>).
  const saved = localStorage.getItem("theme");
  if (saved === "light" || saved === "dark") root.dataset.theme = saved;

  document.addEventListener("DOMContentLoaded", () => {
    const language = document.querySelector('form[action="/setup/language"] select');
    if (language) {
      const preview = () => {
        const { heading, label, hint, continue: next } = language.selectedOptions[0].dataset;
        root.lang = language.value;
        document.title = `DNS-Home: ${label}`;
        language.form.querySelector("h1").textContent = heading;
        language.form.querySelector(".language-label").textContent = label;
        language.form.querySelector("small").textContent = hint;
        language.form.querySelector("button").textContent = next;
      };
      language.addEventListener("change", preview);
      window.addEventListener("pageshow", preview);
    }

    const switcher = document.querySelector(".theme");
    if (switcher) {
      const mark = () => {
        const current = root.dataset.theme || "system";
        for (const btn of switcher.querySelectorAll("button")) {
          btn.setAttribute("aria-pressed", String(btn.value === current));
        }
      };
      switcher.hidden = false;
      switcher.addEventListener("click", (event) => {
        const btn = event.target.closest("button");
        if (!btn) return;
        if (btn.value === "system") {
          delete root.dataset.theme;
          localStorage.removeItem("theme");
        } else {
          root.dataset.theme = btn.value;
          localStorage.setItem("theme", btn.value);
        }
        mark();
      });
      mark();
    }

    // Copy: the header button copies the device as text and says so in a toast. Without JS it stays hidden.
    const toast = document.createElement("div");
    toast.className = "toast";
    toast.setAttribute("role", "status");
    document.body.append(toast);
    let toastTimer;
    for (const btn of document.querySelectorAll(".device .copy")) {
      btn.hidden = false;
      btn.addEventListener("click", async (event) => {
        event.preventDefault(); // inside <summary>: don't open the editor
        try {
          await navigator.clipboard.writeText(btn.dataset.copy);
          toast.textContent = tr("Device copied");
        } catch {
          toast.textContent = tr("Couldn't copy: the browser blocked the clipboard");
        }
        toast.classList.add("show");
        clearTimeout(toastTimer);
        toastTimer = setTimeout(() => toast.classList.remove("show"), 2000);
      });
    }

    // Refresh: spins while the server rescans; the page reloads when it's done.
    for (const btn of document.querySelectorAll(".device .refresh")) {
      btn.addEventListener("click", () => btn.classList.add("busy"));
    }

    // Add page: scans the network as it opens, so a device that just joined shows up. Without JS
    // the page shows the list as of the last background refresh.
    const nearby = document.querySelector(".nearby");
    if (nearby) networkDiscovery(nearby);

    // Device filter: hides rows whose text doesn't contain the query.
    const filter = document.querySelector("#filter");
    if (filter) {
      const rows = document.querySelectorAll(".device");
      const empty = document.querySelector("#no-match");
      filter.closest(".search").hidden = false;
      const applyFilter = () => {
        const query = filter.value.trim().toLowerCase();
        let shown = 0;
        for (const row of rows) {
          const match = row.dataset.search.toLowerCase().includes(query);
          row.hidden = !match;
          if (match) shown++;
        }
        empty.hidden = shown > 0;
      };
      filter.addEventListener("input", applyFilter);
      window.addEventListener("pageshow", applyFilter);
    }

    for (const identity of document.querySelectorAll(".identity")) deviceForm(identity.closest("form"));

    sessionWarning();

    // Setup, DNS provider: typing in the Custom field marks Custom; Test speed says it's working.
    const custom = document.querySelector('input[name="custom_upstreams"]:not([type=hidden])');
    if (custom) {
      const pick = () => { document.querySelector('input[name="provider"][value="custom"]').checked = true; };
      custom.addEventListener("focus", pick);
      custom.addEventListener("input", pick);
    }
    const tester = document.querySelector('button[formaction="/setup/upstreams/test"]');
    if (tester) {
      tester.form.addEventListener("submit", (event) => {
        if (event.submitter !== tester) return;
        // Disable after this tick: a disabled submitter's value wouldn't be sent.
        setTimeout(() => { tester.disabled = true; tester.textContent = tr("Testing…"); });
      });
    }

    // Close an open icon popover on outside click or Escape.
    document.addEventListener("click", (event) => {
      for (const pick of document.querySelectorAll(".iconpick[open]")) {
        if (!pick.contains(event.target)) pick.open = false;
      }
    });
    document.addEventListener("keydown", (event) => {
      if (event.key !== "Escape") return;
      for (const pick of document.querySelectorAll(".iconpick[open]")) {
        pick.open = false;
        pick.querySelector("summary").focus();
      }
    });
  });

  // hue mirrors the server's: FNV-1a of the name's UTF-8 bytes, modulo 8.
  const hue = (name) => {
    let sum = 0x811c9dc5;
    for (const byte of new TextEncoder().encode(name)) sum = Math.imul(sum ^ byte, 0x01000193) >>> 0;
    return sum % 8;
  };

  // sessionWarning counts down the last two minutes before the server signs out an idle
  // session (data-idle seconds after the last request), with a button that keeps it alive.
  // Typing in a form keeps it alive too. If it ends anyway, saving shows the login page and
  // then the form again, unsaved.
  function sessionWarning() {
    const idle = Number(document.body.dataset.idle) * 1000;
    const warn = document.querySelector(".session-warn");
    if (!idle || !warn) return;
    const left = warn.querySelector(".left");
    const stay = warn.querySelector("button");
    const warnFor = 2 * 60 * 1000;
    let deadline = Date.now() + idle;
    let pinged = Date.now();

    const ping = async () => {
      pinged = Date.now();
      try {
        const resp = await fetch("/session", { cache: "no-store" });
        deadline = resp.ok ? pinged + idle : 0;
      } catch {
        // Offline: keep the countdown; the next ping tells.
      }
      tick();
    };
    const tick = () => {
      const ms = deadline - Date.now();
      warn.hidden = ms > warnFor;
      stay.hidden = ms <= 0;
      if (ms <= 0) {
        left.textContent = tr("Your session has ended. Saving will ask you to sign in, and then shows your changes again.");
        return;
      }
      const secs = Math.ceil(ms / 1000);
      left.textContent = tr("Your session ends in {time} unless you stay signed in.").replace("{time}", `${Math.floor(secs / 60)}:${String(secs % 60).padStart(2, "0")}`);
    };

    stay.addEventListener("click", ping);
    document.addEventListener("input", () => {
      if (deadline > 0 && Date.now() - pinged > 60 * 1000) ping();
    });
    setInterval(tick, 1000);
    tick();
  }

  // Refresh the discovery list in place so any edits to the device form are preserved.
  function networkDiscovery(section) {
    const button = section.querySelector(".refresh");
    const status = section.querySelector(".scan-status");
    const list = section.querySelector(".nearby-list");

    const scan = async () => {
      button.disabled = true;
      button.classList.add("busy");
      status.textContent = tr("Scanning your network…");
      list.setAttribute("aria-busy", "true");
      try {
        const resp = await fetch("/discovered", { cache: "no-store" });
        if (resp.redirected) {
          status.textContent = tr("Sign in again to scan your network.");
        } else if (!resp.ok) {
          status.textContent = tr("Couldn't refresh the device list. Try again.");
        } else {
          const html = await resp.text();
          const expanded = list.querySelector(".disconnected[open]");
          list.innerHTML = html;
          if (expanded) list.querySelector(".disconnected")?.setAttribute("open", "");
          status.textContent = tr("Device list updated.");
        }
      } catch {
        status.textContent = tr("Couldn't refresh the device list. Try again.");
      } finally {
        list.removeAttribute("aria-busy");
        button.classList.remove("busy");
        button.disabled = false;
      }
    };

    button.addEventListener("click", scan);
    button.hidden = false;
    scan();
  }

  // deviceForm wires one add/edit form: the icon picker, the web app rows and Cancel.
  function deviceForm(form) {
    const pick = form.querySelector(".iconpick");
    const current = pick.querySelector(".current");
    const file = pick.querySelector("input[name=icon_file]");
    const name = form.querySelector("input[name=name]");
    if (name.id === "device-name" && location.hash === "#device-name") name.focus({ preventScroll: true });
    const rows = form.querySelector(".app-rows");
    const saved = { current: current.innerHTML, rows: rows.innerHTML };
    const close = () => {
      pick.open = false;
      pick.querySelector("summary").focus();
    };

    // The square shows the checked tile, or the chosen upload (as a data: URL; the CSP blocks blob:).
    const show = () => {
      if (file.files[0]) {
        const reader = new FileReader();
        reader.onload = () => current.replaceChildren(Object.assign(document.createElement("img"), { className: "face", src: reader.result, alt: "" }));
        reader.readAsDataURL(file.files[0]);
        return;
      }
      const checked = pick.querySelector("input[type=radio]:checked");
      if (checked) current.replaceChildren(checked.nextElementSibling.cloneNode(true));
    };
    pick.addEventListener("change", (event) => {
      if (event.target === file) {
        if (!file.files[0]) return;
        for (const radio of pick.querySelectorAll("input[type=radio]")) radio.checked = false;
        close();
      } else {
        file.value = "";
      }
      show();
    });
    // Arrow keys move through the radios and preview; a click, Space or Enter picks and closes.
    pick.addEventListener("click", (event) => {
      if (event.detail > 0 && event.target.matches(".choice input")) close();
    });
    pick.addEventListener("keydown", (event) => {
      if (event.key === "Enter" && event.target.matches(".choice input")) {
        event.preventDefault(); // Enter on a radio would submit the form
        close();
      }
    });
    pick.addEventListener("keyup", (event) => {
      if (event.key === " " && event.target.matches(".choice input")) close();
    });

    // The automatic tile follows the name as it's typed: its initial, or a generic device while empty.
    const placeholder = () => {
      const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
      svg.setAttribute("class", "i");
      const use = document.createElementNS("http://www.w3.org/2000/svg", "use");
      use.setAttribute("href", "/static/icons.svg#desktop");
      svg.append(use);
      return [svg, Object.assign(document.createElement("span"), { className: "cap", textContent: tr("Choose icon") })];
    };
    name.addEventListener("input", () => {
      const value = name.value.trim().toLowerCase();
      for (const face of form.querySelectorAll(".face.auto")) {
        face.className = value ? `face auto hue-${hue(value)}` : "face auto placeholder";
        if (value) face.textContent = [...value][0].toUpperCase();
        else face.replaceChildren(...placeholder());
      }
    });

    // Service rows: Remove drops a row, Add service appends a blank one.
    const blank = rows.lastElementChild.cloneNode(true);
    const addBtn = form.querySelector(".add-app");
    // With JS, Add service replaces the trailing blank row the server sends for no-JS use.
    const unhide = () => {
      if (rows.children.length > 1) rows.lastElementChild.remove();
      for (const btn of rows.querySelectorAll(".remove")) btn.hidden = false;
    };
    unhide();
    addBtn.hidden = false;
    addBtn.addEventListener("click", () => {
      const row = blank.cloneNode(true);
      rows.append(row);
      row.querySelector(".remove").hidden = false;
      row.querySelector("input").focus();
    });
    rows.addEventListener("click", (event) => {
      const btn = event.target.closest(".remove");
      if (!btn) return;
      btn.closest(".app-row").remove();
      addBtn.focus();
    });

    // Cancel discards the changes and collapses the card, without reloading. On the add page,
    // which has no card, it's a plain link back to the devices.
    form.querySelector(".cancel").addEventListener("click", (event) => {
      if (!form.closest("details")) return;
      event.preventDefault();
      form.reset();
      name.dispatchEvent(new Event("input"));
      current.innerHTML = saved.current;
      rows.innerHTML = saved.rows;
      unhide();
      for (const open of form.querySelectorAll("details[open]")) open.open = false;
      const card = form.closest("details");
      card.open = false;
      card.querySelector("summary").focus();
    });
  }
})();
