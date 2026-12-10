(() => {
  const invite = document.querySelector("[data-draft-invite]");
  if (invite) {
    invite.value = new URL(invite.value, location.origin).href;
    invite.addEventListener("focus", () => invite.select());
  }
  const draft = document.querySelector("[data-draft-watch]");
  if (!draft) return;
  const endpoint = new URL(draft.dataset.draftUrl, location.origin);
  endpoint.searchParams.set("state", "1");
  document.addEventListener("submit", () => window.clearInterval(timer), { once: true });
  let pending = false;
  const timer = window.setInterval(async () => {
    if (pending || document.hidden) return;
    pending = true;
    try {
      const response = await fetch(endpoint, { cache: "no-store", redirect: "error" });
      if (response.ok && (await response.text()) !== draft.dataset.draftWatch) {
        window.clearInterval(timer);
        location.reload();
      }
    } catch {
      // A brief outage leaves the current draft visible; the next poll retries.
    } finally {
      pending = false;
    }
  }, 3000);
})();
