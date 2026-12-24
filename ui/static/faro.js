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

  function bodyRows(table) { return Array.prototype.slice.call(table.querySelectorAll("tbody tr")); }

  // restoreOrder undoes every sort: the rows go back to the order the server rendered them, by the index on each.
  function restoreOrder(table) {
    var tbody = table.querySelector("tbody");
    if (!tbody) return;
    bodyRows(table).sort(function (a, b) {
      return (parseInt(a.getAttribute("data-row"), 10) || 0) - (parseInt(b.getAttribute("data-row"), 10) || 0);
    }).forEach(function (row) { tbody.appendChild(row); });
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

  // applySort applies one sort, "key:asc" or "key:desc"; with none the order the rows are in already stands.
  function applySort(table, sort) {
    var parts = sort ? sort.split(":") : [null];
    var desc = parts[1] === "desc";
    if (sort) sortTable(table, parts[0], desc);
    setAriaSort(table, parts[0], desc ? "descending" : "ascending");
    if (table.sortControl) table.sortControl.value = sort || "";
  }

  // chooseSort remembers and applies the reader's sort; "" goes back to the server's own order.
  function chooseSort(table, sort) {
    var k = storageKey(table.id);
    if (sort) {
      writeStored(k, sort);
    } else {
      clearStored(k);
      restoreOrder(table);
    }
    applySort(table, sort);
  }

  // cycleSort is the three states a header click or keypress steps through:
  // ascending, descending, then back to the server's own order.
  function cycleSort(table, key) {
    var saved = readStored(storageKey(table.id));
    chooseSort(table, saved === key + ":asc" ? key + ":desc" : saved === key + ":desc" ? "" : key + ":asc");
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

  // A table whose headers carry data-filter gets a control per such column above it: "text" matches a part of the
  // cell, "select" the whole value, "labels" one of the cell's space-separated values. The choice is held here too,
  // so storage that refuses loses it only with the page.
  var filters = {};

  function filtersKey(tableID) { return storageKey(tableID) + "::filters"; }

  function filtersOf(tableID) {
    if (!filters[tableID]) {
      var saved = null;
      try { saved = JSON.parse(readStored(filtersKey(tableID))); } catch (e) { /* an unreadable choice is none */ }
      filters[tableID] = saved || {};
    }
    return filters[tableID];
  }

  function filterHeads(table) { return Array.prototype.slice.call(table.querySelectorAll("thead th[data-filter]")); }

  // filterValue is what a cell filters on: data-filter-v where its text says more than the value, else what it
  // sorts on.
  function filterValue(cell) {
    var v = cell.getAttribute("data-filter-v");
    if (v === null) v = cell.getAttribute("data-v");
    return v === null ? cell.textContent.trim() : v;
  }

  function valuesOf(kind, cell) {
    var v = filterValue(cell);
    if (kind === "labels") return v.split(" ").filter(Boolean);
    return v ? [v] : [];
  }

  function matches(kind, cell, wanted) {
    if (kind === "text") return filterValue(cell).toLowerCase().indexOf(wanted.toLowerCase()) >= 0;
    return valuesOf(kind, cell).indexOf(wanted) >= 0;
  }

  function applyFilters(table) {
    var heads = filterHeads(table);
    if (!heads.length) return;
    var chosen = filtersOf(table.id);
    bodyRows(table).forEach(function (row) {
      row.hidden = !heads.every(function (th) {
        var wanted = chosen[th.getAttribute("data-key")];
        return !wanted || matches(th.getAttribute("data-filter"), row.children[th.cellIndex], wanted);
      });
    });
  }

  // fillFilters offers each select the values the loaded rows hold, and the chosen one even when no row has it left,
  // so a filter never hides rows while reading "all".
  function fillFilters(table) {
    var chosen = filtersOf(table.id);
    filterHeads(table).forEach(function (th) {
      var key = th.getAttribute("data-key");
      var control = table.filterBar.querySelector("[data-column=\"" + key + "\"]");
      var current = chosen[key] || "";
      if (control.tagName === "SELECT") {
        var values = current ? [current] : [];
        bodyRows(table).forEach(function (row) {
          valuesOf(th.getAttribute("data-filter"), row.children[th.cellIndex]).forEach(function (v) {
            if (values.indexOf(v) < 0) values.push(v);
          });
        });
        control.textContent = "";
        control.add(new Option("all", ""));
        values.sort().forEach(function (v) { control.add(new Option(v, v)); });
      }
      control.value = current;
    });
  }

  function addFilter(table, th) {
    var text = th.getAttribute("data-filter") === "text";
    var key = th.getAttribute("data-key");
    var label = document.createElement("label");
    var control = document.createElement(text ? "input" : "select");
    if (text) control.type = "search";
    control.setAttribute("data-column", key);
    control.addEventListener(text ? "input" : "change", function () {
      var chosen = filtersOf(table.id);
      chosen[key] = control.value;
      writeStored(filtersKey(table.id), JSON.stringify(chosen));
      applyFilters(table);
    });
    label.append(th.textContent + " ", control);
    table.filterBar.appendChild(label);
  }

  // The phone hides the header row, so the filter bar offers every column's sort too; wider screens hide this one.
  function addSortControl(table) {
    var label = document.createElement("label");
    label.className = "sortby";
    var control = document.createElement("select");
    control.setAttribute("data-column", "sort-by");
    control.add(new Option("default", ""));
    Array.prototype.forEach.call(table.querySelectorAll("thead th[data-key]"), function (th) {
      var key = th.getAttribute("data-key");
      control.add(new Option(th.textContent + " \u2191", key + ":asc"));
      control.add(new Option(th.textContent + " \u2193", key + ":desc"));
    });
    control.addEventListener("change", function () { chooseSort(table, control.value); });
    label.append("sort ", control);
    table.filterBar.appendChild(label);
    table.sortControl = control;
  }

  function buildFilters(table) {
    var heads = filterHeads(table);
    if (!heads.length) return;
    table.filterBar = document.createElement("div");
    table.filterBar.className = "filters";
    heads.forEach(function (th) { addFilter(table, th); });
    addSortControl(table);
    table.parentNode.insertBefore(table.filterBar, table);
  }

  // A table with data-more-src reads older rows from it, below the seq in data-next-before-seq while there are any.
  function setCursor(table, cursor) {
    if (cursor) table.setAttribute("data-next-before-seq", cursor);
    else table.removeAttribute("data-next-before-seq");
  }

  function buildMore(table) {
    if (!table.getAttribute("data-more-src")) return;
    var button = document.createElement("button");
    button.type = "button";
    button.className = "more";
    button.textContent = "show more";
    button.addEventListener("click", function () { loadMore(table); });
    table.parentNode.insertBefore(button, table.nextSibling);
    table.moreButton = button;
  }

  // present brings a table's controls and rows up to date with the rows it holds.
  function present(table) {
    if (table.filterBar) fillFilters(table);
    applySort(table, readStored(storageKey(table.id)));
    applyFilters(table);
    if (table.moreButton) table.moreButton.hidden = !table.getAttribute("data-next-before-seq");
    var count = table.parentNode.querySelector("[data-loaded]");
    if (count) count.textContent = String(bodyRows(table).length);
    localizeTimes(table);
  }

  // floors holds, per table the reader grew with "show more", the seq their loaded range goes down to, 0 for every
  // row. A refresh answers only the first page, so it reads that range again and a task that closed anywhere in it
  // shows. Held here while a failed read shows no table.
  var floors = {};

  // pageBelow reads the page of rows below cursor as a table, null once signed out.
  function pageBelow(table, cursor) {
    var url = new URL(table.getAttribute("data-more-src"), location.href);
    url.searchParams.set("before_seq", cursor);
    return fetchText(url).then(function (text) {
      if (text === null) return null;
      var page = new DOMParser().parseFromString(text, "text/html").querySelector("table");
      if (!page) throw new Error("no rows in the next page");
      return page;
    });
  }

  function appendRows(table, page) {
    var tbody = table.querySelector("tbody");
    bodyRows(page).forEach(function (row) { tbody.appendChild(row); });
    setCursor(table, page.getAttribute("data-next-before-seq"));
  }

  function loadMore(table) {
    var cursor = table.getAttribute("data-next-before-seq");
    if (!cursor) return;
    // From the click on, a refresh reads down to here, so this answer still fits below what it shows.
    floors[table.id] = Number(cursor);
    pageBelow(table, cursor)
      .then(function (page) {
        var current = document.getElementById(table.id);
        // A second click or a refresh that moved the cursor makes this answer stale.
        if (!page || !current || current.getAttribute("data-next-before-seq") !== cursor) return;
        restoreOrder(current);
        appendRows(current, page);
        // No cursor left reads as 0: every row.
        floors[current.id] = Number(current.getAttribute("data-next-before-seq"));
        markServerOrder(current);
        present(current);
      })
      .catch(showStale);
  }

  // readDown brings a fresh table down to the reader's floor and drops what lies below it, so the range does not
  // creep a page further with each new ending. It answers false once signed out.
  // shortcut: every loaded page is read again on each refresh; read only changes once a reader holds tens of pages.
  function readDown(table) {
    // Looked up after each page: a "show more" answered meanwhile moves the floor.
    var floor = floors[table.id];
    if (floor === undefined) return Promise.resolve(true);
    var cursor = table.getAttribute("data-next-before-seq");
    if (cursor && Number(cursor) > floor) {
      return pageBelow(table, cursor).then(function (page) {
        if (!page) return false;
        appendRows(table, page);
        return readDown(table);
      });
    }
    var seq = headerOf(table, "seq").index;
    var below = bodyRows(table).filter(function (row) { return Number(cellValue(row, seq, "num")) < floor; });
    below.forEach(function (row) { row.remove(); });
    if (below.length) setCursor(table, String(floor));
    return Promise.resolve(true);
  }

  function setUpTables() {
    wireHeaders();
    tables().forEach(function (table) {
      markServerOrder(table);
      buildFilters(table);
      buildMore(table);
      present(table);
    });
  }

  // A refresh replaces the controls, so the one being used takes its focus and caret to its successor.
  function focusedControl() {
    var el = document.activeElement;
    if (!el || !live.contains(el) || !el.hasAttribute("data-column")) return null;
    return {
      table: el.closest(".filters").nextElementSibling.id, column: el.getAttribute("data-column"),
      start: el.selectionStart, end: el.selectionEnd
    };
  }

  function refocus(was) {
    var table = was && document.getElementById(was.table);
    var el = table && table.filterBar && table.filterBar.querySelector("[data-column=\"" + was.column + "\"]");
    if (!el) return;
    el.focus({ preventScroll: true });
    if (el.setSelectionRange && typeof was.start === "number") el.setSelectionRange(was.start, was.end);
  }

  function swap(next) {
    // A section the reader opened stays open across the refresh.
    var opened = live.querySelectorAll("details[id][open]");
    for (var i = 0; i < opened.length; i++) {
      var again = next.querySelector("details[id=\"" + opened[i].id + "\"]");
      if (again) again.open = true;
    }
    live.replaceWith(next);
    live = next;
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

  // fetchText is a GET of this origin: the body, or null once the signed-out banner shows.
  function fetchText(url) {
    // A fetch that hangs (a phone waking up) must end in the stale banner, not keep the old page looking current.
    var ctl = new AbortController();
    var timer = setTimeout(function () { ctl.abort(); }, 8000);
    return fetch(url.href, { method: "GET", credentials: "same-origin", redirect: "manual", signal: ctl.signal })
      .then(function (resp) {
        if (resp.type === "opaqueredirect" || resp.status === 401 || resp.status === 403) {
          showSignedOut();
          return null;
        }
        if (!resp.ok) throw new Error("status " + resp.status);
        return resp.text();
      })
      .finally(function () { clearTimeout(timer); });
  }

  // A refresh reading several pages can outlast the timer; a second one must not overtake it.
  var refreshing = false;

  function refresh() {
    // A page of declarations changes only at a restart, and a refresh would fold its open details.
    if (live.getAttribute("data-refresh") === "off" || refreshing) return;
    refreshing = true;
    var src = live.getAttribute("data-src");
    fetchText(new URL(src, location.href))
      .then(function (text) {
        if (text === null) return;
        var next = new DOMParser().parseFromString("<body>" + text + "</body>", "text/html").getElementById("live");
        if (!next) throw new Error("no live region in the refresh");
        var paged = Array.prototype.slice.call(next.querySelectorAll("table[data-more-src]"));
        return Promise.all(paged.map(readDown)).then(function (read) {
          if (read.indexOf(false) >= 0) return;
          var focus = focusedControl();
          swap(next);
          setUpTables();
          refocus(focus);
          localizeTimes(live);
          hideBanners();
        });
      })
      .catch(showStale)
      .finally(function () { refreshing = false; });
  }

  // The refresh timer and the tab-visibility handler are installed before
  // the first sort is ever applied, so a slow first paint never races them.
  document.addEventListener("visibilitychange", function () {
    if (document.visibilityState === "visible") refresh();
  });
  setInterval(function () {
    if (document.visibilityState === "visible") refresh();
  }, 10000);

  setUpTables();
  localizeTimes(live);
})();
