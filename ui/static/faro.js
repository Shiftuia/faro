(function () {
  "use strict";

  var live = document.getElementById("live");
  var stale = document.getElementById("stale");
  var signedOut = document.getElementById("signed-out");
  if (!live) return;

  function storageKey(tableID) { return location.pathname + "::" + tableID; }

  function readStored(key) {
    try { return sessionStorage.getItem(key); } catch (e) { return null; }
  }

  function writeStored(key, value) {
    try { sessionStorage.setItem(key, value); } catch (e) { /* lose the sort, not the refresh */ }
  }

  function clearStored(key) {
    try { sessionStorage.removeItem(key); } catch (e) { /* lose the sort, not the refresh */ }
  }

  function cellValue(row, col, type) {
    var cells = row.children;
    if (col >= cells.length) return "";
    var cell = cells[col];
    var v = cell.getAttribute("data-v");
    // A present data-v is the value, empty meaning none: it sorts last even
    // when the cell shows a "—". Without one a text cell sorts by its text.
    if (v !== null) return v;
    return type === "num" ? "" : cell.textContent;
  }

  // compareValues puts an empty value last whichever way the column sorts,
  // so a row with nothing to sort on never jumps to the top on a descending
  // click.
  function compareValues(av, bv, type, desc) {
    var aEmpty = av === "" || av === null;
    var bEmpty = bv === "" || bv === null;
    if (aEmpty || bEmpty) {
      if (aEmpty && bEmpty) return 0;
      return aEmpty ? 1 : -1;
    }
    var cmp;
    if (type === "num") {
      cmp = parseFloat(av) - parseFloat(bv);
    } else {
      cmp = av < bv ? -1 : (av > bv ? 1 : 0);
    }
    return desc ? -cmp : cmp;
  }

  function headerOf(table, dataKey) {
    var thead = table.querySelector("thead");
    var heads = thead ? thead.querySelectorAll("th[data-key]") : [];
    for (var i = 0; i < heads.length; i++) {
      if (heads[i].getAttribute("data-key") === dataKey) return { th: heads[i], index: i };
    }
    return null;
  }

  function sortTable(table, dataKey, desc) {
    var head = headerOf(table, dataKey);
    var tbody = table.querySelector("tbody");
    if (!head || !tbody) return;
    var type = head.th.getAttribute("data-type");
    var rows = Array.prototype.slice.call(tbody.querySelectorAll("tr"));
    rows.sort(function (a, b) {
      return compareValues(cellValue(a, head.index, type), cellValue(b, head.index, type), type, desc);
    });
    for (var j = 0; j < rows.length; j++) tbody.appendChild(rows[j]);
  }

  // restoreOrder undoes every sort: the rows go back to the index this
  // page's own server render gave them, stamped once per swap.
  function restoreOrder(table) {
    var tbody = table.querySelector("tbody");
    if (!tbody) return;
    var rows = Array.prototype.slice.call(tbody.querySelectorAll("tr"));
    rows.sort(function (a, b) {
      return (parseInt(a.getAttribute("data-row"), 10) || 0) - (parseInt(b.getAttribute("data-row"), 10) || 0);
    });
    for (var i = 0; i < rows.length; i++) tbody.appendChild(rows[i]);
  }

  function markServerOrder(table) {
    var tbody = table.querySelector("tbody");
    if (!tbody) return;
    var rows = tbody.querySelectorAll("tr");
    for (var i = 0; i < rows.length; i++) rows[i].setAttribute("data-row", String(i));
  }

  function setAriaSort(table, activeKey, dir) {
    var thead = table.querySelector("thead");
    var heads = thead ? thead.querySelectorAll("th[data-key]") : [];
    for (var i = 0; i < heads.length; i++) {
      var key = heads[i].getAttribute("data-key");
      heads[i].setAttribute("aria-sort", key === activeKey ? dir : "none");
    }
  }

  // tables is every sortable table of the live region, by id.
  function tables() {
    return Array.prototype.slice.call(live.querySelectorAll("table[id]"));
  }

  function prepareTables() {
    var list = tables();
    for (var i = 0; i < list.length; i++) markServerOrder(list[i]);
  }

  // applyStored re-applies a table's one remembered sort, ascending or
  // descending; with none remembered the fresh server order already stands.
  function applyStored(table) {
    var saved = readStored(storageKey(table.id));
    if (!saved) {
      setAriaSort(table, null, "none");
      return;
    }
    var parts = saved.split(":");
    sortTable(table, parts[0], parts[1] === "desc");
    setAriaSort(table, parts[0], parts[1] === "desc" ? "descending" : "ascending");
  }

  function applyStoredSorts() {
    var list = tables();
    for (var i = 0; i < list.length; i++) applyStored(list[i]);
  }

  // cycleSort is the three states a header click or keypress steps through:
  // ascending, descending, then back to the server's own order.
  function cycleSort(table, key) {
    var k = storageKey(table.id);
    var saved = readStored(k);
    var dir = "asc";
    if (saved) {
      var parts = saved.split(":");
      if (parts[0] === key) {
        if (parts[1] === "asc") dir = "desc";
        else if (parts[1] === "desc") dir = "none";
      }
    }
    if (dir === "none") {
      clearStored(k);
      restoreOrder(table);
      setAriaSort(table, null, "none");
      return;
    }
    writeStored(k, key + ":" + dir);
    sortTable(table, key, dir === "desc");
    setAriaSort(table, key, dir === "desc" ? "descending" : "ascending");
  }

  function onHeaderActivate(ev) {
    var th = ev.currentTarget;
    var table = th.closest("table");
    var key = th.getAttribute("data-key");
    if (!table || !table.id || !key) return;
    ev.preventDefault();
    cycleSort(table, key);
  }

  function onHeaderKey(ev) {
    if (ev.key === "Enter" || ev.key === " " || ev.key === "Spacebar") onHeaderActivate(ev);
  }

  function wireHeaders() {
    var heads = live.querySelectorAll("table[id] thead th[data-key]");
    for (var i = 0; i < heads.length; i++) {
      heads[i].addEventListener("click", onHeaderActivate);
      heads[i].addEventListener("keydown", onHeaderKey);
    }
  }

  function swap(html) {
    var doc = new DOMParser().parseFromString("<body>" + html + "</body>", "text/html");
    var next = doc.getElementById("live");
    if (!next) return false;
    // A section the reader opened stays open across the refresh.
    var opened = live.querySelectorAll("details[id][open]");
    for (var i = 0; i < opened.length; i++) {
      var again = next.querySelector("details[id=\"" + opened[i].id + "\"]");
      if (again) again.open = true;
    }
    live.replaceWith(next);
    live = next;
    return true;
  }

  var months = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

  function pad2(n) { return (n < 10 ? "0" : "") + n; }

  // localizeTimes rewrites each <time data-local> in the browser's own zone, with the layout rule of the server's
  // clockOf: the hour and minute, the date too when it is not today, the year too when it is not this year. The
  // server text, in its host's zone, stays without JavaScript.
  function localizeTimes(root) {
    var now = new Date();
    var list = root.querySelectorAll("time[data-local][datetime]");
    for (var i = 0; i < list.length; i++) {
      var at = new Date(list[i].getAttribute("datetime"));
      if (isNaN(at.getTime())) continue;
      var text = pad2(at.getHours()) + ":" + pad2(at.getMinutes());
      if (at.getFullYear() !== now.getFullYear()) {
        text = months[at.getMonth()] + " " + at.getDate() + " " + at.getFullYear() + " " + text;
      } else if (at.getMonth() !== now.getMonth() || at.getDate() !== now.getDate()) {
        text = months[at.getMonth()] + " " + at.getDate() + " " + text;
      }
      list[i].textContent = text;
    }
  }

  function hideBanners() {
    if (stale) stale.hidden = true;
    if (signedOut) signedOut.hidden = true;
  }

  function showStale() { if (stale) stale.hidden = false; }

  function showSignedOut() { if (signedOut) signedOut.hidden = false; }

  function refresh() {
    // A page of declarations changes only at a restart, and a refresh would fold its open details.
    if (live.getAttribute("data-refresh") === "off") return;
    var src = live.getAttribute("data-src");
    var url = new URL(src, location.href);
    // A fetch that hangs (a phone waking up) must end in the stale banner, not keep the old page looking current.
    var ctl = new AbortController();
    var timer = setTimeout(function () { ctl.abort(); }, 8000);
    fetch(url.href, { method: "GET", credentials: "same-origin", redirect: "manual", signal: ctl.signal })
      .then(function (resp) {
        if (resp.type === "opaqueredirect" || resp.status === 401 || resp.status === 403) {
          showSignedOut();
          return null;
        }
        if (!resp.ok) throw new Error("status " + resp.status);
        return resp.text();
      })
      .then(function (text) {
        if (text === null) return;
        if (!swap(text)) throw new Error("no live region in the refresh");
        wireHeaders();
        prepareTables();
        applyStoredSorts();
        localizeTimes(live);
        hideBanners();
      })
      .catch(function () {
        showStale();
      })
      .then(function () { clearTimeout(timer); });
  }

  // The refresh timer and the tab-visibility handler are installed before
  // the first sort is ever applied, so a slow first paint never races them.
  document.addEventListener("visibilitychange", function () {
    if (document.visibilityState === "visible") refresh();
  });
  setInterval(function () {
    if (document.visibilityState === "visible") refresh();
  }, 10000);

  wireHeaders();
  prepareTables();
  applyStoredSorts();
  localizeTimes(live);
})();
