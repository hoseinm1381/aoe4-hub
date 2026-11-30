// Prices are marginal. Each copy costs double the previous copy.
const nextDraftPrice = (base, copies) => base * 2 ** copies;
const draftSpend = (base, copies) => base * (2 ** copies - 1);
const boundedDraftNumber = (value, min, max) => Math.min(max, Math.max(min, Math.floor(Number(value) || 0)));

const draftForm = document.querySelector('[data-cart]');
if (draftForm) setupDraft(draftForm);

function setupDraft(form) {
  const fa = document.documentElement.lang === 'fa';
  const say = (en, persian) => fa ? persian : en;
  const number = new Intl.NumberFormat(fa ? 'fa-IR' : 'en');
  const $ = (name) => form.querySelector('[data-' + name + ']');
  const seed = $('seed'), custom = $('custom'), minimum = $('minimum');
  const search = $('civ-search'), tier = $('civ-tier'), shareStatus = $('copy-status');
  const copy = $('copy-lineup'), imageExport = $('share-lineup');
  const save = $('save'), saveLocal = $('save-draft'), loadLocal = $('load-draft');
  const balance = $('remaining'), mobile = $('mobile-tally');
  const cards = Array.from(form.querySelectorAll('[data-civ-card]'), (element) => {
    const input = element.querySelector('[data-cost]');
    return {
      element, input, name: element.dataset.name, display: element.dataset.displayName, tier: element.dataset.tier,
      flag: element.querySelector('[data-flag]').getAttribute('src'),
      base: Number(input.dataset.cost), qty: 0,
      less: element.querySelector('[data-copy="-1"]'), more: element.querySelector('[data-copy="1"]'),
      price: element.querySelector('[data-next-price]'), spent: element.querySelector('[data-card-spent]')
    };
  });
  const shop = {seed: seed.value, budget: 0, cap: 5, goal: 5, spent: 0, count: 0};
  const storageKey = 'aoe4.civ-shop.draft.v1';
  let lineup = [];
  let copyText = '';

  function limits() {
    const practice = seed.value === 'Custom';
    return {
      seed: seed.value,
      budget: practice ? boundedDraftNumber(custom.value, 1, 999) : Number(seed.selectedOptions[0].dataset.coins),
      cap: practice ? Infinity : 5,
      goal: practice ? boundedDraftNumber(minimum.value, 1, 250) : 5
    };
  }

  function maxCopies(card) {
    const available = shop.budget - shop.spent + draftSpend(card.base, card.qty);
    const availableSlots = shop.cap - shop.count + card.qty;
    return Math.max(0, Math.min(10, availableSlots, Math.floor(Math.log2(1 + Math.max(0, available) / card.base))));
  }

  function setQty(card, amount) {
    const next = boundedDraftNumber(amount, 0, maxCopies(card));
    shop.spent += draftSpend(card.base, next) - draftSpend(card.base, card.qty);
    shop.count += next - card.qty;
    card.qty = next;
    card.input.value = String(next);
    return next;
  }

  function filter() {
    const query = search.value.trim().toLowerCase();
    let visible = 0;
    for (const card of cards) {
      const matchesName = card.name.toLowerCase().includes(query) || card.display.toLowerCase().includes(query);
      card.element.hidden = !matchesName || (tier.value !== '' && tier.value !== card.tier);
      if (!card.element.hidden) visible++;
    }
    $('civ-empty').hidden = visible > 0;
  }

  function render() {
    const practice = shop.seed === 'Custom';
    const left = shop.budget - shop.spent;
    const slotsFull = shop.count >= shop.cap;
    $('custom-label').hidden = !practice;
    $('minimum-label').hidden = !practice;
    const meter = $('budget-meter');
    const low = left <= Math.max(2, Math.floor(shop.budget * 0.2));
    form.dataset.balance = left === 0 ? 'empty' : low ? 'low' : 'healthy';
    meter.max = shop.budget;
    meter.value = shop.spent;
    balance.textContent = number.format(left);
    $('mobile-balance').textContent = say(number.format(left) + ' coins left', number.format(left) + ' سکه باقی‌مانده');
    $('total').textContent = say(
      number.format(shop.count) + ' / ' + number.format(shop.goal) + ' picks · ' + number.format(shop.spent) + ' / ' + number.format(shop.budget) + ' coins used',
      number.format(shop.count) + ' از ' + number.format(shop.goal) + ' انتخاب · ' + number.format(shop.spent) + ' از ' + number.format(shop.budget) + ' سکه مصرف شد'
    );
    lineup = [];
    for (const card of cards) {
      const price = nextDraftPrice(card.base, card.qty);
      const canAdd = card.qty < 10 && !slotsFull && price <= left;
      card.element.classList.toggle('has-picks', card.qty > 0);
      card.element.dataset.affordable = String(canAdd);
      card.more.disabled = !canAdd;
      card.less.disabled = card.qty === 0;
      card.input.max = String(maxCopies(card));
      card.price.textContent = number.format(price);
      card.spent.textContent = card.qty ? say(number.format(draftSpend(card.base, card.qty)) + ' spent', number.format(draftSpend(card.base, card.qty)) + ' مصرف شد') : '';
      if (card.qty) lineup.push(card);
    }
    $('draft-state').textContent = slotsFull
      ? say('Lineup complete.', 'ترکیب کامل است.')
      : left === 0
        ? say('Out of coins. Remove a pick to free up budget.', 'سکه تمام شد. برای آزاد کردن بودجه یک انتخاب را کم کنید.')
        : cards.length && !cards.some((card) => !card.more.disabled)
          ? say('No further picks fit the remaining budget.', 'با بودجه باقی‌مانده خرید دیگری ممکن نیست.')
          : practice && shop.count >= shop.goal
            ? say('Practice target reached.', 'به هدف تمرین رسیدید.')
            : low ? say('Coins are running low.', 'سکه‌ها رو به پایان‌اند.') : '';
    const list = $('lineup');
    $('lineup-empty').hidden = lineup.length > 0;
    list.hidden = lineup.length === 0;
    list.replaceChildren(...lineup.map((card) => {
      const row = document.createElement('li');
      const flag = document.createElement('img');
      const name = document.createElement('bdi');
      const remove = document.createElement('button');
      flag.src = card.flag;
      flag.alt = '';
      name.textContent = card.display + ' × ' + number.format(card.qty);
      remove.className = 'secondary compact';
      remove.type = 'button';
      remove.textContent = '−';
      remove.setAttribute('aria-label', say('Remove one ', 'حذف یک نسخه از ') + card.name);
      remove.addEventListener('click', () => { setQty(card, card.qty - 1); render(); card.less.focus(); });
      row.append(flag, name, remove);
      return row;
    }));
    for (const button of [copy, imageExport, saveLocal]) button.disabled = !lineup.length;
    if (save) save.disabled = practice || shop.count !== shop.cap;
    copyText = [say('AoE4 Hub · Civ Shop', 'AoE4 Hub · فروشگاه تمدن'),
      seed.selectedOptions[0].textContent.trim() + ' · ' + shop.spent + '/' + shop.budget,
      ...lineup.map((card) => card.display + ' ×' + card.qty)].join('\n');
  }

  function restoreDraft(saved) {
    if (!saved || typeof saved !== 'object' || !saved.picks || !Array.from(seed.options).some((option) => option.value === saved.seed)) return false;
    seed.value = saved.seed;
    if (saved.seed === 'Custom') {
      custom.value = String(boundedDraftNumber(saved.budget, 1, 999));
      minimum.value = String(boundedDraftNumber(saved.goal, 1, 250));
    }
    Object.assign(shop, limits(), {spent: 0, count: 0});
    for (const card of cards) card.qty = 0;
    let adjusted = false;
    for (const card of cards) {
      const requested = Number(Object.hasOwn(saved.picks, card.name) ? saved.picks[card.name] : 0);
      if (setQty(card, requested) !== requested) adjusted = true;
    }
    render();
    if (adjusted) shareStatus.textContent = say('The lineup was adjusted to fit current prices and limits.', 'ترکیب با قیمت‌ها و محدودیت‌های فعلی تنظیم شد.');
    return adjusted ? 'adjusted' : 'restored';
  }

  function applyLimits() {
    const proposal = limits();
    if (shop.spent > proposal.budget || shop.count > proposal.cap) {
      seed.value = shop.seed;
      if (shop.seed === 'Custom') custom.value = String(shop.budget);
      shareStatus.textContent = say('Remove picks before switching to a smaller budget or lineup.', 'پیش از کاهش بودجه یا ظرفیت ترکیب، چند انتخاب را حذف کنید.');
      return;
    }
    Object.assign(shop, proposal);
    shareStatus.textContent = '';
    render();
  }

  for (const control of form.querySelectorAll('[data-draft-enhanced]')) control.hidden = false;
  for (const card of cards) {
    card.less.hidden = card.more.hidden = false;
    card.less.addEventListener('click', () => { setQty(card, card.qty - 1); render(); });
    card.more.addEventListener('click', () => { setQty(card, card.qty + 1); render(); });
    card.input.addEventListener('input', () => {
      const empty = card.input.value === '';
      setQty(card, card.input.value);
      if (empty) card.input.value = '';
      render();
    });
    card.input.addEventListener('change', () => { card.input.value = String(card.qty); });
  }
  for (const control of [seed, custom, minimum]) control.addEventListener('change', applyLimits);
  search.addEventListener('input', filter);
  tier.addEventListener('change', filter);
  form.addEventListener('reset', (event) => {
    event.preventDefault();
    for (const card of cards) setQty(card, 0);
    shareStatus.textContent = '';
    render();
  });
  copy.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(copyText);
      shareStatus.textContent = say('Lineup copied.', 'ترکیب کپی شد.');
    } catch {
      shareStatus.textContent = say('Clipboard unavailable. Use the image or select the lineup text.', 'کلیپ‌بورد در دسترس نیست. از تصویر استفاده کنید یا متن ترکیب را انتخاب کنید.');
    }
  });
  saveLocal.addEventListener('click', () => {
    try {
      localStorage.setItem(storageKey, JSON.stringify({
        seed: shop.seed, budget: shop.budget, goal: shop.goal,
        picks: Object.fromEntries(lineup.map((card) => [card.name, card.qty]))
      }));
      loadLocal.disabled = false;
      shareStatus.textContent = say('Draft saved on this browser.', 'ترکیب در همین مرورگر ذخیره شد.');
    } catch {
      shareStatus.textContent = say('Browser storage is unavailable. Try sharing an image.', 'فضای ذخیره مرورگر در دسترس نیست. تصویر ترکیب را دریافت کنید.');
    }
  });
  loadLocal.addEventListener('click', () => {
    try {
      const loaded = restoreDraft(JSON.parse(localStorage.getItem(storageKey)));
      if (loaded === 'restored') shareStatus.textContent = say('Local draft loaded.', 'ترکیب ذخیره‌شده بارگذاری شد.');
      if (!loaded) loadLocal.disabled = true;
    } catch {
      loadLocal.disabled = true;
    }
  });
  imageExport.addEventListener('click', async () => {
    imageExport.disabled = true;
    try {
      const blob = await draftImage({...shop}, [...lineup], form.dataset.coin, fa);
      const file = new File([blob], 'aoe4-lineup.png', {type: 'image/png'});
      if (navigator.canShare && navigator.canShare({files: [file]})) {
        try {
          await navigator.share({title: 'AoE4 Hub', files: [file]});
          return;
        } catch (error) {
          if (error.name === 'AbortError') return;
        }
      }
      const link = document.createElement('a');
      link.href = URL.createObjectURL(blob);
      link.download = file.name;
      link.click();
      const source = link.href;
      setTimeout(() => URL.revokeObjectURL(source), 10000);
      shareStatus.textContent = say('Lineup image downloaded.', 'تصویر ترکیب دانلود شد.');
    } catch {
      shareStatus.textContent = say('Could not create the lineup image. Try copying the text.', 'ساخت تصویر ممکن نبود. متن ترکیب را کپی کنید.');
    } finally {
      imageExport.disabled = !lineup.length;
    }
  });
  try { loadLocal.disabled = !localStorage.getItem(storageKey); } catch { loadLocal.disabled = true; }
  mobile.hidden = false;
  restoreDraft({seed: seed.value, picks: Object.fromEntries(cards.map((card) => [card.name, Number(card.input.value) || 0]))});
}

