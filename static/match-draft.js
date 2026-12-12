(() => {
  let panel = document.querySelector("[data-draft-live]");
  if (!panel) return;

  const networkStatus = document.querySelector("[data-draft-connection]");
  let etag = "";
  let pollRequest;
  let submitting = false;
  let dismissedTurn = "";

  const toast = document.querySelector("[data-turn-toast]");
  const baseTitle = document.title;
  let previousTurn = "";
  let previousPhase = "";
  let hideToast;
  let serverOffset = 0;
  let pendingScroll = false;
  toast?.querySelector("button").addEventListener("click", () => { toast.hidden = true; });

  function tick() {
    const clock = panel.querySelector("[data-clock]");
    if (!clock) return;
    const seconds = Math.max(0, Math.ceil((Number(clock.dataset.clock)*1000 - Date.now() - serverOffset)/1000));
    clock.querySelector("output").textContent = Math.floor(seconds/60) + ":" + String(seconds%60).padStart(2, "0");
    clock.classList.toggle("urgent", seconds <= 5);
  }

  function guideTurn() {
    const turn = panel.querySelector("[data-turn-key]");
    const key = turn?.dataset.turnKey || "";
    const civs = panel.querySelector("#draft-civilizations");
    const phase = civs ? "civs" : "maps";
    if (phase === "civs" && phase !== previousPhase) pendingScroll = true;
    if (phase === "maps") pendingScroll = false;
    previousPhase = phase;
    if (pendingScroll && !document.hidden) {
      pendingScroll = false;
      requestAnimationFrame(() => {
        const target = panel.querySelector("#draft-civilizations");
        target?.focus({preventScroll:true});
        target?.scrollIntoView({block:"start",behavior:"instant"});
      });
    }
    const label = turn?.querySelector("h2")?.textContent;
    document.title = label ? label + " · " + baseTitle : baseTitle;
    if (key && key !== previousTurn && !civs && !document.hidden) {
      requestAnimationFrame(() => {
        const first=panel.querySelector('.draft-map-tile:enabled');
        if (first && (first.getBoundingClientRect().bottom > innerHeight - 60 || first.getBoundingClientRect().top < 152)) {
          first.scrollIntoView({block:'center',behavior:'instant'});
        }
      });
    }
    if (key !== previousTurn && toast) {
      clearTimeout(hideToast);
      toast.hidden = !key;
      if (key) {
        toast.querySelector("[role=status]").textContent = turn.querySelector("p").textContent;
        hideToast = setTimeout(() => { toast.hidden = true; }, 3500);
      }
    }
    previousTurn = key;
    tick();
  }

  function preparePanel() {
    const clock=panel.querySelector('[data-clock]');
    if (clock && toast) clock.append(toast);
    else if (toast) panel.after(toast);
    for (const field of panel.querySelectorAll("[data-copy-field] input")) {
      if (field.hasAttribute("data-draft-invite")) field.value = new URL(field.value, location.origin).href;
      field.addEventListener("focus", () => field.select());
    }
    for (const button of panel.querySelectorAll("[data-copy-button], [data-draft-dismiss]")) {
      button.hidden = false;
    }
    const turn = panel.querySelector("[data-turn-key]");
    if (turn && turn.dataset.turnKey === dismissedTurn) turn.hidden = true;
  }

  document.addEventListener("click", async event => {
    const control = event.target.closest("[data-copy-button], [data-draft-dismiss]");
    if (!control || !panel.contains(control)) return;
    if (control.hasAttribute("data-draft-dismiss")) {
      const turn = control.closest("[data-turn-key]");
      dismissedTurn = turn.dataset.turnKey;
      const actions = document.querySelector(turn.querySelector("a")?.hash || ".draft-arena-head");
      turn.hidden = true;
      actions?.focus({ preventScroll: true });
      return;
    }
    const wrapper = control.closest("[data-copy-field]");
    const field = wrapper.querySelector("input");
    const status = wrapper.querySelector("[data-copy-status]");
    try {
      await navigator.clipboard.writeText(field.value);
      status.textContent = control.dataset.copied;
    } catch {
      field.focus();
      status.textContent = control.dataset.copyFailed;
    }
  });

  function liveURL() {
    const endpoint = new URL(panel.dataset.draftUrl, location.origin);
    endpoint.searchParams.set("live", "1");
    return endpoint;
  }

  async function applyResponse(response, updateTag) {
    if (response.type === "opaqueredirect") {
      location.assign(panel.dataset.draftUrl);
      return;
    }
    const stamp = Date.parse(response.headers.get("Date"));
    if (Number.isFinite(stamp)) serverOffset = stamp + 500 - Date.now();
    if (response.status === 304) {
      networkStatus.hidden = true;
      return;
    }
    const parsed = new DOMParser().parseFromString(await response.text(), "text/html");
    if (updateTag && submitting) return;
    const updated = parsed.querySelector("[data-draft-live]");
    if (!updated) throw new Error("Missing draft update");

    const active = panel.contains(document.activeElement) ? document.activeElement : null;
    const openShare = panel.querySelector("[data-share-panel][open]")?.dataset.sharePanel;
    const replacement = document.importNode(updated, true);
    panel.replaceWith(replacement);
    panel = replacement;
    if (openShare && panel.querySelector("[data-share-panel]")) panel.querySelector("[data-share-panel]").open = true;
    preparePanel();

    if (active?.matches("button")) {
      const match = [...panel.querySelectorAll("button:not(:disabled)")].find(
        button => button.name === active.name && button.value === active.value && active.name
      );
      if (match) match.focus({ preventScroll: true });
      else if (active.name === "choice" || active.value === "join" || active.value === "ready") {
        panel.querySelector("[data-turn-key]:not([hidden]) a, [data-lobby-heading], [data-copy-button]:not([hidden]), .draft-arena-head a")?.focus({ preventScroll: true });
      }
    } else if (active?.matches("[data-draft-invite]")) {
      [...panel.querySelectorAll("[data-draft-invite]")].find(field => field.ariaLabel === active.ariaLabel)?.focus({ preventScroll: true });
    }
    guideTurn();
    etag = updateTag ? response.headers.get("ETag") || "" : "";
    networkStatus.hidden = true;
  }

  async function refresh() {
    if (pollRequest || submitting || document.hidden || !panel.hasAttribute("data-draft-poll")) return;
    const current = new AbortController();
    pollRequest = current;
    try {
      const response = await fetch(liveURL(), {
        cache: "no-store",
        redirect: "manual",
        headers: etag ? { "If-None-Match": etag } : {},
        signal: current.signal,
      });
      if (!current.signal.aborted) await applyResponse(response, true);
    } catch (error) {
      if (error.name !== "AbortError") networkStatus.hidden = false;
    } finally {
      if (pollRequest === current) pollRequest = undefined;
    }
  }

  document.addEventListener("submit", async event => {
    const form = event.target;
    if (!(form instanceof HTMLFormElement) || !panel.contains(form) || form.method !== "post") return;
    event.preventDefault();
    if (submitting) return;
    submitting = true;
    pollRequest?.abort();
    const fields = new FormData(form);
    const button = event.submitter;
    if (button?.name) fields.append(button.name, button.value);
    form.setAttribute("aria-busy", "true");
    if (button) button.disabled = true;
    try {
      const response = await fetch(liveURL(), {
        method: "POST",
        body: new URLSearchParams(fields),
        cache: "no-store",
        redirect: "manual",
      });
      await applyResponse(response, false);
    } catch {
      networkStatus.hidden = false;
    } finally {
      form.removeAttribute("aria-busy");
      if (button?.isConnected) button.disabled = false;
      submitting = false;
    }
  });

  preparePanel();
  guideTurn();
  window.setInterval(tick, 250);
  window.setInterval(refresh, 1000);
  document.addEventListener("visibilitychange", refresh);
})();
