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
      search.querySelector("[data-no-fixtures]").hidden = visible > 0;
      count.dir="auto";
      count.textContent = count.dataset.label + " · " + "\u2066" + visible + " / " + cards.length + "\u2069";
    }
    input.addEventListener("input",filterMatches);
    search.querySelector("button").onclick = () => { input.value = ""; filterMatches(); input.focus(); };
    search.hidden = false;
    filterMatches();
  }

  let pending = false;
  let previous = null;
  const dirty = new WeakSet();
  document.addEventListener("input", e => {
    const card = e.target.closest(".match-panel");
    if (card) dirty.add(card);
  });
  async function refreshReports() {
    const targets = [...notices.querySelectorAll('a[href*="result="]')].map(a =>
      document.getElementById(new URL(a.href).hash.slice(1))).filter(card =>
        card && card.dataset.resultState !== "waiting_confirmation" && !dirty.has(card));
    if (!targets.length) return;
    const response = await fetch(location.href, {cache:"no-store",redirect:"manual"});
    if (!response.ok) return;
    const fresh = new DOMParser().parseFromString(await response.text(), "text/html");
    for (const card of targets) {
      const updated = fresh.getElementById(card.id);
      if (updated && !dirty.has(card) && !card.contains(document.activeElement)) {
        card.replaceChildren(...updated.childNodes);
        card.dataset.resultState = updated.dataset.resultState;
      }
    }
  }
  async function refreshNotices() {
    if (pending || document.hidden) return;
    pending = true;
    try {
      const response = await fetch("/player?fragment=draft-resets", { cache: "no-store", redirect: "manual" });
      if (!response.ok) return;
      const html = (await response.text()).trim();
      if (previous === html && !html.includes("result=")) return;
      if (previous === html) return await refreshReports();
      previous = html;
      const focusedLink = notices.contains(document.activeElement) ? document.activeElement.getAttribute("href") : null;
      notices.innerHTML = html;
      await refreshReports();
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
  window.setInterval(refreshNotices, document.body.classList.contains("player-dashboard-page") ? 3500 : 8000);
  document.addEventListener("visibilitychange", refreshNotices);
})();
