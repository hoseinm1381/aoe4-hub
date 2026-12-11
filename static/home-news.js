(() => {
  const frame = document.querySelector("[data-news-frame]");
  if (!frame) return;
  const feed = frame.querySelector("[data-news-feed]");
  const slides = [...feed.querySelectorAll(".feed-card")];
  if (slides.length < 2) return;
  const controls = frame.querySelector("[data-news-controls]");
  const position = controls.querySelector("[data-news-position]");
  const toggle = controls.querySelector("[data-news-toggle]");
  const reducedMotion = matchMedia("(prefers-reduced-motion: reduce)");
  let index = 0;
  let paused = reducedMotion.matches;
  let scrollTimer;

  function show(next) {
    index = (next + slides.length) % slides.length;
    const start = slides[index].getBoundingClientRect();
    const viewport = feed.getBoundingClientRect();
    // Compare the inline-start edges so scrolling works in either reading direction.
    const shift = getComputedStyle(feed).direction === "rtl" ? start.right - viewport.right : start.left - viewport.left;
    feed.scrollBy({ left: shift, behavior: reducedMotion.matches ? "instant" : "smooth" });
    updatePosition();
  }

  function updatePosition() {
    position.textContent = `${index + 1} / ${slides.length}`;
  }

  function updateToggle() {
    toggle.textContent = paused ? toggle.dataset.resume : toggle.dataset.pause;
  }

  feed.addEventListener("scroll", () => {
    clearTimeout(scrollTimer);
    scrollTimer = setTimeout(() => {
      const offset = feed.getBoundingClientRect().left;
      index = slides.indexOf(slides.reduce((nearest, slide) =>
        Math.abs(slide.getBoundingClientRect().left - offset) < Math.abs(nearest.getBoundingClientRect().left - offset) ? slide : nearest
      ));
      updatePosition();
    }, 140);
  }, { passive: true });

  for (const button of controls.querySelectorAll("[data-news-step]")) {
    button.addEventListener("click", () => show(index + Number(button.dataset.newsStep)));
  }
  toggle.addEventListener("click", () => {
    paused = !paused;
    updateToggle();
  });
  reducedMotion.addEventListener("change", event => {
    paused = event.matches;
    updateToggle();
  });
  window.setInterval(() => {
    if (!paused && !document.hidden && !frame.matches(":hover, :focus-within")) show(index + 1);
  }, 7000);
  updateToggle();
  updatePosition();
  controls.hidden = false;
})();
