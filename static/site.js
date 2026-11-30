document.addEventListener('click', (event) => {
  const button = event.target.closest('button[data-confirm]');
  if (button && !window.confirm(button.dataset.confirm)) event.preventDefault();
});

const menu = document.querySelector('.mobile-menu');
if (menu) {
  document.addEventListener('keydown', (event) => {
    if (event.key === 'Escape' && menu.open) {
      menu.open = false;
      menu.querySelector('summary').focus();
    }
  });
  document.addEventListener('click', (event) => {
    if (menu.open && !menu.contains(event.target)) menu.open = false;
  });
}

const coin = document.querySelector('[data-coin-flip]');
if (coin) {
  coin.hidden = false;
  coin.addEventListener('click', () => {
    const reverse = coin.getAttribute('aria-pressed') !== 'true';
    coin.setAttribute('aria-pressed', String(reverse));
    coin.querySelector('[data-coin-face]').src = reverse ? coin.dataset.coinBack : coin.dataset.coinFront;
    coin.querySelector('[data-coin-side]').textContent = reverse ? 'Reverse' : 'Front';
  });
}

const draft = document.querySelector('[data-cart]');
if (draft) setupDraft(draft);

function setupDraft(form) {
  const seed = form.querySelector('[data-seed]');
  const custom = form.querySelector('[data-custom]');
  const customLabel = form.querySelector('[data-custom-label]');
  const nameFilter = form.querySelector('[data-civ-search]');
  const tierFilter = form.querySelector('[data-civ-tier]');
  const emptyFilter = form.querySelector('[data-civ-empty]');
  const total = form.querySelector('[data-total]');
  const remaining = form.querySelector('[data-remaining]');
  const mobileTally = form.querySelector('[data-mobile-tally]');
  const mobileBalance = form.querySelector('[data-mobile-balance]');
  const meter = form.querySelector('[data-budget-meter]');
  const lineup = form.querySelector('[data-lineup]');
  const emptyLineup = form.querySelector('[data-lineup-empty]');
  const copy = form.querySelector('[data-copy-lineup]');
  const copyStatus = form.querySelector('[data-copy-status]');
  const save = form.querySelector('[data-save]');
  const cards = Array.from(form.querySelectorAll('[data-civ-card]'), (element) => ({
    element,
    name: element.dataset.name,
    tier: element.dataset.tier,
    input: element.querySelector('[data-cost]'),
    decrease: element.querySelector('[data-copy="-1"]'),
    increase: element.querySelector('[data-copy="1"]'),
  }));
  let copyText = '';

  function copies(input) {
    return Math.min(10, Math.max(0, Math.floor(Number(input.value) || 0)));
  }

  function filter() {
    const query = nameFilter.value.trim().toLowerCase();
    let visible = 0;
    for (const card of cards) {
      card.element.hidden = !card.name.toLowerCase().includes(query) ||
        (tierFilter.value !== '' && tierFilter.value !== card.tier);
      if (!card.element.hidden) visible++;
    }
    emptyFilter.hidden = visible > 0;
  }

  function update() {
    const practice = seed.value === 'Custom';
    const budget = practice
      ? Math.min(999, Math.max(1, Math.floor(Number(custom.value) || 1)))
      : Number(seed.selectedOptions[0].dataset.coins);
    customLabel.hidden = !practice;
    let spent = 0;
    let count = 0;
    const picks = [];
    for (const card of cards) {
      const qty = copies(card.input);
      const price = Number(card.input.dataset.cost) * (2 ** qty - 1);
      card.element.classList.toggle('has-picks', qty > 0);
      card.decrease.disabled = qty === 0;
      card.increase.disabled = qty === 10;
      count += qty;
      spent += price;
      if (qty > 0) picks.push({label: card.name + ' ×' + qty, cost: price});
    }
    const caption = practice ? String(count) : count + ' of 5';
    total.textContent = caption + ' civilizations · ' + spent + ' of ' + budget + ' coins spent';
    remaining.textContent = Math.abs(budget - spent);
    remaining.nextElementSibling.textContent = spent > budget ? 'coins over budget' : 'coins left';
    mobileBalance.textContent = remaining.textContent + ' ' + remaining.nextElementSibling.textContent;
    meter.max = budget;
    meter.value = Math.min(spent, budget);
    meter.classList.toggle('over-budget', spent > budget);
    emptyLineup.hidden = count > 0;
    lineup.hidden = count === 0;
    lineup.replaceChildren(...picks.map(({label, cost}) => {
      const item = document.createElement('li');
      const price = document.createElement('small');
      price.textContent = cost + ' coins';
      item.append(label, price);
      return item;
    }));
    copy.disabled = count === 0;
    copyText = [seed.selectedOptions[0].textContent.trim() + ' · ' + spent + '/' + budget + ' coins',
      ...picks.map(({label}) => label)].join('\n');
    copyStatus.textContent = '';
    if (save) save.disabled = practice || count !== 5 || spent > budget;
  }

  for (const label of form.querySelectorAll('[data-draft-filter]')) label.hidden = false;
  for (const card of cards) {
    for (const button of [card.decrease, card.increase]) {
      button.hidden = false;
      button.addEventListener('click', () => {
        card.input.value = String(Math.max(0, Math.min(10, copies(card.input) + Number(button.dataset.copy))));
        update();
      });
    }
  }
  copy.hidden = false;
  mobileTally.hidden = false;
  copy.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(copyText);
      copyStatus.textContent = 'Lineup copied.';
    } catch {
      copyStatus.textContent = 'Clipboard unavailable. You can select the lineup text to copy it.';
    }
  });
  form.addEventListener('input', update);
  nameFilter.addEventListener('input', filter);
  tierFilter.addEventListener('change', filter);
  form.addEventListener('reset', (event) => {
    event.preventDefault();
    for (const card of cards) card.input.value = '0';
    update();
  });
  update();
}
