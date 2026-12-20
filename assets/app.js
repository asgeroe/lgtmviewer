(function () {
  "use strict";

  var root = document.documentElement;

  // ---------------------------------------------------------------- sidebar

  var toggle = document.getElementById("sidebar-toggle");
  if (toggle) {
    toggle.addEventListener("click", function () {
      var collapsed = root.classList.toggle("sb-collapsed");
      try {
        localStorage.setItem("rsrv.sidebar", collapsed ? "0" : "1");
      } catch (e) {}
    });
  }

  // The set of hand-expanded directories lives in a cookie so the server can
  // render the tree already open on the next navigation, rather than the page
  // arriving collapsed and unfolding a moment later.
  function readOpen() {
    var m = document.cookie.match(/(?:^|;\s*)rsrv_open=([^;]*)/);
    if (!m) return [];
    try {
      return decodeURIComponent(m[1]).split(",").filter(Boolean);
    } catch (e) {
      return [];
    }
  }

  function writeOpen(list) {
    // Cap the cookie: it rides along on every request, images included.
    var v = encodeURIComponent(list.slice(-60).join(","));
    document.cookie = "rsrv_open=" + v + ";path=/;max-age=2592000;samesite=lax";
  }

  function setOpen(dir, on) {
    var list = readOpen().filter(function (p) {
      return p !== dir;
    });
    if (on) list.push(dir);
    writeOpen(list);
  }

  var sidebar = document.getElementById("sidebar");
  if (sidebar) {
    try {
      var y = sessionStorage.getItem("rsrv.sbscroll");
      if (y) sidebar.scrollTop = parseInt(y, 10) || 0;
    } catch (e) {}
    window.addEventListener("pagehide", function () {
      try {
        sessionStorage.setItem("rsrv.sbscroll", String(sidebar.scrollTop));
      } catch (e) {}
    });

    // Bring the current file into view without disturbing the main document's
    // scroll position, which scrollIntoView would also move.
    var currentNode = sidebar.querySelector("li.current > .node");
    if (currentNode) {
      var top = currentNode.offsetTop;
      var visible = top >= sidebar.scrollTop &&
        top <= sidebar.scrollTop + sidebar.clientHeight - 24;
      if (!visible) {
        sidebar.scrollTop = Math.max(0, top - sidebar.clientHeight / 2);
      }
    }

    sidebar.addEventListener("click", function (ev) {
      var twisty = ev.target.closest(".twisty");
      if (!twisty || twisty.classList.contains("gap")) return;
      ev.preventDefault();

      var li = twisty.closest("li.dir");
      if (!li) return;
      var open = li.classList.toggle("open");
      twisty.setAttribute("aria-expanded", open ? "true" : "false");
      setOpen(li.dataset.path, open);

      var kids = li.querySelector(":scope > .kids");
      if (!open || !kids || kids.firstElementChild || kids.dataset.loading) return;

      kids.dataset.loading = "1";
      kids.innerHTML = '<div class="tnote">loading…</div>';
      fetch(
        sidebar.dataset.review + "/__rsrv/tree?path=" + encodeURIComponent(li.dataset.path) +
          "&current=" + encodeURIComponent(decodeURIComponent(location.pathname.slice(sidebar.dataset.review.length)))
      )
        .then(function (r) {
          if (!r.ok) throw new Error(r.status);
          return r.text();
        })
        .then(function (html) {
          kids.innerHTML = html;
          delete kids.dataset.loading;
        })
        .catch(function () {
          kids.innerHTML = '<div class="tnote">could not load</div>';
          delete kids.dataset.loading;
        });
    });
  }

  // ------------------------------------------------------------- appearance

  var themeBtn = document.getElementById("theme-btn");
  var themePanel = document.getElementById("theme-panel");

  if (themeBtn && themePanel) {
    var prefs = {
      mode: themePanel.dataset.mode || "system",
      light: themePanel.dataset.light,
      dark: themePanel.dataset.dark
    };

    // Switching themes only swaps the stylesheet: chroma's class-based output
    // is identical for every style, so nothing has to be re-rendered and no
    // reload is needed.
    function apply() {
      if (prefs.mode === "system") root.removeAttribute("data-theme");
      else root.setAttribute("data-theme", prefs.mode);

      var link = document.getElementById("syntax-css");
      if (link) {
        var href =
          "/__rsrv/syntax.css?d=" + encodeURIComponent(prefs.dark) +
          "&l=" + encodeURIComponent(prefs.light);
        if (link.getAttribute("href") !== href) link.setAttribute("href", href);
      }
      document.cookie =
        "rsrv_theme=" +
        encodeURIComponent(prefs.mode + "|" + prefs.light + "|" + prefs.dark) +
        ";path=/;max-age=31536000;samesite=lax";
    }

    function optionsFor(list, mode, selected) {
      var group = document.createElement("optgroup");
      group.label = mode === "dark" ? "for dark backgrounds" : "for light backgrounds";
      list
        .filter(function (t) {
          return t.mode === mode;
        })
        .forEach(function (t) {
          var o = document.createElement("option");
          o.value = t.name;
          o.textContent = t.name;
          if (t.name === selected) o.selected = true;
          group.appendChild(o);
        });
      return group;
    }

    function buildPanel(list) {
      themePanel.textContent = "";

      var modeRow = document.createElement("div");
      modeRow.className = "trow";
      modeRow.innerHTML =
        '<span class="tlabel">mode</span>' +
        '<span class="seg">' +
        '<button type="button" data-mode="system">auto</button>' +
        '<button type="button" data-mode="light">light</button>' +
        '<button type="button" data-mode="dark">dark</button>' +
        "</span>";
      themePanel.appendChild(modeRow);

      function markMode() {
        modeRow.querySelectorAll("button[data-mode]").forEach(function (b) {
          b.setAttribute("aria-pressed", b.dataset.mode === prefs.mode ? "true" : "false");
        });
      }
      markMode();
      modeRow.addEventListener("click", function (e) {
        var b = e.target.closest("button[data-mode]");
        if (!b) return;
        prefs.mode = b.dataset.mode;
        markMode();
        apply();
      });

      [["light", "light"], ["dark", "dark"]].forEach(function (pair) {
        var key = pair[0];
        var row = document.createElement("div");
        row.className = "trow";
        var label = document.createElement("span");
        label.className = "tlabel";
        label.textContent = key;
        var sel = document.createElement("select");
        // Both lists offer every style: pairing a light style with dark mode is
        // unusual but not worth forbidding.
        sel.appendChild(optionsFor(list, pair[1], prefs[key]));
        sel.appendChild(optionsFor(list, pair[1] === "dark" ? "light" : "dark", prefs[key]));
        sel.addEventListener("change", function () {
          prefs[key] = sel.value;
          apply();
        });
        row.appendChild(label);
        row.appendChild(sel);
        themePanel.appendChild(row);
      });
    }

    var loaded = false;
    function openPanel() {
      themePanel.hidden = false;
      themeBtn.setAttribute("aria-expanded", "true");
      if (loaded) return;
      loaded = true;
      themePanel.textContent = "loading…";
      fetch("/__rsrv/themes")
        .then(function (r) {
          if (!r.ok) throw new Error(r.status);
          return r.json();
        })
        .then(buildPanel)
        .catch(function () {
          themePanel.textContent = "could not load themes";
          loaded = false;
        });
    }

    function closePanel() {
      themePanel.hidden = true;
      themeBtn.setAttribute("aria-expanded", "false");
    }

    themeBtn.addEventListener("click", function (e) {
      e.stopPropagation();
      if (themePanel.hidden) openPanel();
      else closePanel();
    });
    themePanel.addEventListener("click", function (e) {
      e.stopPropagation();
    });
    document.addEventListener("click", function () {
      if (!themePanel.hidden) closePanel();
    });
    document.addEventListener("keydown", function (e) {
      if (e.key === "Escape" && !themePanel.hidden) closePanel();
    });
  }

  // ---------------------------------------------------------------- refresh

  // Each page carries a fingerprint of what it shows and polls for the current
  // one. A poll costs the server a stat and a git status (cached for a second)
  // and only runs while the tab is visible. On a mismatch the page reloads if
  // auto is on; otherwise the reload button lights up and polling stops, since
  // there is nothing more to learn.
  var refresh = document.getElementById("refresh");
  if (refresh) {
    var reloadBtn = refresh.querySelector('[data-act="reload"]');
    var autoBtn = refresh.querySelector('[data-act="auto"]');
    var every = parseInt(refresh.dataset.every, 10) || 0;
    var delay = every;
    var stale = false;
    var inflight = false;
    var timer = null;

    reloadBtn.addEventListener("click", function () {
      location.reload();
    });

    function autoOn() {
      return root.classList.contains("live-on");
    }

    // Reloading while text is selected or the theme picker is open would pull
    // the page out from under the reader, so wait for them to finish.
    function busy() {
      var sel = window.getSelection();
      return (sel && !sel.isCollapsed) || (themePanel && !themePanel.hidden);
    }

    function reloadWhenIdle() {
      if (!autoOn()) return;
      if (busy()) setTimeout(reloadWhenIdle, 1000);
      else location.reload();
    }

    function schedule() {
      clearTimeout(timer);
      timer = stale || document.hidden ? null : setTimeout(poll, delay);
    }

    function poll() {
      timer = null;
      if (stale || inflight || document.hidden) return;
      inflight = true;
      fetch("/__rsrv/stamp?path=" + encodeURIComponent(refresh.dataset.path), { cache: "no-store" })
        .then(function (r) {
          if (!r.ok) throw new Error(r.status);
          return r.text();
        })
        .then(function (s) {
          delay = every;
          if (s === refresh.dataset.stamp) return;
          stale = true;
          refresh.classList.add("stale");
          reloadBtn.title = "Files changed on disk — reload";
          reloadWhenIdle();
        })
        .catch(function () {
          // The server is down or restarting: back off rather than hammer it.
          delay = Math.min(delay * 2, 30000);
        })
        .then(function () {
          inflight = false;
          schedule();
        });
    }

    if (autoBtn) {
      autoBtn.setAttribute("aria-pressed", autoOn() ? "true" : "false");
      autoBtn.addEventListener("click", function () {
        var on = root.classList.toggle("live-on");
        autoBtn.setAttribute("aria-pressed", on ? "true" : "false");
        try {
          localStorage.setItem("rsrv.auto", on ? "1" : "0");
        } catch (e) {}
        if (on && stale) reloadWhenIdle();
      });
    }

    if (every > 0) {
      // Catch up the moment the tab is shown again, then resume the cadence.
      document.addEventListener("visibilitychange", function () {
        if (document.hidden) {
          clearTimeout(timer);
          timer = null;
        } else {
          poll();
        }
      });
      schedule();
    }
  }

  // ---------------------------------------------------------------- minimap

  var table = document.querySelector("table.diff");
  if (!table) return;

  var strip = document.createElement("div");
  strip.className = "minimap";
  strip.innerHTML = '<div class="mm-track"></div><div class="mm-view"></div>';
  document.body.appendChild(strip);
  document.body.classList.add("has-minimap");

  var track = strip.querySelector(".mm-track");
  var viewport = strip.querySelector(".mm-view");
  var blocks = [];
  var active = -1;

  var nav = document.createElement("span");
  nav.className = "chgnav";
  nav.innerHTML =
    '<button type="button" class="iconbtn" data-step="-1" title="Previous change (p)">&#8593;</button>' +
    '<span class="chgcount"></span>' +
    '<button type="button" class="iconbtn" data-step="1" title="Next change (n)">&#8595;</button>';
  var tools = document.querySelector(".tools");
  if (tools) tools.insertBefore(nav, tools.firstChild);
  var counter = nav.querySelector(".chgcount");

  // Group consecutive changed rows into blocks, measured in document
  // coordinates so that soft-wrapped lines are represented at their true
  // height rather than as a uniform per-row slice.
  function collect() {
    var rows = table.querySelectorAll("tr.mod, tr.add, tr.del");
    var out = [];
    var cur = null;
    for (var i = 0; i < rows.length; i++) {
      var tr = rows[i];
      var kind = tr.classList.contains("add")
        ? "add"
        : tr.classList.contains("del")
        ? "del"
        : "mod";
      var top = tr.getBoundingClientRect().top + window.scrollY;
      var bottom = top + tr.offsetHeight;
      if (cur && tr.rowIndex === cur.lastRow + 1) {
        cur.bottom = bottom;
        cur.lastRow = tr.rowIndex;
        if (cur.kind !== kind) cur.kind = "mod";
      } else {
        cur = { top: top, bottom: bottom, kind: kind, lastRow: tr.rowIndex };
        out.push(cur);
      }
    }
    return out;
  }

  function docHeight() {
    return Math.max(document.documentElement.scrollHeight, window.innerHeight);
  }

  function draw() {
    blocks = collect();
    var h = strip.clientHeight;
    var dh = docHeight();
    var frag = document.createDocumentFragment();
    blocks.forEach(function (b) {
      var el = document.createElement("div");
      el.className = "mm-mark " + b.kind;
      el.style.top = (b.top / dh) * h + "px";
      el.style.height = Math.max(2, ((b.bottom - b.top) / dh) * h) + "px";
      frag.appendChild(el);
    });
    track.replaceChildren(frag);
    update();
  }

  function update() {
    var h = strip.clientHeight;
    var dh = docHeight();
    viewport.style.top = (window.scrollY / dh) * h + "px";
    viewport.style.height = Math.max(10, (window.innerHeight / dh) * h) + "px";

    // The "current" change is the last one at or above the reading line.
    var mark = window.scrollY + window.innerHeight * 0.3;
    var idx = -1;
    for (var i = 0; i < blocks.length; i++) {
      if (blocks[i].top <= mark) idx = i;
      else break;
    }
    if (idx !== active) {
      active = idx;
      var marks = track.children;
      for (var j = 0; j < marks.length; j++) {
        marks[j].classList.toggle("on", j === active);
      }
    }
    counter.textContent = blocks.length
      ? (active + 1) + " / " + blocks.length
      : "no changes";
  }

  function jump(step) {
    if (!blocks.length) return;
    var i = active + step;
    if (i < 0) i = 0;
    if (i >= blocks.length) i = blocks.length - 1;
    window.scrollTo({ top: Math.max(0, blocks[i].top - window.innerHeight * 0.28) });
  }

  function scrollFromStrip(clientY) {
    var box = strip.getBoundingClientRect();
    var frac = (clientY - box.top) / box.height;
    frac = Math.min(1, Math.max(0, frac));
    window.scrollTo({ top: frac * docHeight() - window.innerHeight / 2 });
  }

  var dragging = false;
  strip.addEventListener("mousedown", function (e) {
    dragging = true;
    scrollFromStrip(e.clientY);
    e.preventDefault();
  });
  window.addEventListener("mousemove", function (e) {
    if (dragging) scrollFromStrip(e.clientY);
  });
  window.addEventListener("mouseup", function () {
    dragging = false;
  });

  nav.addEventListener("click", function (e) {
    var b = e.target.closest("button[data-step]");
    if (b) jump(parseInt(b.dataset.step, 10));
  });

  document.addEventListener("keydown", function (e) {
    if (e.metaKey || e.ctrlKey || e.altKey) return;
    var t = e.target;
    if (t && (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName))) return;
    if (e.key === "n" || e.key === "j") jump(1);
    else if (e.key === "p" || e.key === "k") jump(-1);
    else return;
    e.preventDefault();
  });

  var ticking = false;
  window.addEventListener(
    "scroll",
    function () {
      if (ticking) return;
      ticking = true;
      requestAnimationFrame(function () {
        update();
        ticking = false;
      });
    },
    { passive: true }
  );

  var resizeTimer;
  window.addEventListener("resize", function () {
    clearTimeout(resizeTimer);
    resizeTimer = setTimeout(draw, 150);
  });

  draw();
  if (document.fonts && document.fonts.ready) {
    document.fonts.ready.then(draw);
  }
})();
