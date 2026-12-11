(() => {
  const notices = document.querySelector("[data-player-reset-notices]");
  if (!notices) return;

  const search = document.querySelector("[data-fixture-search]");
  if (search) {
    const input = search.querySelector("input");
    const count = search.querySelector("output");
    const cards = [...document.querySelectorAll(".match-panel")];
    const divider = document.querySelector(".match-list-divider");
    const normalize = value => value.normalize("NFKC").toLocaleLowerCase().replace(/ي/g,"ی").replace(/ك/g,"ک").trim();
    const names = cards.map(card => normalize(card.querySelector("header").textContent));
    function filterMatches() {
      const term = normalize(input.value);
      let visible = 0;
      cards.forEach((card, index) => {
        card.hidden = !names[index].includes(term);
        if (!card.hidden) visible++;
      });
      if (divider) divider.hidden = !cards.some(card => !card.hidden && (divider.compareDocumentPosition(card) & Node.DOCUMENT_POSITION_FOLLOWING));
      count.textContent = count.dataset.label + " · " + visible + " / " + cards.length;
    }
    input.addEventListener("input",filterMatches);
    search.hidden = false;
    filterMatches();
  }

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

  refreshNotices();
  window.setInterval(refreshNotices, document.body.classList.contains("player-dashboard-page") ? 6000 : 15000);
  document.addEventListener("visibilitychange", refreshNotices);
})();
