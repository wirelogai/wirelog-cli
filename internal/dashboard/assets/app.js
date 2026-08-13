(function () {
  const payload = JSON.parse(document.getElementById("wirelog-payload").textContent);
  const visibleLoadDelayMS = 400;
  const maxCardsPerRun = payload.mode === "local" ? 1 : 8;
  const maxConcurrentCardRuns = payload.mode === "local" ? 2 : 1;
  const state = {
    dashboard: payload.dashboard,
    dashboardID: payload.dashboard_id || "",
    dashboards: payload.dashboards || [],
    results: payload.results || [],
    variables: Object.assign({}, defaults(payload.dashboard), payload.variables || {}),
    timezone: initialTimezone(payload.dashboard),
    visibleCardIDs: new Set(),
    loadingCardIDs: new Set(),
    pendingCardIDs: new Map(),
    visibleTimers: new Map(),
    tableSorts: new Map(),
    batchTimer: null,
    activeCardRuns: 0,
    runGeneration: 0,
    observer: null,
    runController: payload.mode === "local" ? new AbortController() : null,
    raw: payload.raw || "",
    etag: payload.etag || "",
  };

  const el = {
    title: document.getElementById("title"),
    sidebar: document.getElementById("sidebar"),
    vars: document.getElementById("vars"),
    sections: document.getElementById("sections"),
    status: document.getElementById("status"),
    refresh: document.getElementById("refresh"),
    edit: document.getElementById("edit"),
    drawer: document.getElementById("drawer"),
    raw: document.getElementById("raw-editor"),
    closeEditor: document.getElementById("close-editor"),
    saveEditor: document.getElementById("save-editor"),
    saveStatus: document.getElementById("save-status"),
    timezone: document.getElementById("timezone"),
  };

  const chartResizeObserver = "ResizeObserver" in window
    ? new ResizeObserver(entries => {
      for (const entry of entries) {
        const chart = window.echarts && window.echarts.getInstanceByDom(entry.target);
        if (chart) chart.resize();
      }
    })
    : null;

  boot();

  function boot() {
    el.edit.hidden = payload.mode !== "local";
    el.refresh.addEventListener("click", () => runVisible({force: true}));
    el.edit.addEventListener("click", openEditor);
    el.closeEditor.addEventListener("click", () => el.drawer.hidden = true);
    el.saveEditor.addEventListener("click", saveEditor);
    el.timezone.addEventListener("change", () => {
      state.timezone = el.timezone.value;
      localStorage.setItem("wirelog.dashboard.timezone", state.timezone);
      refreshCards(runnableCardIDs());
    });
    if (payload.mode === "local") {
      window.addEventListener("popstate", () => {
        loadLocal(dashboardIDFromLocation() || "").catch(err => setStatus(err.message || String(err)));
      });
      render();
      refreshLocalState(dashboardIDFromLocation() || state.dashboardID).catch(err => setStatus(err.message || String(err)));
    } else {
      render();
      if (payload.mode === "interactive") {
        setStatus(dashboardLoadStatus());
      } else {
        setStatus("report loaded");
      }
    }
  }

  function defaults(dashboard) {
    const out = {};
    for (const [name, variable] of Object.entries((dashboard && dashboard.variables) || {})) {
      out[name] = variable.default;
    }
    return out;
  }

  async function loadLocal(id) {
    const url = id ? "/api/dashboard?id=" + encodeURIComponent(id) : "/api/dashboard";
    const res = await fetch(url, {
      headers: {"X-WireLog-Dashboard-Token": payload.session_token},
    });
    if (!res.ok) throw new Error(await res.text());
    const data = await res.json();
    state.dashboard = data.dashboard;
    state.dashboardID = data.dashboard_id;
    state.dashboards = data.dashboards || [];
    state.raw = data.raw;
    state.etag = data.etag;
    state.variables = defaults(state.dashboard);
    state.timezone = initialTimezone(state.dashboard);
    state.visibleCardIDs.clear();
    state.tableSorts.clear();
    resetResults();
    render();
    setStatus(dashboardLoadStatus());
  }

  async function refreshLocalState(id) {
    const url = id ? "/api/dashboard?id=" + encodeURIComponent(id) : "/api/dashboard";
    const res = await fetch(url, {
      headers: {"X-WireLog-Dashboard-Token": payload.session_token},
    });
    if (!res.ok) throw new Error(await res.text());
    const data = await res.json();
    if (data.dashboard_id !== state.dashboardID) return;
    if (state.etag && data.etag !== state.etag) {
      await loadLocal(id);
      return;
    }
    const selected = state.variables;
    state.dashboard = data.dashboard;
    state.dashboards = data.dashboards || [];
    state.raw = data.raw;
    state.etag = data.etag;
    state.variables = Object.assign({}, defaults(state.dashboard), selected);
    renderSidebar();
    renderVariables();
  }

  function render() {
    el.title.textContent = state.dashboard.title || "WireLog Dashboard";
    renderSidebar();
    renderVariables();
    renderTimezone();
    renderSections();
  }

  function renderSidebar() {
    el.sidebar.innerHTML = "";
    if (payload.mode !== "local" || state.dashboards.length < 2) {
      el.sidebar.hidden = true;
      return;
    }
    el.sidebar.hidden = false;
    const title = document.createElement("div");
    title.className = "sidebar-title";
    title.textContent = "dashboards";
    el.sidebar.appendChild(title);
    for (const dashboard of state.dashboards) {
      const button = document.createElement("button");
      button.type = "button";
      button.className = "dashboard-link" + (dashboard.id === state.dashboardID ? " active" : "");
      button.textContent = dashboard.title || dashboard.id;
      button.addEventListener("click", async () => {
        if (dashboard.id === state.dashboardID) return;
        await navigateDashboard(dashboard.id);
      });
      el.sidebar.appendChild(button);
    }
  }

  async function navigateDashboard(id) {
    history.pushState({dashboardID: id}, "", dashboardPath(id));
    await loadLocal(id);
  }

  function dashboardIDFromLocation() {
    if (!location.pathname.startsWith("/dashboard/")) return "";
    return location.pathname.slice("/dashboard/".length).split("/").map(part => {
      try {
        return decodeURIComponent(part);
      } catch (_) {
        return part;
      }
    }).join("/");
  }

  function dashboardPath(id) {
    const encoded = String(id || "").split("/").map(encodeURIComponent).join("/");
    return encoded ? "/dashboard/" + encoded : "/";
  }

  function renderVariables() {
    el.vars.innerHTML = "";
    for (const [name, variable] of Object.entries(state.dashboard.variables || {})) {
      const wrap = document.createElement("div");
      wrap.className = "var";
      const label = document.createElement("label");
      label.textContent = variable.label || name;
      if (variable.type === "input") {
        const form = document.createElement("form");
        form.className = "input-var";
        const input = document.createElement("input");
        input.type = variable.input === "email" ? "text" : "text";
        input.placeholder = variable.placeholder || "";
        input.value = state.variables[name] || variable.default || "";
        input.disabled = payload.mode === "report";
        const submit = document.createElement("button");
        submit.type = "submit";
        submit.textContent = "submit";
        submit.disabled = payload.mode === "report";
        form.addEventListener("submit", event => {
          event.preventDefault();
          state.variables[name] = input.value.trim();
          rerunForVariableChange();
        });
        form.append(input, submit);
        wrap.append(label, form);
        el.vars.appendChild(wrap);
        continue;
      }
      if (variable.type === "date_range") {
        renderDateRangeVariable(name, variable, wrap, label);
        el.vars.appendChild(wrap);
        continue;
      }
      const select = document.createElement("select");
      for (const opt of variable.options || []) {
        const option = document.createElement("option");
        option.value = opt.value;
        option.textContent = opt.label || opt.value;
        select.appendChild(option);
      }
      select.value = state.variables[name] || variable.default;
      select.addEventListener("change", () => {
        state.variables[name] = select.value;
        rerunForVariableChange();
      });
      if (payload.mode === "report") select.disabled = true;
      wrap.append(label, select);
      el.vars.appendChild(wrap);
    }
  }

  function renderDateRangeVariable(name, variable, wrap, label) {
    wrap.className = "var date-range-var";
    const controls = document.createElement("form");
    controls.className = "date-range-control";
    const select = document.createElement("select");
    const options = dateRangeOptions(variable);
    for (const opt of options) {
      const option = document.createElement("option");
      option.value = opt.value;
      option.textContent = opt.label || opt.value;
      select.appendChild(option);
    }
    const value = state.variables[name] || variable.default || "30d";
    select.value = dateRangeSelectValue(value);
    const custom = document.createElement("span");
    custom.className = "date-range-custom";
    const parts = customDateRangeParts(value) || defaultCustomDateRangeParts();
    const from = document.createElement("input");
    from.type = "date";
    from.value = parts.from;
    const to = document.createElement("input");
    to.type = "date";
    to.value = parts.to;
    const apply = document.createElement("button");
    apply.type = "submit";
    apply.textContent = "apply";
    custom.append(from, to, apply);
    const syncCustomVisibility = () => {
      custom.hidden = select.value !== "custom";
    };
    syncCustomVisibility();
    controls.append(select, custom);
    controls.addEventListener("submit", event => {
      event.preventDefault();
      if (payload.mode === "report") return;
      if (select.value === "custom") {
        try {
          state.variables[name] = customDateRangeValue(from.value, to.value);
        } catch (err) {
          setStatus(err.message || String(err));
          return;
        }
      }
      rerunForVariableChange();
    });
    select.addEventListener("change", () => {
      if (payload.mode === "report") return;
      syncCustomVisibility();
      if (select.value !== "custom") {
        state.variables[name] = select.value;
        rerunForVariableChange();
      }
    });
    if (payload.mode === "report") {
      select.disabled = true;
      from.disabled = true;
      to.disabled = true;
      apply.disabled = true;
    }
    wrap.append(label, controls);
  }

  function rerunForVariableChange() {
    state.visibleCardIDs.clear();
    resetResults();
    renderSections();
    setStatus(dashboardLoadStatus());
  }

  function renderTimezone() {
    const zones = timezoneOptions();
    el.timezone.innerHTML = "";
    if (!zones.includes(state.timezone)) zones.unshift(state.timezone);
    for (const zone of zones) {
      const option = document.createElement("option");
      option.value = zone;
      option.textContent = zone === browserTimezone() ? zone + " (local)" : zone;
      el.timezone.appendChild(option);
    }
    el.timezone.value = state.timezone;
  }

  function renderSections() {
    disposeCharts(el.sections);
    el.sections.innerHTML = "";
    for (const section of state.dashboard.sections || []) {
      const h = document.createElement("h2");
      h.textContent = section.title;
      el.sections.appendChild(h);
      const grid = document.createElement("div");
      grid.className = "section-grid";
      for (const card of section.cards || []) {
        grid.appendChild(renderCard(card));
      }
      el.sections.appendChild(grid);
    }
    observePanels();
  }

  function renderCard(card) {
    const panel = document.createElement("article");
    panel.className = "panel";
    panel.id = "card-" + card.id;
    panel.dataset.cardId = card.id;
    panel.style.setProperty("--w", String((card.layout && card.layout.w) || 12));
    panel.style.setProperty("--h", String((card.layout && card.layout.h) || 4));
    const title = document.createElement("h3");
    title.textContent = card.title;
    const body = document.createElement("div");
    body.className = "body";
    panel.append(title, body);
    renderCardBody(card, body);
    return panel;
  }

  function renderCardBody(card, body) {
    disposeCharts(body);
    body.innerHTML = "";
    if (card.kind === "markdown") {
      const note = document.createElement("div");
      note.className = "note";
      note.textContent = card.markdown || "";
      body.appendChild(note);
      return;
    }
    const result = resultByID(card.id);
    if (!result) {
      body.appendChild(meta(dynamicMode() ? cardPendingStatus(card.id) : "waiting"));
      return;
    }
    if (result.error) {
      body.appendChild(error(result.error));
      return;
    }
    const failed = (result.series || []).find(s => s.error);
    if (failed) {
      body.appendChild(error(failed.error));
      body.appendChild(renderDebug(card, result.series || []));
      return;
    }
    const series = result.series || [];
    if (card.viz === "table" || card.kind === "table" || card.viz === "event-stream") {
      body.appendChild(renderTable(firstResponse(series), card));
    } else if (card.viz === "number" || card.kind === "metric") {
      body.appendChild(renderMetric(card, series));
    } else if (card.viz === "json") {
      const pre = document.createElement("pre");
      pre.textContent = JSON.stringify(series, null, 2);
      body.appendChild(pre);
    } else {
      const chart = document.createElement("div");
      chart.className = "chart";
      body.appendChild(chart);
      drawChart(chart, card, series);
    }
    body.appendChild(renderDebug(card, series));
  }

  function dynamicMode() {
    return payload.mode === "local" || payload.mode === "interactive";
  }

  function cardPendingStatus(cardID) {
    const missing = missingRequiredInput();
    if (missing) return "enter " + missing + " to load";
    return state.visibleCardIDs.has(cardID) ? "loading" : "scroll to load";
  }

  function dashboardLoadStatus() {
    const missing = missingRequiredInput();
    return missing ? "enter " + missing + " to load dashboard" : "scroll to load charts";
  }

  function resetResults() {
    state.runGeneration++;
    if (state.runController) state.runController.abort();
    state.runController = payload.mode === "local" ? new AbortController() : null;
    state.results = [];
    state.loadingCardIDs.clear();
    state.activeCardRuns = 0;
    clearVisibleTimers();
    clearPendingBatch();
  }

  function runnableCardIDs() {
    const ids = [];
    for (const section of state.dashboard.sections || []) {
      for (const card of section.cards || []) {
        if (card.kind !== "markdown") ids.push(card.id);
      }
    }
    return ids;
  }

  function visibleRunnableCardIDs() {
    const allowed = new Set(runnableCardIDs());
    return [...state.visibleCardIDs].filter(id => allowed.has(id));
  }

  function cardByID(id) {
    for (const section of state.dashboard.sections || []) {
      for (const card of section.cards || []) {
        if (card.id === id) return card;
      }
    }
    return null;
  }

  function refreshCards(ids) {
    for (const id of ids) {
      const card = cardByID(id);
      const panel = document.getElementById("card-" + id);
      const body = panel && panel.querySelector(".body");
      if (card && body) renderCardBody(card, body);
    }
  }

  function clearVisibleTimers() {
    for (const timer of state.visibleTimers.values()) {
      clearTimeout(timer);
    }
    state.visibleTimers.clear();
  }

  function cancelVisibleTimer(id) {
    const timer = state.visibleTimers.get(id);
    if (!timer) return;
    clearTimeout(timer);
    state.visibleTimers.delete(id);
  }

  function scheduleVisibleLoad(id) {
    if (state.visibleTimers.has(id) || state.pendingCardIDs.has(id) || state.loadingCardIDs.has(id) || resultByID(id)) return;
    const timer = setTimeout(() => {
      state.visibleTimers.delete(id);
      if (state.visibleCardIDs.has(id)) {
        queueCards([id], {force: false});
      }
    }, visibleLoadDelayMS);
    state.visibleTimers.set(id, timer);
  }

  function observePanels() {
    if (!dynamicMode()) return;
    if (state.observer) {
      state.observer.disconnect();
      state.observer = null;
    }
    clearVisibleTimers();
    if (!("IntersectionObserver" in window)) {
      state.visibleCardIDs = new Set(runnableCardIDs());
      runVisible({force: false});
      return;
    }
    state.observer = new IntersectionObserver(entries => {
      for (const entry of entries) {
        const id = entry.target.dataset.cardId;
        if (!id) continue;
        if (entry.isIntersecting) {
          state.visibleCardIDs.add(id);
          scheduleVisibleLoad(id);
        } else {
          state.visibleCardIDs.delete(id);
          cancelVisibleTimer(id);
        }
      }
    }, {rootMargin: "180px 0px"});
    for (const panel of el.sections.querySelectorAll(".panel")) {
      state.observer.observe(panel);
    }
    queueInitialViewportCards();
  }

  function queueInitialViewportCards() {
    const ids = [];
    const viewportHeight = window.innerHeight || document.documentElement.clientHeight || 0;
    for (const panel of el.sections.querySelectorAll(".panel")) {
      const id = panel.dataset.cardId;
      if (!id) continue;
      const rect = panel.getBoundingClientRect();
      if (rect.bottom > 0 && rect.top < viewportHeight) {
        state.visibleCardIDs.add(id);
        ids.push(id);
      }
    }
    if (ids.length > 0) queueCards(ids, {force: false});
  }

  async function runVisible(options) {
    const ids = visibleRunnableCardIDs();
    if (ids.length === 0) {
      setStatus(dashboardLoadStatus());
      return;
    }
    const runOptions = Object.assign({}, options || {});
    if (runOptions.force && !runOptions.refreshID) {
      runOptions.refreshID = String(Date.now()) + "-" + String(state.runGeneration);
    }
    queueCards(ids, runOptions);
  }

  function queueCards(cardIDs, options) {
    const force = !!(options && options.force);
    const refreshID = force && options ? String(options.refreshID || "") : "";
    for (const id of new Set(cardIDs || [])) {
      const current = state.pendingCardIDs.get(id) || {};
      state.pendingCardIDs.set(id, {
        force: force || !!current.force,
        refreshID: refreshID || current.refreshID || "",
      });
    }
    if (payload.mode === "local") {
      drainCardQueue();
      return;
    }
    if (state.batchTimer) return;
    state.batchTimer = setTimeout(() => {
      state.batchTimer = null;
      drainCardQueue();
    }, 75);
  }

  function clearPendingBatch() {
    if (state.batchTimer) {
      clearTimeout(state.batchTimer);
      state.batchTimer = null;
    }
    state.pendingCardIDs.clear();
  }

  function orderedCardIDs(ids) {
    const order = new Map(runnableCardIDs().map((id, index) => [id, index]));
    return [...new Set(ids || [])].sort((a, b) => {
      const ai = order.has(a) ? order.get(a) : Number.MAX_SAFE_INTEGER;
      const bi = order.has(b) ? order.get(b) : Number.MAX_SAFE_INTEGER;
      return ai - bi;
    });
  }

  function drainCardQueue() {
    if (!state.dashboard) return;
    while (state.activeCardRuns < maxConcurrentCardRuns && state.pendingCardIDs.size > 0) {
      const ids = [];
      let force = false;
      let refreshID = "";
      const nextIDs = orderedCardIDs([...state.pendingCardIDs.keys()]).slice(0, maxCardsPerRun);
      for (const id of nextIDs) {
        const pending = state.pendingCardIDs.get(id) || {};
        state.pendingCardIDs.delete(id);
        ids.push(id);
        force = force || pending.force;
        refreshID = refreshID || pending.refreshID;
      }
      if (ids.length === 0) return;
      state.activeCardRuns++;
      const generation = state.runGeneration;
      runCards(ids, {force: force, refreshID: refreshID, generation: generation}).finally(() => {
        if (generation !== state.runGeneration) return;
        state.activeCardRuns = Math.max(0, state.activeCardRuns - 1);
        drainCardQueue();
      });
    }
  }

  async function runCards(cardIDs, options) {
    if (!state.dashboard) return;
    const generation = options && Number.isFinite(options.generation) ? options.generation : state.runGeneration;
    const missing = missingRequiredInput();
    if (missing) {
      setStatus(dashboardLoadStatus());
      clearPendingBatch();
      return;
    }
    const force = !!(options && options.force);
    const runnable = new Set(runnableCardIDs());
    const ids = cardIDs.filter(id => {
      if (!runnable.has(id)) return false;
      if (state.loadingCardIDs.has(id)) return false;
      if (!force && resultByID(id)) return false;
      return true;
    });
    if (ids.length === 0) return;
    for (const id of ids) state.loadingCardIDs.add(id);
    const controller = state.runController;
    refreshCards(ids);
    setStatus("querying " + ids.length + " card" + (ids.length === 1 ? "" : "s"));
    try {
      let results = [];
      if (payload.mode === "local") {
        const res = await fetch("/api/run", {
          method: "POST",
          headers: {
            "Content-Type": "application/json",
            "X-WireLog-Dashboard-Token": payload.session_token,
          },
          body: JSON.stringify({
            dashboard_id: state.dashboardID,
            variables: state.variables,
            card_ids: ids,
            force: force,
            refresh_id: options.refreshID || "",
          }),
          signal: controller ? controller.signal : undefined,
        });
        if (!res.ok) throw new Error(await res.text());
        results = (await res.json()).results || [];
      } else if (payload.mode === "interactive") {
        results = await runInteractive(ids);
      }
      if (generation !== state.runGeneration) return;
      mergeResults(ids, results);
      setStatus("updated " + new Date().toLocaleTimeString());
    } catch (err) {
      if (generation === state.runGeneration && err.name !== "AbortError") setStatus(err.message || String(err));
    } finally {
      if (generation !== state.runGeneration) return;
      for (const id of ids) state.loadingCardIDs.delete(id);
      refreshCards(ids);
    }
  }

  function missingRequiredInput() {
    for (const [name, variable] of Object.entries(state.dashboard.variables || {})) {
      if (variable.type === "input" && variable.required && !String(state.variables[name] || "").trim()) {
        return variable.label || name;
      }
    }
    return "";
  }

  function mergeResults(ids, results) {
    const replace = new Set(ids);
    state.results = (state.results || []).filter(result => !replace.has(result.id)).concat(results || []);
  }

  async function runInteractive(cardIDs) {
    const wanted = new Set(cardIDs);
    const results = [];
    const cache = new Map();
    let rateLimited = null;
    for (const section of state.dashboard.sections || []) {
      for (const card of section.cards || []) {
        if (card.kind === "markdown") continue;
        if (!wanted.has(card.id)) continue;
        const result = {id: card.id, title: card.title, kind: card.kind, viz: card.viz, series: []};
        for (const q of cardQueries(card)) {
          const rendered = renderTemplate(q.query);
          let outcome = cache.get(rendered);
          if (!outcome) {
            if (rateLimited) {
              outcome = {error: rateLimited};
            } else {
              outcome = await fetchInteractiveQuery(rendered);
              if (outcome.status === 429) {
                rateLimited = outcome.error;
              }
            }
            cache.set(rendered, outcome);
          }
          result.series.push(Object.assign({name: q.name, query: rendered}, outcome));
        }
        results.push(result);
      }
    }
    return results;
  }

  async function fetchInteractiveQuery(query) {
    try {
      const res = await fetch(trimSlash(payload.host) + "/query", {
        method: "POST",
        headers: {"Content-Type": "application/json", "X-API-Key": payload.token},
        body: JSON.stringify({q: query, format: "json", limit: 1000}),
      });
      if (res.status === 429) {
        const retryAfter = res.headers.get("Retry-After") || "";
        const suffix = retryAfter ? " retry after " + retryAfter + "s" : "";
        return {status: 429, retry_after: retryAfter, error: "query rate limit exceeded;" + suffix};
      }
      if (!res.ok) return {status: res.status, error: await res.text()};
      return {response: await res.json()};
    } catch (err) {
      return {error: err.message || String(err)};
    }
  }

  function renderTemplate(query) {
    let out = query.replace(/\{\{\s*([A-Za-z_][A-Za-z0-9_]*)(?:\.([A-Za-z_][A-Za-z0-9_]*))?\s*\}\}/g, function (_, name, attr) {
      const variable = state.dashboard.variables[name];
      if (!variable) return "";
      const selected = state.variables[name] || variable.default;
      if (variable.type === "input") {
        if (variable.required && !(selected || "").trim()) throw new Error((variable.label || name) + " is required");
        if (!attr) return selected || "";
        if (attr.endsWith("_fragment")) {
          const fragmentName = attr.slice(0, -"_fragment".length);
          return inputFragment(variable, fragmentName, selected || "");
        }
        return "";
      }
      if (variable.type === "date_range") {
        if (!attr) return selected || variable.default || "30d";
        if (attr === "stage" || attr === "fragment") return dateRangeStage(selected || variable.default || "30d");
        return "";
      }
      const opt = (variable.options || []).find(o => o.value === selected);
      if (!opt) return "";
      return attr === "fragment" ? (opt.fragment || "") : opt.value;
    });
    out = out.replace(/\s+/g, " ").trim();
    return normalizeLegacyDateRangeLastStages(out);
  }

  function dateRangeOptions(variable) {
    const options = (variable.options || []).slice();
    const defaults = [
      {label: "7 days", value: "7d"},
      {label: "30 days", value: "30d"},
      {label: "90 days", value: "90d"},
      {label: "This month", value: "this_month"},
      {label: "Last month", value: "last_month"},
      {label: "Custom", value: "custom"},
    ];
    const seen = new Set(options.map(opt => opt.value));
    for (const opt of defaults) {
      if (!seen.has(opt.value)) options.push(opt);
    }
    return options;
  }

  function dateRangeSelectValue(value) {
    return String(value || "").startsWith("custom:") ? "custom" : value;
  }

  function customDateRangeParts(value) {
    const match = String(value || "").match(/^custom:(\d{4}-\d{2}-\d{2})\.\.(\d{4}-\d{2}-\d{2})$/);
    if (!match) return null;
    return {from: match[1], to: match[2]};
  }

  function defaultCustomDateRangeParts() {
    const end = new Date();
    const start = new Date(end);
    start.setDate(start.getDate() - 30);
    return {from: dateInputValue(start), to: dateInputValue(end)};
  }

  function customDateRangeValue(from, to) {
    if (!validDateInput(from) || !validDateInput(to) || from >= to) {
      throw new Error("custom range needs a start date before the end date");
    }
    return "custom:" + from + ".." + to;
  }

  function dateRangeStage(value) {
    const selected = String(value || "30d").trim();
    if (/^[1-9][0-9]*[hdwmy]$/.test(selected)) return "| last " + selected;
    if (selected === "today") return "| today";
    if (selected === "yesterday") return "| yesterday";
    if (selected === "this_week") return "| this week";
    if (selected === "this_month") return "| this month";
    if (selected === "this_quarter") return "| this quarter";
    if (selected === "this_year") return "| this year";
    if (selected === "last_month") {
      const now = new Date();
      const end = new Date(now.getFullYear(), now.getMonth(), 1);
      const start = new Date(now.getFullYear(), now.getMonth() - 1, 1);
      return "| from " + dateInputValue(start) + " to " + dateInputValue(end);
    }
    const custom = customDateRangeParts(selected);
    if (custom) {
      if (custom.from >= custom.to) throw new Error("custom range needs a start date before the end date");
      return "| from " + custom.from + " to " + custom.to;
    }
    throw new Error("unsupported date range " + selected);
  }

  function normalizeLegacyDateRangeLastStages(query) {
    return query.replace(/\|\s*last\s+(today|yesterday|this_week|this_month|this_quarter|this_year|last_month|custom:\d{4}-\d{2}-\d{2}\.\.\d{4}-\d{2}-\d{2})/g, function (_, value) {
      return dateRangeStage(value);
    });
  }

  function validDateInput(value) {
    return /^\d{4}-\d{2}-\d{2}$/.test(String(value || ""));
  }

  function dateInputValue(date) {
    const year = date.getFullYear();
    const month = String(date.getMonth() + 1).padStart(2, "0");
    const day = String(date.getDate()).padStart(2, "0");
    return year + "-" + month + "-" + day;
  }

  function inputFragment(variable, fragmentName, value) {
    const fragments = variable.fragments || {};
    const fragment = fragments[fragmentName];
    if (!fragment) return "";
    const parsed = parseEmailInput(value, !!variable.allow_domain_wildcard);
    if (!parsed) return "";
    if (parsed.kind === "exact") {
      return '| where ' + fragment.exact_field + ' = "' + escapeQueryString(parsed.value) + '"';
    }
    if (parsed.kind === "domain") {
      return '| where ' + fragment.domain_field + ' = "' + escapeQueryString(parsed.domain) + '"';
    }
    return "";
  }

  function parseEmailInput(value, allowDomain) {
    const text = String(value || "").trim().toLowerCase();
    if (!text) return {kind: "empty"};
    if (/^[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}$/.test(text)) {
      return {kind: "exact", value: text, domain: text.split("@")[1]};
    }
    if (allowDomain && /^\*@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}$/.test(text)) {
      return {kind: "domain", value: text, domain: text.slice(2)};
    }
    return null;
  }

  function escapeQueryString(value) {
    return String(value).replace(/\\/g, "\\\\").replace(/"/g, '\\"');
  }

  function cardQueries(card) {
    if (card.query) return [{name: card.title, query: card.query}];
    return card.queries || [];
  }

  function resultByID(id) {
    return (state.results || []).find(r => r.id === id);
  }

  function firstResponse(series) {
    return (series[0] && series[0].response) || {columns: [], rows: []};
  }

  function optionString(card, name) {
    const value = card && card.options && card.options[name];
    return typeof value === "string" ? value : "";
  }

  function resolveColumn(resp, requested) {
    if (!requested) return "";
    const columns = resp.columns || [];
    return columns.find(col => col === requested)
      || columns.find(col => displayColumnName(col) === requested)
      || "";
  }

  function axisColumn(resp, preferred) {
    const columns = resp.columns || [];
    const selected = resolveColumn(resp, preferred);
    if (selected) return selected;
    return columns.find(col => !isMetricColumn(col)) || columns[0];
  }

  function valueColumn(resp, exclude, preferred) {
    const columns = resp.columns || [];
    const rows = resp.rows || [];
    const selected = resolveColumn(resp, preferred);
    if (selected && selected !== exclude && numericColumn(rows, selected)) return selected;
    const preferredMetrics = ["value", "count", "unique", "unique_count", "total", "sum", "average", "avg", "median_value", "min_value", "max_value", "p90", "p95", "p99", "users", "sessions"];
    for (const col of preferredMetrics) {
      if (col !== exclude && columns.includes(col) && numericColumn(rows, col)) return col;
    }
    return columns.find(col => col !== exclude && numericColumn(rows, col)) || columns.find(col => numericColumn(rows, col)) || columns[0];
  }

  function isMetricColumn(column) {
    return /^(m\d+|value|count|unique|unique_count|total|sum|average|avg|median_value|min_value|max_value|p90|p95|p99|users|sessions|avg_duration|avg_events)$/i.test(column || "");
  }

  function numericColumn(rows, column) {
    return rows.some(row => typeof row[column] === "number");
  }

  function renderTable(resp, card) {
    const columns = resp.columns || [];
    const rows = resp.rows || [];
    if (rows.length === 1) return renderKeyValueTable(columns, rows[0]);

    const wrap = document.createElement("div");
    wrap.className = "table-wrap";
    const table = document.createElement("table");
    table.className = "data-table";
    const colgroup = document.createElement("colgroup");
    for (const col of columns) {
      const c = document.createElement("col");
      c.dataset.column = col;
      colgroup.appendChild(c);
    }
    table.appendChild(colgroup);
    const thead = document.createElement("thead");
    const tr = document.createElement("tr");
    const tableKey = card && card.id ? card.id : "";
    const sort = tableKey ? (state.tableSorts.get(tableKey) || {column: "", dir: "asc"}) : {column: "", dir: "asc"};
    const indicators = new Map();
    for (const col of columns) {
      const th = document.createElement("th");
      th.className = "sortable";
      const button = document.createElement("button");
      button.type = "button";
      button.className = "th-sort";
      const label = document.createElement("span");
      label.textContent = displayColumnName(col);
      label.title = col;
      const indicator = document.createElement("span");
      indicator.className = "sort-indicator";
      indicators.set(col, indicator);
      button.append(label, indicator);
      button.addEventListener("click", () => {
        if (sort.column === col) {
          sort.dir = sort.dir === "asc" ? "desc" : "asc";
        } else {
          sort.column = col;
          sort.dir = "asc";
        }
        if (tableKey) state.tableSorts.set(tableKey, {column: sort.column, dir: sort.dir});
        updateSortIndicators(indicators, sort);
        renderTableRows(tbody, columns, sortedTableRows(rows, sort));
      });
      const resizer = document.createElement("span");
      resizer.className = "col-resizer";
      const colEl = colgroup.children[columns.indexOf(col)];
      attachColumnResizer(resizer, th, colEl);
      th.append(button, resizer);
      tr.appendChild(th);
    }
    thead.appendChild(tr);
    table.appendChild(thead);
    const tbody = document.createElement("tbody");
    table.appendChild(tbody);
    wrap.appendChild(table);
    updateSortIndicators(indicators, sort);
    renderTableRows(tbody, columns, sortedTableRows(rows, sort));
    return wrap;
  }

  function renderKeyValueTable(columns, row) {
    const wrap = document.createElement("div");
    wrap.className = "table-wrap";
    const table = document.createElement("table");
    table.className = "kv-table";
    const tbody = document.createElement("tbody");
    for (const col of columns) {
      const r = document.createElement("tr");
      const key = document.createElement("th");
      key.scope = "row";
      key.textContent = displayColumnName(col);
      const value = document.createElement("td");
      const text = formatValue(row[col], col);
      value.textContent = text;
      value.title = text;
      r.append(key, value);
      tbody.appendChild(r);
    }
    table.appendChild(tbody);
    wrap.appendChild(table);
    return wrap;
  }

  function renderTableRows(tbody, columns, rows) {
    tbody.innerHTML = "";
    for (const row of rows.slice(0, 200)) {
      const tr = document.createElement("tr");
      for (const col of columns) {
        const td = document.createElement("td");
        const text = formatValue(row[col], col);
        td.textContent = text;
        td.title = text;
        tr.appendChild(td);
      }
      tbody.appendChild(tr);
    }
  }

  function sortedTableRows(rows, sort) {
    const copy = rows.slice();
    if (!sort || !sort.column) return copy;
    const direction = sort.dir === "desc" ? -1 : 1;
    return copy.sort((a, b) => direction * compareTableValues(a[sort.column], b[sort.column], sort.column));
  }

  function compareTableValues(a, b, column) {
    const aEmpty = a === null || a === undefined || a === "";
    const bEmpty = b === null || b === undefined || b === "";
    if (aEmpty && bEmpty) return 0;
    if (aEmpty) return 1;
    if (bEmpty) return -1;
    const aNum = typeof a === "number" ? a : Number(a);
    const bNum = typeof b === "number" ? b : Number(b);
    if (Number.isFinite(aNum) && Number.isFinite(bNum)) return aNum - bNum;
    if (isTimeColumn(column) || isTimeLike(a) || isTimeLike(b)) return timeValue(a) - timeValue(b);
    const as = comparableString(a);
    const bs = comparableString(b);
    if (as < bs) return -1;
    if (as > bs) return 1;
    return 0;
  }

  function comparableString(value) {
    if (typeof value === "object") return JSON.stringify(value);
    return String(value);
  }

  function updateSortIndicators(indicators, sort) {
    for (const [col, indicator] of indicators.entries()) {
      indicator.textContent = sort && sort.column === col ? (sort.dir === "desc" ? "v" : "^") : "";
    }
  }

  function attachColumnResizer(handle, th, col) {
    handle.addEventListener("pointerdown", event => {
      event.preventDefault();
      event.stopPropagation();
      const startX = event.clientX;
      const startWidth = th.getBoundingClientRect().width;
      const onMove = moveEvent => {
        const width = Math.max(72, startWidth + moveEvent.clientX - startX);
        col.style.width = width + "px";
      };
      const onUp = () => {
        document.removeEventListener("pointermove", onMove);
        document.removeEventListener("pointerup", onUp);
      };
      document.addEventListener("pointermove", onMove);
      document.addEventListener("pointerup", onUp);
    });
  }

  function renderMetric(card, series) {
    const div = document.createElement("div");
    div.className = "metric";
    const resp = calculatedResponse(card, series) || firstResponse(series);
    const row = (resp.rows || [])[0] || {};
    const col = valueColumn(resp, "", optionString(card, "y"));
    div.textContent = formatValue(row[col], col);
    return div;
  }

  function drawChart(node, card, series) {
    if (!window.echarts) {
      node.appendChild(renderTable(firstResponse(series), card));
      return;
    }
    requestAnimationFrame(() => {
      if (!node.isConnected) return;
      const existing = window.echarts.getInstanceByDom(node);
      if (existing) existing.dispose();
      const chart = window.echarts.init(node, null, {renderer: "svg"});
      chart.setOption(chartOption(card, series), true);
      requestAnimationFrame(() => chart.resize());
      if (chartResizeObserver) chartResizeObserver.observe(node);
    });
  }

  if (!chartResizeObserver) {
    window.addEventListener("resize", () => {
      if (!window.echarts) return;
      for (const node of document.querySelectorAll(".chart")) {
        const chart = window.echarts.getInstanceByDom(node);
        if (chart) chart.resize();
      }
    }, {passive: true});
  }

  function disposeCharts(root) {
    if (!root || !window.echarts) return;
    for (const node of root.querySelectorAll(".chart")) {
      if (chartResizeObserver) chartResizeObserver.unobserve(node);
      const chart = window.echarts.getInstanceByDom(node);
      if (chart) chart.dispose();
    }
  }

  function chartOption(card, series) {
    const effectiveSeries = calculatedSeries(card, series);
    if (card.viz === "pie") return pieOption(effectiveSeries, card);
    if (card.viz === "funnel") return funnelOption(effectiveSeries, card);
    const lineLike = card.viz === "line" || card.viz === "area";
    const areaLike = card.viz === "area";
    const chartSeries = effectiveSeries.flatMap(s => responseToChartSeries(s, card, lineLike, areaLike));
    const xAxis = chartAxisModel(chartSeries);
    const directLabels = false;
    const showLegend = !directLabels && chartSeries.length > 1 && chartSeries.length <= 4;
    const palette = chartPalette();
    return {
      backgroundColor: "transparent",
      color: chartPalette(),
      tooltip: chartTooltip("axis", xAxis),
      grid: {left: 8, right: directLabels ? 118 : 30, top: 12, bottom: showLegend ? 42 : 24, containLabel: true},
      xAxis: chartXAxis(xAxis),
      yAxis: {
        type: "value",
        axisLabel: {color: "#7b8378", margin: 10, fontSize: 11},
        axisLine: {show: false},
        axisTick: {show: false},
        splitLine: {lineStyle: {color: "#182019"}},
      },
      legend: showLegend ? {
        type: "plain",
        data: chartSeries.map(model => model.name),
        bottom: 2,
        itemWidth: 18,
        itemHeight: 2,
        icon: "rect",
        textStyle: {color: "#7b8378", fontSize: 11},
        formatter: name => compactSeriesName(name),
      } : {show: false},
      series: chartSeries.flatMap((model, index) => chartModelToSeries(model, xAxis, directLabels, palette[index % palette.length])),
    };
  }

  function chartPalette() {
    return ["#21c785", "#d9d4c7", "#91a58f", "#c96d5d", "#56aaa0", "#d4a62a", "#638bc2", "#b981b6", "#c47a43", "#8e81bd", "#6faa6e", "#cdd5c9"];
  }

  function chartXAxis(axis) {
    const xAxis = {
      type: axis.type === "category" ? "category" : axis.type === "number" ? "value" : "time",
      axisLabel: {
        color: "#7b8378",
        hideOverlap: true,
        showMaxLabel: true,
        margin: 12,
        fontSize: 11,
        formatter: value => formatChartAxisTick(value, axis),
      },
      axisLine: {show: false},
      axisTick: {show: false},
      splitLine: {show: false},
    };
    if (axis.type === "category") {
      xAxis.data = axis.domain.map(point => point.value);
    }
    return xAxis;
  }

  function calculatedSeries(card, series) {
    const resp = calculatedResponse(card, series);
    if (!resp) return series || [];
    return [{
      name: card.title || "value",
      query: (series || []).map(s => s.query).join("\n/\n"),
      response: resp,
    }];
  }

  function calculatedResponse(card, series) {
    if (optionString(card, "calculate") !== "ratio") return null;
    if (!series || series.length < 2) return null;
    const numerator = series[0].response;
    const denominator = series[1].response;
    if (!numerator || !denominator) return null;
    return ratioResponse(card, numerator, denominator);
  }

  function ratioResponse(card, numerator, denominator) {
    const xCol = ratioAxisColumn(card, numerator);
    const nCol = valueColumn(numerator, xCol || "", optionString(card, "numerator_y"));
    const dCol = valueColumn(denominator, ratioAxisColumn(card, denominator) || "", optionString(card, "denominator_y"));
    if (!xCol) {
      const n = Number(((numerator.rows || [])[0] || {})[nCol]);
      const d = Number(((denominator.rows || [])[0] || {})[dCol]);
      return {
        columns: ["value"],
        rows: [{value: d ? n / d : null}],
        mode: "formula",
      };
    }
    const denomX = ratioAxisColumn(card, denominator) || xCol;
    const denomByX = new Map();
    for (const row of denominator.rows || []) {
      denomByX.set(String(row[denomX]), Number(row[dCol]));
    }
    const rows = [];
    for (const row of numerator.rows || []) {
      const key = String(row[xCol]);
      const n = Number(row[nCol]);
      const d = denomByX.get(key);
      rows.push({[xCol]: row[xCol], value: d ? n / d : null});
    }
    return {
      columns: [xCol, "value"],
      rows: rows,
      mode: "formula",
    };
  }

  function ratioAxisColumn(card, resp) {
    const selected = resolveColumn(resp, optionString(card, "x"));
    if (selected) return selected;
    return (resp.columns || []).find(col => !isMetricColumn(col)) || "";
  }

  function responseToChartSeries(series, card, lineLike, areaLike) {
    const resp = series.response || {columns: [], rows: []};
    const cols = resp.columns || [];
    const rows = resp.rows || [];
    if (cols.length === 0) return [];
    const xCol = axisColumn(resp, optionString(card, "x"));
    const yCol = valueColumn(resp, xCol, optionString(card, "y"));
    const seriesCol = resolveColumn(resp, optionString(card, "series"));
    const groupCols = seriesCol
      ? [seriesCol]
      : cols.filter(col => col !== xCol && col !== yCol && !isMetricColumn(col) && rows.some(row => row[col] !== null && row[col] !== undefined && row[col] !== ""));
    if (groupCols.length === 0) {
      return [rowsToChartSeries(series.name, rows, xCol, yCol, lineLike, areaLike)];
    }
    const groups = new Map();
    for (const row of rows) {
      const key = groupCols.map(col => formatValue(row[col], col)).join(" / ");
      if (!groups.has(key)) groups.set(key, []);
      groups.get(key).push(row);
    }
    return [...groups.entries()].map(([key, groupRows]) => {
      const name = series.name && series.name !== key ? series.name + " · " + key : key;
      return rowsToChartSeries(name, groupRows, xCol, yCol, lineLike, areaLike);
    });
  }

  function rowsToChartSeries(name, rows, xCol, yCol, lineLike, areaLike) {
    const sorted = sortRowsForAxis(rows, xCol);
    const points = sorted.map(r => chartPoint(r, xCol, yCol));
    const plotted = lineLike ? markPartialBucketPoints(points, xCol) : points;
    return {
      xCol: xCol,
      name: name,
      type: lineLike ? "line" : "bar",
      areaStyle: areaLike ? {} : undefined,
      showSymbol: plotted.length <= 80,
      points: plotted,
    };
  }

  function markPartialBucketPoints(points, xCol) {
    const bucket = timeBucketGranularity(xCol);
    if (!bucket) return points;
    const hasCompletePoint = points.some(point => !isActiveTimeBucket(point.raw, bucket));
    if (!hasCompletePoint) return points;
    return points.map(point => ({...point, partial: isActiveTimeBucket(point.raw, bucket)}));
  }

  function timeBucketGranularity(column) {
    const name = String(column || "");
    if (/(^|_)hour(_|$)/i.test(name)) return "hour";
    if (/(^|_)day(_|$)|(^|_)date(_|$)/i.test(name)) return "day";
    if (/(^|_)week(_|$)/i.test(name)) return "week";
    if (/(^|_)month(_|$)/i.test(name)) return "month";
    return "";
  }

  function isActiveTimeBucket(value, bucket) {
    const start = parseTime(value);
    if (!start) return false;
    const end = new Date(start.getTime());
    if (bucket === "hour") end.setUTCHours(end.getUTCHours() + 1);
    if (bucket === "day") end.setUTCDate(end.getUTCDate() + 1);
    if (bucket === "week") end.setUTCDate(end.getUTCDate() + 7);
    if (bucket === "month") end.setUTCMonth(end.getUTCMonth() + 1);
    const now = new Date();
    return now >= start && now < end;
  }

  function chartPoint(row, xCol, yCol) {
    const raw = row[xCol];
    const value = Number(row[yCol]);
    return {
      raw: raw,
      label: formatAxisValue(raw, xCol),
      value: Number.isFinite(value) ? value : null,
    };
  }

  function chartAxisModel(series) {
    const points = (series || []).flatMap(s => s.points || []);
    const type = chartAxisType(points);
    const domain = chartAxisDomain(points, type);
    return {
      type: type,
      column: chartAxisColumn(series),
      domain: domain,
      labels: Object.fromEntries(domain.map(point => [String(point.value), point.label])),
    };
  }

  function chartAxisColumn(series) {
    const model = (series || []).find(s => s.xCol);
    return model ? model.xCol : "";
  }

  function chartAxisType(points) {
    const values = points.map(point => point.raw).filter(value => value !== null && value !== undefined && value !== "");
    if (values.length === 0) return "category";
    if (values.every(value => parseTime(value))) return "time";
    if (values.every(value => {
      const n = Number(value);
      return Number.isFinite(n);
    })) {
      return "number";
    }
    return "category";
  }

  function chartAxisDomain(points, axisType) {
    const byKey = new Map();
    let order = 0;
    for (const point of points || []) {
      const domainPoint = chartDomainPoint(point.raw, axisType, point.label);
      if (!domainPoint || byKey.has(domainPoint.key)) continue;
      domainPoint.order = order++;
      byKey.set(domainPoint.key, domainPoint);
    }
    const domain = [...byKey.values()];
    if (axisType === "time" || axisType === "number") {
      return domain.sort((a, b) => a.sort - b.sort || a.order - b.order);
    }
    return domain.sort((a, b) => a.order - b.order);
  }

  function chartDomainPoint(raw, axisType, label) {
    if (axisType === "time") {
      const date = parseTime(raw);
      if (!date) return null;
      const value = date.getTime();
      return {key: "t:" + value, value: value, label: label, sort: value};
    }
    if (axisType === "number") {
      const value = Number(raw);
      if (!Number.isFinite(value)) return null;
      return {key: "n:" + value, value: value, label: formatValue(value, ""), sort: value};
    }
    const value = raw === null || raw === undefined ? "" : String(raw);
    return {key: "c:" + value, value: value, label: label || value, sort: 0};
  }

  function chartModelToSeries(model, axis, directLabels, color) {
    const values = new Map();
    for (const point of model.points || []) {
      const domainPoint = chartDomainPoint(point.raw, axis.type, point.label);
      if (domainPoint) values.set(domainPoint.key, point);
    }
    const completeData = axis.domain.map(point => {
      const value = values.get(point.key);
      return [point.value, value && !value.partial ? value.value : null];
    });
    const base = {
      name: model.name,
      type: model.type,
      areaStyle: model.areaStyle,
      showSymbol: false,
      symbol: "none",
      symbolSize: 0,
      itemStyle: {color: color},
      lineStyle: {color: color, width: 1.45},
      connectNulls: false,
      endLabel: directLabels ? {
        show: true,
        formatter: params => compactSeriesName(params.seriesName),
        color: "#aeb7aa",
        fontSize: 11,
        distance: 8,
      } : undefined,
      labelLayout: directLabels ? {moveOverlap: "shiftY"} : undefined,
      emphasis: {focus: "series", lineStyle: {width: 2.2}},
      data: completeData,
    };
    const partialIndex = axis.domain.findIndex(point => {
      const value = values.get(point.key);
      return value && value.partial;
    });
    if (partialIndex < 0) return [base];

    const partialData = axis.domain.map(point => [point.value, null]);
    let previousIndex = partialIndex - 1;
    while (previousIndex >= 0 && completeData[previousIndex][1] === null) previousIndex--;
    if (previousIndex >= 0) {
      partialData[previousIndex] = {
        value: completeData[previousIndex],
        partialBridge: true,
      };
    }
    const partialPoint = values.get(axis.domain[partialIndex].key);
    partialData[partialIndex] = {
      value: [axis.domain[partialIndex].value, partialPoint.value],
      partial: true,
    };
    const partial = {
      name: model.name,
      type: "line",
      areaStyle: undefined,
      showSymbol: false,
      symbol: "none",
      symbolSize: 0,
      itemStyle: {color: color, opacity: .7},
      lineStyle: {color: color, width: 1.45, type: "dashed", opacity: .7},
      connectNulls: false,
      emphasis: {focus: "series", lineStyle: {width: 2.2, opacity: 1}},
      data: partialData,
      z: 3,
    };
    return [base, partial];
  }

  function compactSeriesName(name) {
    const raw = String(name || "");
    const parts = raw.split(" · ");
    const label = parts[parts.length - 1] || raw;
    return label.length > 34 ? label.slice(0, 31) + "..." : label;
  }

  function pieOption(series, card) {
    const resp = calculatedResponse(card, series) || firstResponse(series);
    const cols = resp.columns || [];
    const rows = resp.rows || [];
    const nameCol = axisColumn(resp, optionString(card, "x") || optionString(card, "series"));
    const valueCol = valueColumn(resp, nameCol, optionString(card, "y"));
    return {
      backgroundColor: "#000",
      color: ["#00ff88", "#ffffff", "#7a8a7a", "#ff6b6b", "#1d2a20"],
      tooltip: chartTooltip("item"),
      series: [{type: "pie", radius: "68%", data: rows.map(r => ({name: formatValue(r[nameCol], nameCol), value: Number(r[valueCol]) || 0}))}],
    };
  }

  // funnelReached counts who reached at least each step. A funnel answers with each
  // user's furthest step, so whoever got further is added to the steps before it.
  function funnelReached(resp) {
    const steps = (resp.metadata && resp.metadata.funnel_steps) || [];
    const groupCols = (resp.columns || []).filter(col => col !== "level" && col !== "users");
    const groups = new Map();
    for (const row of resp.rows || []) {
      const name = groupCols.map(col => formatValue(row[col], col) || "none").join(" / ");
      if (!groups.has(name)) groups.set(name, steps.map(() => 0));
      groups.get(name).forEach((_, i, reached) => {
        if (i < Number(row.level)) reached[i] += Number(row.users) || 0;
      });
    }
    return {steps: steps, groups: [...groups].map(([name, reached]) => ({name, reached})).sort((a, b) => b.reached[0] - a.reached[0])};
  }

  function funnelOption(series, card) {
    const resp = firstResponse(series);
    const funnel = funnelReached(resp);
    if (funnel.steps.length && funnel.groups.some(group => group.name)) return funnelGroupsOption(funnel);
    const rows = resp.rows || [];
    const nameCol = axisColumn(resp, optionString(card, "x"));
    const valueCol = valueColumn(resp, nameCol, optionString(card, "y"));
    const reached = funnel.groups.length ? funnel.groups[0].reached : [];
    const data = funnel.steps.length
      ? funnel.steps.map((step, i) => ({name: step, value: reached[i] || 0}))
      : rows.map(r => ({name: formatValue(r[nameCol], nameCol), value: Number(r[valueCol]) || 0}));
    return {
      backgroundColor: "#000",
      color: ["#00ff88", "#ffffff", "#7a8a7a", "#ff6b6b"],
      tooltip: chartTooltip("item"),
      series: [{type: "funnel", sort: funnel.steps.length ? "none" : "descending", left: "4%", top: 10, bottom: 10, width: "56%", label: {color: "#fff", formatter: point => funnelLabel(point, data[0].value)}, data: data}],
    };
  }

  function funnelLabel(point, first) {
    const share = first ? " (" + Math.round(100 * point.value / first) + "%)" : "";
    return compactSeriesName(point.name) + "\n" + formatValue(point.value, "") + share;
  }

  // A user can be in more than one group, so the groups stand side by side.
  function funnelGroupsOption(funnel) {
    const most = 8;
    const groups = funnel.groups.slice(0, most);
    const rest = funnel.groups.slice(most);
    if (rest.length) {
      groups.push({name: rest.length + " more", reached: funnel.steps.map((_, i) => rest.reduce((sum, group) => sum + group.reached[i], 0))});
    }
    return {
      backgroundColor: "transparent",
      color: chartPalette(),
      tooltip: chartTooltip("axis", {type: "category", labels: {}}),
      grid: {left: 8, right: 30, top: 12, bottom: 42, containLabel: true},
      xAxis: {type: "category", data: funnel.steps, axisLabel: {color: "#7b8378", fontSize: 11, interval: funnel.steps.length > 6 ? "auto" : 0, width: 90, overflow: "truncate"}, axisLine: {show: false}, axisTick: {show: false}},
      yAxis: {type: "value", axisLabel: {color: "#7b8378", fontSize: 11}, splitLine: {lineStyle: {color: "#182019"}}},
      legend: {type: "scroll", bottom: 2, itemWidth: 10, itemHeight: 10, textStyle: {color: "#7b8378", fontSize: 11}, formatter: name => compactSeriesName(name)},
      series: groups.map(group => ({type: "bar", name: group.name, data: group.reached, barMaxWidth: 36})),
    };
  }

  function renderDebug(card, series) {
    const details = document.createElement("details");
    details.className = "debug";
    const summary = document.createElement("summary");
    summary.textContent = "query";
    const resp = firstResponse(series);
    const pre = document.createElement("pre");
    pre.textContent = JSON.stringify({
      bindings: chartBindings(card, resp),
      columns: resp.columns || [],
      rows: (resp.rows || []).length,
      series: (series || []).map(s => ({name: s.name, query: s.query, error: s.error || ""})),
    }, null, 2);
    details.append(summary, pre);
    return details;
  }

  function chartBindings(card, resp) {
    if (!resp || !(resp.columns || []).length) return {};
    const x = axisColumn(resp, optionString(card, "x"));
    const y = valueColumn(resp, x, optionString(card, "y"));
    const series = resolveColumn(resp, optionString(card, "series"));
    return {
      x: x || "",
      y: y || "",
      series: series || "",
    };
  }

  function chartTooltip(trigger, axis) {
    const tooltip = {
      trigger: trigger,
      appendToBody: true,
      confine: false,
      backgroundColor: "rgba(5, 6, 4, .94)",
      borderColor: "#2a332b",
      borderWidth: 1,
      padding: [7, 9],
      textStyle: {
        color: "#d9d4c7",
        fontFamily: "JetBrains Mono, Fira Code, Courier New, monospace",
        fontSize: 11,
      },
      axisPointer: {
        type: "line",
        lineStyle: {color: "#667060", width: 1, type: "solid", opacity: .5},
      },
      extraCssText: "z-index:9999;box-shadow:none;border-radius:0;line-height:1.35;",
    };
    if (trigger === "axis" && axis) {
      tooltip.formatter = params => {
        const items = Array.isArray(params) ? params : [params];
        if (items.length === 0) return "";
        const firstValue = Array.isArray(items[0].value) ? items[0].value[0] : items[0].axisValue;
        const title = formatChartAxisTick(firstValue, axis);
        const rows = items
          .filter(item => !(item.data && item.data.partialBridge))
          .map(item => {
            const value = Array.isArray(item.value) ? item.value[1] : item.value;
            const numeric = Number(value);
            return {
              color: item.color || "#d9d4c7",
              name: compactSeriesName(item.seriesName || ""),
              partial: !!(item.data && item.data.partial),
              value: value,
              sort: Number.isFinite(numeric) ? numeric : -Infinity,
            };
          })
          .filter(item => item.value !== null && item.value !== undefined && item.value !== "");
        const partialBucket = rows.some(item => item.partial);
        rows.sort((a, b) => b.sort - a.sort);
        const visible = rows.slice(0, 7);
        const hidden = rows.length - visible.length;
        const lines = [
          '<div style="color:#9aa394;margin-bottom:5px;">' + escapeHTML(title) + (partialBucket ? ' <span style="color:#d4a62a;">· partial</span>' : "") + "</div>",
          ...visible.map(item => (
            '<div style="display:grid;grid-template-columns:18px minmax(0,1fr) auto;gap:8px;align-items:baseline;min-width:220px;max-width:360px;">' +
            '<span style="width:14px;height:2px;background:' + escapeHTML(item.color) + ';display:inline-block;"></span>' +
            '<span style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap;">' + escapeHTML(item.name) + "</span>" +
            '<span style="color:#f0eadf;">' + escapeHTML(formatValue(item.value, "")) + "</span>" +
            "</div>"
          )),
        ];
        if (hidden > 0) {
          lines.push('<div style="color:#6f776c;margin-top:4px;">+' + hidden + " more</div>");
        }
        return lines.join("");
      };
    }
    return tooltip;
  }

  function formatChartAxisTick(value, axis) {
    if (axis.type === "time") {
      const n = Number(value);
      if (Number.isFinite(n)) return formatDate(new Date(n), axis.column, false);
    }
    if (axis.type === "number") return formatValue(Number(value), "");
    return axis.labels[String(value)] || String(value || "");
  }

  function escapeHTML(value) {
    return String(value).replace(/[&<>"']/g, char => ({
      "&": "&amp;",
      "<": "&lt;",
      ">": "&gt;",
      '"': "&quot;",
      "'": "&#39;",
    }[char]));
  }

  function openEditor() {
    el.raw.value = state.raw;
    el.drawer.hidden = false;
  }

  async function saveEditor() {
    el.saveStatus.textContent = "saving";
    const res = await fetch("/api/dashboard?id=" + encodeURIComponent(state.dashboardID), {
      method: "PUT",
      headers: {
        "Content-Type": "application/json",
        "X-WireLog-Dashboard-Token": payload.session_token,
      },
      body: JSON.stringify({raw: el.raw.value, etag: state.etag}),
    });
    if (!res.ok) {
      el.saveStatus.textContent = await res.text();
      return;
    }
    const data = await res.json();
    state.etag = data.etag;
    state.raw = el.raw.value;
    await loadLocal(state.dashboardID);
    await runVisible({force: true});
    el.saveStatus.textContent = "saved";
  }

  function initialTimezone(dashboard) {
    return localStorage.getItem("wirelog.dashboard.timezone") || browserTimezone() || (dashboard && dashboard.timezone) || "UTC";
  }

  function browserTimezone() {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  }

  function timezoneOptions() {
    const local = browserTimezone();
    return [local, "UTC", "America/New_York", "America/Los_Angeles", "Europe/London", "Europe/Berlin", "Asia/Tokyo"].filter((zone, index, all) => all.indexOf(zone) === index);
  }

  function sortRowsForAxis(rows, column) {
    const copy = rows.slice();
    const type = axisValueType(copy.map(row => row[column]), column);
    if (type === "number") {
      return copy.sort((a, b) => Number(a[column]) - Number(b[column]));
    }
    if (type === "time") {
      return copy.sort((a, b) => timeValue(a[column]) - timeValue(b[column]));
    }
    return copy;
  }

  function axisValueType(values, column) {
    const present = values.filter(value => value !== null && value !== undefined && value !== "");
    if (present.length === 0) return "string";
    if (present.every(value => typeof value === "number" || (typeof value === "string" && value.trim() !== "" && Number.isFinite(Number(value))))) {
      return "number";
    }
    if (isTimeColumn(column) || present.every(value => isTimeLike(value))) {
      return "time";
    }
    return "string";
  }

  function formatAxisValue(value, column) {
    if (value === null || value === undefined) return "";
    if (isTimeColumn(column) || isTimeLike(value)) return formatTime(value, column);
    return String(value);
  }

  function displayColumnName(column) {
    const text = String(column || "");
    const eventProp = text.match(/^arrayElement\(event_properties, '([^']+)'\)$/);
    if (eventProp) return eventProp[1];
    const userProp = text.match(/^arrayElement\(user_properties, '([^']+)'\)$/);
    if (userProp) return "user_" + userProp[1];
    if (text.startsWith("event_properties_")) return text.slice("event_properties_".length);
    return text;
  }

  function formatValue(value, column) {
    if (value === null || value === undefined) return "";
    if (isTimeColumn(column) || isTimeLike(value)) return formatTime(value, column);
    if (typeof value === "number") return new Intl.NumberFormat().format(value);
    if (typeof value === "object") return JSON.stringify(value);
    return String(value);
  }

  function isTimeColumn(column) {
    return /(^|_)(time|date|day|hour|week|month|seen|created|updated|started|ended)(_|$)/i.test(column || "");
  }

  function isTimeLike(value) {
    return typeof value === "string" && /^\d{4}-\d{2}-\d{2}(?:[ T]\d{2}:\d{2}(?::\d{2}(?:\.\d+)?)?(?:Z|[+-]\d{2}:?\d{2})?)?$/.test(value);
  }

  function timeValue(value) {
    const date = parseTime(value);
    return date ? date.getTime() : 0;
  }

  function parseTime(value) {
    if (!isTimeLike(value)) return null;
    const text = String(value);
    const dateOnly = /^\d{4}-\d{2}-\d{2}$/.test(text);
    const parsed = Date.parse(dateOnly ? text + "T00:00:00Z" : text);
    if (Number.isNaN(parsed)) return null;
    return new Date(parsed);
  }

  function formatTime(value, column) {
    const date = parseTime(value);
    if (!date) return String(value);
    const text = String(value);
    const dateOnly = /^\d{4}-\d{2}-\d{2}$/.test(text);
    return formatDate(date, column, dateOnly);
  }

  function formatDate(date, column, dateOnly) {
    const dateBucket = /(^|_)(date|day|week|month)(_|$)/i.test(column || "");
    const hourBucket = /(^|_)hour(_|$)/i.test(column || "");
    const timeZone = dateBucket && !hourBucket ? "UTC" : state.timezone;
    const opts = (dateOnly || dateBucket) && !hourBucket
      ? {month: "short", day: "numeric", timeZone: timeZone}
      : {month: "short", day: "numeric", hour: "numeric", minute: "2-digit", timeZone: timeZone};
    return new Intl.DateTimeFormat(undefined, opts).format(date);
  }

  function meta(text) {
    const div = document.createElement("div");
    div.className = "meta";
    div.textContent = text;
    return div;
  }

  function error(text) {
    const div = document.createElement("div");
    div.className = "error";
    div.textContent = text;
    return div;
  }

  function setStatus(text) {
    el.status.textContent = text;
  }

  function trimSlash(s) {
    return (s || "").replace(/\/+$/, "");
  }
})();
