(() => {
  let panel = document.querySelector("[data-draft-live]");
  if (!panel) return;

  const networkStatus = document.querySelector("[data-draft-connection]");
  let etag = "";
  let pollRequest;
  let submitting = false;

  function prepareInvite() {
    const field = panel.querySelector("[data-draft-invite]");
    if (field) {
      field.value = new URL(field.value, location.origin).href;
      field.addEventListener("focus", () => field.select());
    }
  }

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
    if (response.status === 304) {
      networkStatus.hidden = true;
      return;
    }
    const parsed = new DOMParser().parseFromString(await response.text(), "text/html");
    if (updateTag && submitting) return;
    const updated = parsed.querySelector("[data-draft-live]");
    if (!updated) throw new Error("Missing draft update");

    const active = panel.contains(document.activeElement) ? document.activeElement : null;
    const linkOpen = panel.querySelector(".draft-share")?.open;
    const replacement = document.importNode(updated, true);
    panel.replaceWith(replacement);
    panel = replacement;
    if (linkOpen && panel.querySelector(".draft-share")) panel.querySelector(".draft-share").open = true;
    prepareInvite();

    if (active?.matches("button")) {
      const match = [...panel.querySelectorAll("button:not(:disabled)")].find(
        button => button.name === active.name && button.value === active.value && active.name
      );
      match?.focus({ preventScroll: true });
    } else if (active?.matches("[data-draft-invite]")) {
      panel.querySelector("[data-draft-invite]")?.focus({ preventScroll: true });
    }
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

  prepareInvite();
  window.setInterval(refresh, 1500);
  document.addEventListener("visibilitychange", refresh);
})();
