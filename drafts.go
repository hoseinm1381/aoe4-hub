package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

type draftDB interface {
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

func draftConfig(db draftDB) ([]draftBudget, bool, error) {
	budgets := append([]draftBudget(nil), draftBudgets...)
	rows, err := db.Query("SELECT key,value FROM settings WHERE key='draft_paused' OR key GLOB 'draft_budget_*'")
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	paused := false
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, false, err
		}
		if key == "draft_paused" {
			paused = value == "1"
			continue
		}
		coins, err := strconv.Atoi(value)
		if err != nil || coins < 5 || coins > 999 {
			continue
		}
		for i := range budgets {
			if budgets[i].Coins > 0 && key == "draft_budget_"+budgets[i].Name {
				budgets[i].Coins = coins
				break
			}
		}
	}
	return budgets, paused, rows.Err()
}

func updateDraftConfig(db *sql.DB, who account, values url.Values) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, seed := range draftBudgets {
		if seed.Coins == 0 {
			continue
		}
		value := values.Get(seed.Name)
		coins, err := strconv.Atoi(value)
		if err != nil || coins < 5 || coins > 999 {
			return errors.New("each official seed needs a budget between 5 and 999")
		}
		if _, err := tx.Exec(`INSERT INTO settings VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
			"draft_budget_"+seed.Name, strconv.Itoa(coins)); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO settings VALUES('draft_paused',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		values.Get("paused")); err != nil {
		return err
	}
	if err := audit(tx, who.Name, "update_draft_settings", "civ shop", ""); err != nil {
		return err
	}
	return tx.Commit()
}

func draftEligibility(db draftDB, player int64, target signupTarget) (bool, error) {
	var eligible bool
	err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM registrations r JOIN players p ON p.id=r.player_id
		WHERE r.player_id=? AND r.decision='approved' AND r.tournament_id IS ? AND r.signup_window=?
		AND lower(p.status) NOT IN ('inactive','banned'))`, player, blank(target.ID), target.Window).Scan(&eligible)
	return eligible, err
}

func (a *app) buildDraftPage(p *page) error {
	var err error
	p.Civs, err = catalogCivs(a.db)
	if err != nil {
		return err
	}
	p.DraftBudgets, p.DraftPaused, err = draftConfig(a.db)
	if err != nil {
		return err
	}
	target, err := currentSignup(a.db)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	p.DraftScope, p.Event = target.key(), target.event
	p.RegistrationOpen = p.DraftScope != "" && !p.DraftPaused
	if p.RegistrationOpen && p.Account.Player > 0 && !p.Account.MustChange {
		p.DraftEligible, err = draftEligibility(a.db, p.Account.Player, target)
		if err != nil {
			return err
		}
	}
	var player int64
	if !p.Account.MustChange {
		player = p.Account.Player
	}
	if err := a.appendTable(p, "Saved lineups", []string{"Player", "Seed", "Coins spent", "Lineup", "Date"},
		"SELECT player_name,seed,spent,selection,created FROM civ_picks WHERE player_id=? AND player_id>0 ORDER BY id DESC LIMIT 30", player); err != nil {
		return err
	}
	for i := range p.Tables[0].Rows {
		p.Tables[0].Rows[i][3] = formatPicks(p.Tables[0].Rows[i][3])
	}
	return nil
}

func (a *app) civShop(w http.ResponseWriter, r *http.Request) {
	p := a.base(r, "Civ Shop", "civshop", false)
	p.DraftSeed = "Seed A"
	if err := a.buildDraftPage(&p); err != nil {
		a.fail(w, r, false, err)
		return
	}
	if r.URL.Query().Get("lineup") == "latest" && p.Account.Player > 0 && !p.Account.MustChange {
		var seed, raw string
		err := a.db.QueryRow("SELECT seed,selection FROM civ_picks WHERE player_id=? AND count=5 ORDER BY id DESC LIMIT 1", p.Account.Player).Scan(&seed, &raw)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			p.Problem = "You do not have a saved tournament lineup yet."
		case err != nil:
			a.fail(w, r, false, err)
			return
		case json.Unmarshal([]byte(raw), &p.Draft) == nil:
			p.DraftSeed = seed
		default:
			p.Problem = "This archived lineup cannot be loaded into the editor."
		}
	}
	a.render(w, p, http.StatusOK)
}

type draftError struct {
	status int
	text   string
}

func (e draftError) Error() string { return e.text }

func (a *app) saveCivShop(w http.ResponseWriter, r *http.Request) {
	p := a.base(r, "Civ Shop", "civshop", false)
	if p.Account.ID == 0 {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if p.Account.MustChange {
		http.Redirect(w, r, "/password", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}
	err := saveOfficialDraft(a.db, p.Account.Player, r.Form)
	if err == nil {
		redirect(w, r, "/civ-shop?lineup=latest", "Lineup saved.")
		return
	}
	var invalid draftError
	if !errors.As(err, &invalid) {
		a.fail(w, r, false, err)
		return
	}
	if err := a.buildDraftPage(&p); err != nil {
		a.fail(w, r, false, err)
		return
	}
	p.DraftSeed = r.Form.Get("seed")
	p.Draft = make(map[string]int)
	for _, civ := range p.Civs {
		if n, err := strconv.Atoi(r.Form.Get("civ[" + civ.Name + "]")); err == nil && n >= 0 && n <= 10 {
			p.Draft[civ.Name] = n
		}
	}
	p.Problem = invalid.text
	a.render(w, p, invalid.status)
}

func saveOfficialDraft(db *sql.DB, player int64, values url.Values) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	budgets, paused, err := draftConfig(tx)
	if err != nil {
		return err
	}
	target, err := currentSignup(tx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if paused || target.key() == "" || target.key() != values.Get("draft_scope") {
		return draftError{http.StatusConflict, "Tournament lineup submissions are closed or the registration changed."}
	}
	ok, err := draftEligibility(tx, player, target)
	if err != nil {
		return err
	}
	if !ok {
		return draftError{http.StatusForbidden, "An approved registration is required to save a tournament lineup."}
	}
	civs, err := catalogCivs(tx)
	if err != nil {
		return err
	}
	seed := values.Get("seed")
	budget := draftBudgetFor(budgets, seed)
	cart, total, count, err := readCivCart(values, civs)
	if budget == 0 || total > budget || count != 5 || err != nil {
		return draftError{http.StatusBadRequest, "Choose an official seed and exactly five civilizations within its budget."}
	}
	selection := jsonText(cart)
	var previousSeed, previousSelection string
	var previousBudget, previousSpent int
	err = tx.QueryRow(`SELECT seed,selection,budget,spent FROM civ_picks
		WHERE player_id=? AND tournament_id IS ? AND signup_window=? ORDER BY id DESC LIMIT 1`,
		player, blank(target.ID), target.Window).Scan(&previousSeed, &previousSelection, &previousBudget, &previousSpent)
	if err == nil && previousSeed == seed && previousSelection == selection && previousBudget == budget && previousSpent == total {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO civ_picks(player_id,player_name,seed,budget,spent,minimum,count,selection,created,tournament_id,signup_window)
		SELECT id,name,?,?,?,5,5,?,?,?,? FROM players WHERE id=?`, seed, budget, total, selection,
		time.Now().UTC().Format(time.RFC3339), blank(target.ID), target.Window, player); err != nil {
		return err
	}
	return tx.Commit()
}
