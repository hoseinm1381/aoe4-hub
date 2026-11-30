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
    coin.querySelector('[data-coin-side]').textContent = reverse ? coin.dataset.backLabel : coin.dataset.frontLabel;
  });
}

const teamForm = document.querySelector('[data-team-form]');
if (teamForm) {
  const teamSlots = Array.from(teamForm.querySelectorAll('[data-team-id]'));
  const status = teamForm.querySelector('[data-team-status]');
  const fa = document.documentElement.lang === 'fa';
  for (const selector of teamForm.querySelectorAll('[data-team-select]')) {
    selector.addEventListener('click', () => {
      const id = selector.dataset.teamSelect;
      if (teamSlots.some((input) => input.value === id)) {
        status.textContent = fa ? 'این بازیکن در تیم است.' : 'This player is already on the team.';
        return;
      }
      const slot = teamSlots.find((input) => !input.value.trim());
      if (!slot) {
        status.textContent = fa ? 'تیم پر است. ابتدا یک شناسه را پاک کنید.' : 'Team is full. Clear a slot first.';
        return;
      }
      slot.value = id;
      slot.focus();
      status.textContent = fa ? 'بازیکن به تیم اضافه شد.' : 'Player added to the team.';
    });
  }
}

const teamReport = document.querySelector('[data-team-report]');
if (teamReport) {
  const fa = document.documentElement.lang === 'fa';
  const message = teamReport.querySelector('[data-team-copy-status]');
  teamReport.querySelector('[data-copy-team]').addEventListener('click', async () => {
    const average = teamReport.querySelector('[data-team-average]').value;
    const spread = teamReport.querySelector('[data-team-spread]').value;
    const lines = [fa ? 'الوی تیمی AoE4 Hub' : 'AoE4 Hub Team Elo',
      (fa ? 'میانگین تیم ' : 'Team average ') + average + ' · ' + (fa ? 'فاصله امتیازها ' : 'Spread ') + spread];
    for (const player of teamReport.querySelectorAll('[data-team-member]')) {
      lines.push(player.dataset.teamName + ' · ' + player.dataset.teamRating);
      lines.push(Array.from(player.querySelectorAll('[data-team-mode]'), (entry) =>
        entry.dataset.mode + ': ' + (Number(entry.dataset.rating) ? entry.dataset.rating : '—')
      ).join(' · '));
    }
    try {
      await navigator.clipboard.writeText(lines.join('\n'));
      message.textContent = fa ? 'خلاصه تیم کپی شد.' : 'Team summary copied.';
    } catch {
      message.textContent = fa ? 'کلیپ‌بورد در دسترس نیست.' : 'Clipboard unavailable.';
    }
  });
}
