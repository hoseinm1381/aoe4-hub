(() => {
  const frame = document.querySelector("[data-news-frame]");
  if (!frame) return;
  const feed = frame.querySelector("[data-news-feed]");
  const slides = [...feed.querySelectorAll(".feed-card")];
  const controls = frame.querySelector("[data-news-controls]");
  if (slides.length < 2 || !controls) return;
  const reducedMotion = matchMedia("(prefers-reduced-motion: reduce)");
  let index = 0;
  let paused = reducedMotion.matches;
  let scrollTimer;
  const tools=frame.parentElement.querySelector('.news-tools');
  const pause=tools.querySelector('button');
  const fa=document.documentElement.lang==='fa';
  function sync(){
    tools.querySelector('span').textContent=(index+1)+' / '+slides.length;
    pause.textContent=paused?(fa?'ادامه':'Play'):(fa?'توقف':'Pause');
  }
  tools.hidden=false;
  pause.onclick=()=>{paused=!paused;sync()};
  sync();

  function show(next) {
    index = (next + slides.length) % slides.length;
    const start = slides[index].getBoundingClientRect();
    const viewport = feed.getBoundingClientRect();
    const shift = getComputedStyle(feed).direction === "rtl" ? start.right - viewport.right : start.left - viewport.left;
    feed.scrollBy({ left: shift, behavior: reducedMotion.matches ? "instant" : "smooth" });
  }

  feed.addEventListener("scroll", () => {
    clearTimeout(scrollTimer);
    scrollTimer = setTimeout(() => {
      const offset = feed.getBoundingClientRect().left;
      index = slides.indexOf(slides.reduce((nearest, slide) =>
        Math.abs(slide.getBoundingClientRect().left - offset) < Math.abs(nearest.getBoundingClientRect().left - offset) ? slide : nearest
      ));
      sync();
    }, 140);
  }, { passive: true });

  for (const button of controls.querySelectorAll("[data-news-step]")) {
    button.addEventListener("click", () => show(index + Number(button.dataset.newsStep)));
  }
  reducedMotion.addEventListener("change", event => {
    paused = event.matches; sync();
  });
  window.setInterval(() => {
    if (!paused && !document.hidden && !frame.matches(":hover, :focus-within")) show(index + 1);
  }, 5000);
  controls.hidden = false;
})();
