(() => {
  const fa = document.documentElement.lang === 'fa';
  const reducedMotion = window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches;

  /* ---------- Optional Web Audio API Sound Effects ---------- */
  let audioCtx = null;
  let sfxEnabled = false;
  try { sfxEnabled = localStorage.getItem('aoe4.sfx') === '1'; } catch {}

  function getAudio() {
    if (!audioCtx) {
      const Ctx = window.AudioContext || window.webkitAudioContext;
      if (Ctx) audioCtx = new Ctx();
    }
    if (audioCtx && audioCtx.state === 'suspended') audioCtx.resume().catch(() => {});
    return audioCtx;
  }

  function tone(freq, duration, type = 'triangle', startOffset = 0, gainPeak = 0.08) {
    const ctx = getAudio();
    if (!ctx) return;
    const now = ctx.currentTime + startOffset;
    const osc = ctx.createOscillator();
    const gain = ctx.createGain();
    osc.type = type;
    osc.frequency.setValueAtTime(freq, now);
    gain.gain.setValueAtTime(0.0001, now);
    gain.gain.exponentialRampToValueAtTime(gainPeak, now + 0.015);
    gain.gain.exponentialRampToValueAtTime(0.0001, now + duration);
    osc.connect(gain);
    gain.connect(ctx.destination);
    osc.start(now);
    osc.stop(now + duration + 0.02);
  }

  function playSfx(kind) {
    if (!sfxEnabled) return;
    try {
      if (kind === 'coin') {
        tone(988, 0.09, 'sine', 0, 0.07);
        tone(1318, 0.16, 'triangle', 0.055, 0.08);
      } else if (kind === 'remove') {
        tone(520, 0.08, 'sine', 0, 0.06);
        tone(390, 0.11, 'sine', 0.05, 0.05);
      } else if (kind === 'flip') {
        tone(740, 0.07, 'triangle', 0, 0.06);
        tone(1108, 0.12, 'sine', 0.06, 0.06);
      } else if (kind === 'ageup') {
        [523.25, 659.25, 783.99, 1046.5].forEach((f, i) => tone(f, 0.24, 'triangle', i * 0.085, 0.08));
      } else if (kind === 'wololo') {
        const ctx = getAudio();
        if (!ctx) return;
        const now = ctx.currentTime;
        const osc = ctx.createOscillator();
        const gain = ctx.createGain();
        osc.type = 'sine';
        osc.frequency.setValueAtTime(340, now);
        osc.frequency.linearRampToValueAtTime(510, now + 0.14);
        osc.frequency.linearRampToValueAtTime(420, now + 0.28);
        osc.frequency.linearRampToValueAtTime(590, now + 0.44);
        gain.gain.setValueAtTime(0.001, now);
        gain.gain.linearRampToValueAtTime(0.08, now + 0.05);
        gain.gain.exponentialRampToValueAtTime(0.0001, now + 0.5);
        osc.connect(gain);
        gain.connect(ctx.destination);
        osc.start(now);
        osc.stop(now + 0.52);
      }
    } catch {}
  }

  /* ---------- Confetti & Floating Popups ---------- */
  const CONFETTI_COLORS = ['#f59e0b', '#e11d48', '#10b981', '#3b82f6', '#8b5cf6', '#ec4899', '#fde047'];

  function confetti(x, y, count = 22) {
    if (reducedMotion) return;
    const cx = typeof x === 'number' ? x : window.innerWidth / 2;
    const cy = typeof y === 'number' ? y : window.innerHeight / 3;
    for (let i = 0; i < count; i++) {
      const piece = document.createElement('span');
      piece.className = 'confetti-piece';
      const angle = (Math.PI * 2 * i) / count + (Math.random() - 0.5) * 0.5;
      const dist = 60 + Math.random() * 130;
      piece.style.left = cx + 'px';
      piece.style.top = cy + 'px';
      piece.style.background = CONFETTI_COLORS[i % CONFETTI_COLORS.length];
      piece.style.setProperty('--dx', Math.round(Math.cos(angle) * dist) + 'px');
      piece.style.setProperty('--dy', Math.round(Math.sin(angle) * dist + 40) + 'px');
      document.body.appendChild(piece);
      setTimeout(() => piece.remove(), 1200);
    }
  }

  function pop(x, y, text) {
    if (reducedMotion) return;
    const el = document.createElement('span');
    el.className = 'float-pop';
    el.textContent = text;
    el.style.left = Math.min(window.innerWidth - 70, Math.max(70, x)) + 'px';
    el.style.top = Math.max(78, y) + 'px';
    document.body.appendChild(el);
    setTimeout(() => el.remove(), 900);
  }

  window.aoe4FX = { play: playSfx, confetti, pop };

  /* ---------- Theme Toggle (Imperial Daylight <-> Starlit Kingdom) ---------- */
  try {
    const savedTheme = localStorage.getItem('aoe4.theme');
    if (savedTheme === 'starlit' || savedTheme === 'imperial') {
      document.documentElement.dataset.theme = savedTheme;
    }
  } catch {}
  const themeButtons = document.querySelectorAll('[data-theme-toggle]');
  function syncThemeUI() {
    const isStarlit = document.documentElement.dataset.theme === 'starlit';
    for (const button of themeButtons) {
      button.querySelector('[data-theme-icon]').textContent = isStarlit ? '☀️' : '🌙';
      button.setAttribute('aria-pressed', String(isStarlit));
    }
  }
  syncThemeUI();
  for (const button of themeButtons) {
    button.addEventListener('click', (e) => {
      const next = document.documentElement.dataset.theme === 'starlit' ? 'imperial' : 'starlit';
      document.documentElement.dataset.theme = next;
      try { localStorage.setItem('aoe4.theme', next); } catch {}
      syncThemeUI();
      playSfx('flip');
      pop(e.clientX || window.innerWidth - 80, e.clientY || 60, next === 'starlit' ? (fa ? '🌙 شب ستاره‌ای' : '🌙 Starlit') : (fa ? '☀️ امپراتوری' : '☀️ Imperial'));
    });
  }

  /* ---------- SFX Toggle ---------- */
  const soundButtons = document.querySelectorAll('[data-sfx-toggle]');
  function syncSfxUI() {
    for (const button of soundButtons) {
      button.querySelector('[data-sfx-icon]').textContent = sfxEnabled ? '🔊' : '🔇';
      button.setAttribute('aria-pressed', String(sfxEnabled));
    }
  }
  syncSfxUI();
  for (const button of soundButtons) {
    button.addEventListener('click', (e) => {
      sfxEnabled = !sfxEnabled;
      try { localStorage.setItem('aoe4.sfx', sfxEnabled ? '1' : '0'); } catch {}
      syncSfxUI();
      if (sfxEnabled) {
        playSfx('coin');
        pop(e.clientX || window.innerWidth - 120, e.clientY || 60, fa ? '🔊 صدا روشن' : '🔊 SFX On');
      }
    });
  }

  /* ---------- Confirm Dialogs ---------- */
  document.addEventListener('click', (event) => {
    const button = event.target.closest('button[data-confirm]');
    if (button && !window.confirm(button.dataset.confirm)) event.preventDefault();
  });

  /* ---------- Mobile Menu ---------- */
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

  /* ---------- 3D Madok Coin Flip with Streak ---------- */
  const coin = document.querySelector('[data-coin-flip]');
  if (coin) {
    coin.hidden = false;
    let flips = 0;
    const streakEl = coin.querySelector('[data-coin-streak]');
    coin.addEventListener('click', () => {
      flips++;
      const reverse = coin.getAttribute('aria-pressed') !== 'true';
      coin.setAttribute('aria-pressed', String(reverse));
      coin.classList.remove('is-flipping');
      void coin.offsetWidth;
      coin.classList.add('is-flipping');
      coin.querySelector('[data-coin-face]').src = reverse ? coin.dataset.coinBack : coin.dataset.coinFront;
      coin.querySelector('[data-coin-side]').textContent = reverse ? coin.dataset.backLabel : coin.dataset.frontLabel;
      if (streakEl) {
        streakEl.hidden = false;
        streakEl.textContent = fa ? `✨ ${flips} پرتاب` : `✨ ${flips} flip${flips === 1 ? '' : 's'}`;
      }
      playSfx('flip');
      const rect = coin.getBoundingClientRect();
      confetti(rect.left + rect.width / 2, rect.top + rect.height / 2, 12);
    });
  }

  /* ---------- Interactive Hero Civ Banners ---------- */
  document.querySelectorAll('[data-banner-cheer]').forEach((fig) => {
    fig.addEventListener('click', () => {
      const rect = fig.getBoundingClientRect();
      playSfx('coin');
      confetti(rect.left + rect.width / 2, rect.top + rect.height / 2, 14);
      pop(rect.left + rect.width / 2, rect.top, '⚔️ ' + fig.dataset.bannerCheer + '!');
    });
  });

  /* ---------- Interactive Age Up & Wololo Toy ---------- */
  const ageToy = document.querySelector('[data-age-toy]');
  if (ageToy) {
    const ages = [
      { roman: 'I', en: 'Dark Age', fa: 'عصر تاریکی', tipEn: 'Gather sheep and scout the map!', tipFa: 'گوسفند جمع کنید و مپ را اسکاوت کنید!' },
      { roman: 'II', en: 'Feudal Age', fa: 'عصر فئودال', tipEn: 'Time for knights, longbows, or 2TC boom!', tipFa: 'وقت شوالیه، کماندار یا دو تاون‌سنتر است!' },
      { roman: 'III', en: 'Castle Age', fa: 'عصر قلعه', tipEn: 'Grab the relics and unleash siege engines!', tipFa: 'ریلیک‌ها را بگیرید و منجنیق بسازید!' },
      { roman: 'IV', en: 'Imperial Age', fa: 'عصر امپراتوری', tipEn: 'Bombards & Wonders — GG WP, Emperor!', tipFa: 'توپخانه و شگفتی — تبریک امپراتور!' }
    ];
    let idx = 0;
    const romanEl = ageToy.querySelector('[data-age-roman]');
    const nameEl = ageToy.querySelector('[data-age-name]');
    const tipEl = ageToy.querySelector('[data-age-tip]');
    const ageBtn = ageToy.querySelector('[data-age-up]');
    const wololoBtn = ageToy.querySelector('[data-wololo]');

    if (ageBtn) {
      ageBtn.addEventListener('click', () => {
        idx = (idx + 1) % ages.length;
        const age = ages[idx];
        romanEl.textContent = age.roman;
        nameEl.textContent = fa ? age.fa : age.en;
        tipEl.textContent = fa ? age.tipFa : age.tipEn;
        playSfx('ageup');
        const rect = ageBtn.getBoundingClientRect();
        confetti(rect.left + rect.width / 2, rect.top, idx === 3 ? 34 : 18);
        pop(rect.left + rect.width / 2, rect.top - 6, '🏰 ' + (fa ? age.fa : age.en) + '!');
      });
    }
    if (wololoBtn) {
      wololoBtn.addEventListener('click', () => {
        playSfx('wololo');
        const rect = wololoBtn.getBoundingClientRect();
        confetti(rect.left + rect.width / 2, rect.top, 26);
        pop(rect.left + rect.width / 2, rect.top - 8, '🔮 Wololo!!');
      });
    }
  }

  /* ---------- Rich Tables: Sorting, Podium Medals & AoE4 Elo Badges ---------- */
  function eloBadge(val) {
    const n = parseInt(val, 10);
    if (isNaN(n) || n < 300 || n > 3000) return null;
    if (n >= 1400) return { cls: 'elo-conqueror', icon: '👑' };
    if (n >= 1200) return { cls: 'elo-diamond', icon: '💎' };
    if (n >= 1000) return { cls: 'elo-platinum', icon: '🛡️' };
    if (n >= 850) return { cls: 'elo-gold', icon: '⭐' };
    if (n >= 700) return { cls: 'elo-silver', icon: '⚔️' };
    return { cls: 'elo-bronze', icon: '🌿' };
  }

  document.querySelectorAll('[data-rich-table]').forEach((section) => {
    const title = (section.dataset.richTable || '').toLowerCase();
    const table = section.querySelector('table');
    if (!table || !table.tBodies.length) return;
    const tbody = table.tBodies[0];
    const headers = Array.from(table.querySelectorAll('thead th'));
    const isRanking = title.includes('rating') || title.includes('leaderboard') || title.includes('points');

    // Decorate rows (top 3 medals, Elo badges, won/lost outcomes)
    Array.from(tbody.rows).forEach((row, rIdx) => {
      if (isRanking && rIdx < 3 && row.cells[0]) {
        const medals = ['🥇', '🥈', '🥉'];
        const badge = document.createElement('span');
        badge.className = 'rank-medal';
        badge.textContent = medals[rIdx];
        row.cells[0].prepend(badge);
      }
      Array.from(row.cells).forEach((cell, cIdx) => {
        const hText = (headers[cIdx]?.textContent || '').toLowerCase();
        const raw = cell.textContent.trim();
        if ((hText.includes('elo') || hText.includes('الو') || hText.includes('1v1')) && /^\d{3,4}$/.test(raw)) {
          const info = eloBadge(raw);
          if (info) {
            cell.innerHTML = `<span class="elo-pill ${info.cls}">${info.icon} ${raw}</span>`;
            cell.dataset.sortVal = raw;
          }
        } else if (raw.toLowerCase() === 'won' || raw === 'برد') {
          cell.innerHTML = `<span class="outcome-won">✨ ${raw}</span>`;
        } else if (raw.toLowerCase() === 'lost' || raw === 'باخت') {
          cell.innerHTML = `<span class="outcome-lost">${raw}</span>`;
        }
      });
    });

    // Enable click-to-sort on every column header
    headers.forEach((th, colIdx) => {
      th.dataset.sortable = '1';
      th.addEventListener('click', () => {
        const nextDir = th.dataset.sortDir === 'desc' ? 'asc' : 'desc';
        headers.forEach((h) => { delete h.dataset.sortDir; h.removeAttribute('aria-sort'); });
        th.dataset.sortDir = nextDir;
        th.setAttribute('aria-sort', nextDir === 'asc' ? 'ascending' : 'descending');
        const rows = Array.from(tbody.rows);
        rows.sort((a, b) => {
          const av = (a.cells[colIdx]?.dataset.sortVal || a.cells[colIdx]?.textContent || '').replace(/[^\d.-]/g, '');
          const bv = (b.cells[colIdx]?.dataset.sortVal || b.cells[colIdx]?.textContent || '').replace(/[^\d.-]/g, '');
          const an = parseFloat(av), bn = parseFloat(bv);
          if (!isNaN(an) && !isNaN(bn) && av !== '' && bv !== '') {
            return nextDir === 'asc' ? an - bn : bn - an;
          }
          const at = (a.cells[colIdx]?.textContent || '').trim();
          const bt = (b.cells[colIdx]?.textContent || '').trim();
          return nextDir === 'asc' ? at.localeCompare(bt) : bt.localeCompare(at);
        });
        tbody.append(...rows);
      });
    });
  });

  /* ---------- Team Elo Slot Picker & Copy ---------- */
  const message = document.querySelector('[data-message]');
  const targetCard = document.getElementById(location.hash.slice(1));
  if (message && targetCard?.matches('.match-panel')) {
    targetCard.prepend(message);
    requestAnimationFrame(() => targetCard.scrollIntoView({block:'start',behavior:'instant'}));
  }
  document.addEventListener('click',async event=>{
    const button=event.target.closest('[data-copy-match]');
    if (!button) return;
    const url=new URL(button.dataset.copyMatch,location.origin).href;
    try {
      await navigator.clipboard.writeText(url);
      const old=button.textContent;
      button.textContent=fa?'کپی شد':'Copied';
      setTimeout(()=>button.textContent=old,1800);
    } catch {window.prompt(fa?'لینک بازی':'Match link',url)}
  });

  const teamForm = document.querySelector('[data-team-form]');
  if (teamForm) {
    const teamSlots = Array.from(teamForm.querySelectorAll('[data-team-id]'));
    const renderNames = () => {
      for (const input of teamSlots) {
        let row=input.closest('label').nextElementSibling;
        if(!row?.matches('.team-choice')){
          row=document.createElement('div'); row.className='team-choice';
          input.closest('label').after(row);
        }
        let name='';
        try{name=sessionStorage.getItem('team:'+input.value)||'';}catch{}
        row.replaceChildren();
        row.hidden=!input.value;
        if (input.value) {
          const remove=document.createElement('button');
          remove.type='button'; remove.className='secondary compact';
          remove.textContent=fa?'حذف':'Remove';
          remove.onclick=()=>{input.value='';renderNames();input.focus()};
          row.append(name||input.value,remove);
        }
      }
    };
    for(const input of teamSlots){
      const wrap=document.createElement('div');
      input.closest('label').before(wrap);
      wrap.append(input.closest('label'));
      input.addEventListener('input',renderNames);
    }
    renderNames();
    const status = teamForm.querySelector('[data-team-status]');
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
        try{sessionStorage.setItem("team:"+id,selector.closest("li").querySelector("strong").textContent.trim())}catch{}
        renderNames();
        slot.focus();
        playSfx('coin');
        status.textContent = fa ? 'بازیکن به تیم اضافه شد.' : 'Player added to the team.';
      });
    }
  }

  const teamReport = document.querySelector('[data-team-report]');
  if (teamReport) {
    const message = teamReport.querySelector('[data-team-copy-status]');
    teamReport.querySelector('[data-copy-team]').addEventListener('click', async (e) => {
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
        playSfx('coin');
        confetti(e.clientX, e.clientY, 14);
        message.textContent = fa ? 'خلاصه تیم کپی شد.' : 'Team summary copied.';
      } catch {
        message.textContent = fa ? 'کلیپ‌بورد در دسترس نیست.' : 'Clipboard unavailable.';
      }
    });
  }
})();
