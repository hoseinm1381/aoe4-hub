(() => {
  const notices = document.querySelector("[data-player-reset-notices]");
  if (!notices) return;

  let pending = false;
  async function refreshNotices() {
    if (pending || document.hidden) return;
    pending = true;
    try {
      const response = await fetch("/player?fragment=draft-resets", { cache: "no-store", redirect: "manual" });
      if (!response.ok) return;
      const html = (await response.text()).trim();
      if (notices.innerHTML.trim() === html) return;
      const focusedLink = notices.contains(document.activeElement) ? document.activeElement.getAttribute("href") : null;
      notices.innerHTML = html;
      if (focusedLink) {
        const link = [...notices.querySelectorAll("a")].find(anchor => anchor.getAttribute("href") === focusedLink);
        (link || document.querySelector(".player-dashboard-nav [aria-current]"))?.focus({ preventScroll: true });
      }
    } catch {
      // Keep the last successful list during brief disconnections.
    } finally {
      pending = false;
    }
  }

  window.setInterval(refreshNotices, 6000);
  document.addEventListener("visibilitychange", refreshNotices);
})();