async function draftImage(shop, lineup, coinPath, fa) {
  function loadImage(path) {
    const image = new Image();
    image.src = path;
    return image.decode().then(() => image, () => null);
  }
  const [coin, ...flags] = await Promise.all([coinPath, ...lineup.map((card) => card.flag)].map(loadImage));
  if (fa && document.fonts) await document.fonts.load('600 40px Vazirmatn');
  const width = 1120, rowHeight = 111, rows = Math.ceil(lineup.length / 2);
  const canvas = document.createElement('canvas');
  canvas.width = width;
  canvas.height = 253 + rows * rowHeight;
  const ctx = canvas.getContext('2d');
  const background = ctx.createLinearGradient(0, 0, width, canvas.height);
  background.addColorStop(0, '#222743');
  background.addColorStop(1, '#101725');
  ctx.fillStyle = background;
  ctx.fillRect(0, 0, width, canvas.height);
  ctx.fillStyle = '#eabb73';
  ctx.fillRect(0, 0, width, 7);
  if (coin) ctx.drawImage(coin, fa ? 53 : width - 152, 49, 99, 99);
  ctx.textAlign = fa ? 'right' : 'left';
  ctx.direction = fa ? 'rtl' : 'ltr';
  const edge = fa ? width - 55 : 55;
  ctx.font = '600 27px system-ui, sans-serif';
  ctx.fillText('AoE4 Hub', edge, 64);
  ctx.fillStyle = '#f4f3fc';
  ctx.font = '700 58px Vazirmatn, system-ui, sans-serif';
  ctx.fillText(fa ? 'ترکیب تمدن‌ها' : 'Civilization lineup', edge, 133);
  ctx.font = '500 29px system-ui, sans-serif';
  ctx.fillStyle = '#adb9d6';
  ctx.fillText(shop.seed + '   ·   ' + shop.count + ' / ' + shop.goal + '   ·   ' + shop.spent + ' / ' + shop.budget + ' ◉', edge, 183);
  const colors = {S: '#523548', A: '#59472e', B: '#2d4565', C: '#25514f', D: '#3b4e37'};
  ctx.direction = 'ltr';
  ctx.textAlign = 'left';
  for (let i = 0; i < lineup.length; i++) {
    const card = lineup[i], x = 54 + i % 2 * 512, y = 215 + Math.floor(i / 2) * rowHeight;
    ctx.fillStyle = colors[card.tier] || '#29334a';
    ctx.fillRect(x, y, 501, 97);
    if (flags[i]) {
      const flag = flags[i];
      const scale = Math.min(80 / flag.naturalWidth, 80 / flag.naturalHeight);
      const w = flag.naturalWidth * scale, h = flag.naturalHeight * scale;
      ctx.drawImage(flag, x + 12 + (80 - w) / 2, y + 9 + (80 - h) / 2, w, h);
    }
    ctx.fillStyle = '#f4f3fc';
    ctx.font = '700 26px Vazirmatn, system-ui, sans-serif';
    ctx.fillText(card.display, x + 104, y + 40, 371);
    ctx.fillStyle = '#ecd298';
    ctx.font = '500 20px system-ui, sans-serif';
    ctx.fillText(card.tier + '     ×' + card.qty + '     ' + draftSpend(card.base, card.qty) + ' ◉', x + 104, y + 72);
  }
  return new Promise((resolve, reject) => canvas.toBlob((blob) => blob ? resolve(blob) : reject(new Error('PNG unavailable')), 'image/png'));
}
