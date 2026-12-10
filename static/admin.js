(() => {
  const eventKind = document.querySelector('[data-event-kind]');
  if (eventKind) {
    const form = eventKind.form;
    const updateEventKind = () => {
      const custom = eventKind.value === 'custom';
      form.querySelector('[data-custom-event]').hidden = !custom;
      form.querySelector('[data-fixtures-preview]').hidden = custom;
      form.querySelectorAll('[data-bracket-field]').forEach((field) => {
        field.hidden = custom;
        field.querySelector('input, select').disabled = custom;
      });
    };
    eventKind.addEventListener('change', updateEventKind);
    updateEventKind();
  }

  /* ---------- 1. Tournament Roster Picker Pro ---------- */
  const picker = document.querySelector('[data-roster-picker]');
  if (picker) {
    const tools = picker.querySelector('[data-admin-enhanced]');
    if (tools) tools.hidden = false;
    const countEl = picker.querySelector('[data-roster-count]');
    const searchEl = picker.querySelector('[data-roster-search]');
    const items = Array.from(picker.querySelectorAll('[data-roster-item]'));

    function updateCount() {
      const n = items.filter((el) => el.querySelector('input[type="checkbox"]')?.checked).length;
      if (countEl) countEl.textContent = `${n} selected`;
    }

    items.forEach((el) => {
      el.querySelector('input[type="checkbox"]')?.addEventListener('change', updateCount);
    });

    if (searchEl) {
      searchEl.addEventListener('input', () => {
        const q = searchEl.value.trim().toLowerCase();
        items.forEach((el) => {
          const name = (el.dataset.playerName || '').toLowerCase();
          el.hidden = q !== '' && !name.includes(q);
        });
      });
    }

    picker.querySelectorAll('[data-roster-action]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const act = btn.dataset.rosterAction;
        if (act === 'all') {
          items.forEach((el) => { if (!el.hidden) el.querySelector('input').checked = true; });
        } else if (act === 'none') {
          items.forEach((el) => { el.querySelector('input').checked = false; });
        } else if (act === 'top8' || act === 'top16') {
          const limit = act === 'top8' ? 8 : 16;
          items.forEach((el) => { el.querySelector('input').checked = false; });
          [...items]
            .sort((a, b) => (Number(b.dataset.playerElo) || 0) - (Number(a.dataset.playerElo) || 0))
            .slice(0, limit)
            .forEach((el) => { el.querySelector('input').checked = true; });
        }
        updateCount();
        window.aoe4FX?.play('coin');
      });
    });

    updateCount();
  }

  /* ---------- 2. Live Card Filter (Players & Registrations) ---------- */
  const liveFilter = document.querySelector('[data-live-card-filter]');
  const liveGrid = document.querySelector('[data-live-card-grid]');
  if (liveFilter && liveGrid) {
    const cards = Array.from(liveGrid.querySelectorAll('[data-live-card]'));
    liveFilter.addEventListener('input', () => {
      const q = liveFilter.value.trim().toLowerCase();
      cards.forEach((card) => {
        card.hidden = q !== '' && !card.textContent.toLowerCase().includes(q);
      });
    });
  }

  /* ---------- 3. Civilization Catalog Auto-Fill ---------- */
  const civEditor = document.querySelector('[data-civ-editor]');
  if (civEditor) {
    const nameInput = civEditor.querySelector('[data-civ-name-input]');
    const tierInput = civEditor.querySelector('[data-civ-tier-input]');
    const costInput = civEditor.querySelector('[data-civ-cost-input]');
    const options = Array.from(civEditor.querySelectorAll('#civ-catalog option'));
    if (nameInput) {
      nameInput.addEventListener('input', () => {
        const match = options.find((opt) => opt.value.toLowerCase() === nameInput.value.trim().toLowerCase());
        if (match) {
          if (tierInput && match.dataset.tier) tierInput.value = match.dataset.tier;
          if (costInput && match.dataset.cost) costInput.value = match.dataset.cost;
        }
      });
    }
  }

  /* ---------- 4. One-Click Credential Copy ---------- */
  const copyCred = document.querySelector('[data-copy-cred]');
  if (copyCred) {
    copyCred.addEventListener('click', async (e) => {
      const user = document.querySelector('[data-cred-user]')?.textContent || '';
      const pass = document.querySelector('[data-cred-pass]')?.textContent || '';
      const status = document.querySelector('[data-cred-status]');
      try {
        await navigator.clipboard.writeText(`AoE4 Hub Sign-in\nUsername: ${user}\nTemporary Password: ${pass}`);
        window.aoe4FX?.play('coin');
        window.aoe4FX?.confetti(e.clientX, e.clientY, 14);
        if (status) status.textContent = 'Login details copied to clipboard.';
      } catch {
        if (status) status.textContent = 'Clipboard unavailable — please copy manually.';
      }
    });
  }
})();
