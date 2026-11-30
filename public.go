package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (a *app) home(w http.ResponseWriter, r *http.Request) {
	p := a.base(r, "AoE4 Tournament Hub", "home", false)
	events, err := a.getEvents(false)
	if err != nil {
		a.fail(w, r, false, err)
		return
	}
	for _, e := range events {
		if e.Status == "active" {
			p.Events = append(p.Events, e)
		}
	}
	p.RegistrationOpen, _ = a.openRegistration()
	queries := []struct{ label, href, query string }{
		{"Registered players", "/leaderboard", "SELECT count(*) FROM players"},
		{"Recorded matches", "/tournaments", "SELECT count(*) FROM matches"},
		{"Tournament archives", "/tournaments", "SELECT count(*) FROM tournaments WHERE status IN ('archived','completed')"},
	}
	for _, q := range queries {
		var n int
		if err := a.db.QueryRow(q.query).Scan(&n); err != nil {
			a.fail(w, r, false, err)
			return
		}
		p.Cards = append(p.Cards, card{q.label, countText(n), q.href})
	}
	a.render(w, p, 200)
}

func (a *app) tournaments(w http.ResponseWriter, r *http.Request) {
	p := a.base(r, "Tournaments", "tournaments", false)
	events, err := a.getEvents(false)
	if err != nil {
		a.fail(w, r, false, err)
		return
	}
	p.Events = events
	a.render(w, p, 200)
}

func (a *app) tournament(w http.ResponseWriter, r *http.Request) {
	p := a.base(r, "Tournament", "tournament", false)
	id := r.PathValue("id")
	p.Events = nil
	e := &p.Event
	err := a.db.QueryRow(`SELECT id,name,kind,status,starts,ends,winner,runner_up FROM tournaments
		WHERE id=? AND status IN ('active','archived','completed')`, id).
		Scan(&e.ID, &e.Name, &e.Kind, &e.Status, &e.Starts, &e.Ends, &e.Winner, &e.RunnerUp)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		a.fail(w, r, false, err)
		return
	}
	matches, err := queryMatches(a.db, " WHERE m.tournament_id=? ORDER BY m.stage,m.round_no,m.rowid", id)
	if err != nil {
		a.fail(w, r, false, err)
		return
	}
	p.Title = e.Name
	p.Standings = groupStandings(matches)
	for _, m := range matches {
		stage := m.Stage
		if m.Stage == "Playoffs" && m.Local {
			stage = fmt.Sprintf("Playoffs · Round %d", m.Round)
		}
		if len(p.Stages) == 0 || p.Stages[len(p.Stages)-1].Name != stage {
			p.Stages = append(p.Stages, stageView{Name: stage})
		}
		last := len(p.Stages) - 1
		p.Stages[last].Rows = append(p.Stages[last].Rows, presentMatch(m, account{}))
	}
	a.render(w, p, 200)
}

func (a *app) leaderboard(w http.ResponseWriter, r *http.Request) {
	p := a.base(r, "Player leaderboard", "tables", false)
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	p.Query = query
	err := a.appendTable(&p, "Tournament rating", []string{"Player", "Elo", "Matches", "Titles", "Ranked 1v1"},
		`SELECT name,elo,matches_played,tournaments_won,CASE WHEN pc_1v1=0 THEN '—' ELSE CAST(pc_1v1 AS TEXT) END
		FROM players WHERE instr(lower(name),lower(?))>0 ORDER BY elo DESC,name LIMIT 200`, query)
	if err != nil {
		a.fail(w, r, false, err)
		return
	}
	a.render(w, p, 200)
}

func (a *app) predictions(w http.ResponseWriter, r *http.Request) {
	p := a.base(r, "Predictions", "tables", false)
	if err := a.appendTable(&p, "Points leaderboard", []string{"Player", "Points"},
		"SELECT name,points FROM bettors ORDER BY points DESC,name LIMIT 100"); err != nil {
		a.fail(w, r, false, err)
		return
	}
	if err := a.appendTable(&p, "Recent predictions", []string{"Player", "Choice", "Points paid", "Outcome", "Date"},
		`SELECT b.name,CASE p.choice WHEN 0 THEN l.player1 ELSE l.player2 END,
		CASE WHEN p.outcome='pending' THEN '—' ELSE CAST(p.payout AS TEXT) END,p.outcome,p.created
		FROM predictions p JOIN bettors b ON b.id=p.bettor_id JOIN prediction_polls l ON l.id=p.poll_id ORDER BY p.created DESC LIMIT 50`); err != nil {
		a.fail(w, r, false, err)
		return
	}
	a.render(w, p, 200)
}

func (a *app) stats(w http.ResponseWriter, r *http.Request) {
	p := a.base(r, "Civilization and map stats", "tables", false)
	if err := a.appendTable(&p, "Civilization results", []string{"Civilization", "Games", "Wins", "Win rate"},
		`SELECT civ,sum(games),sum(wins),printf('%.1f%%',100.0*sum(wins)/max(1,sum(games))) FROM player_civs GROUP BY civ ORDER BY sum(games) DESC,civ`); err != nil {
		a.fail(w, r, false, err)
		return
	}
	if err := a.appendTable(&p, "Tournament maps", []string{"Map", "Recorded games"},
		`SELECT map_name,count(*) FROM matches WHERE map_name<>'' AND winner NOT IN ('','Unplayed') GROUP BY map_name ORDER BY count(*) DESC,map_name`); err != nil {
		a.fail(w, r, false, err)
		return
	}
	a.render(w, p, 200)
}

func (a *app) openRegistration() (bool, event) {
	var e event
	err := a.db.QueryRow(`SELECT t.id,t.name FROM tournaments t JOIN settings s ON s.key='registration_event' AND s.value=t.id
		WHERE t.status IN ('registration','active')`).Scan(&e.ID, &e.Name)
	return err == nil, e
}

func (a *app) registerPage(w http.ResponseWriter, r *http.Request) {
	p := a.base(r, "Tournament registration", "register", false)
	p.RegistrationOpen, p.Event = a.openRegistration()
	a.render(w, p, 200)
}

func (a *app) register(w http.ResponseWriter, r *http.Request) {
	p := a.base(r, "Tournament registration", "register", false)
	p.RegistrationOpen, p.Event = a.openRegistration()
	if !p.RegistrationOpen {
		p.Problem = "Registration is closed."
		a.render(w, p, 409)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", 400)
		return
	}
	name, world, telegram := strings.TrimSpace(r.Form.Get("name")), strings.TrimSpace(r.Form.Get("world")), strings.TrimSpace(r.Form.Get("telegram"))
	if len(name) < 2 || len(name) > 80 || !validWorldID(world) || len(telegram) > 80 {
		p.Problem = "Enter a player name and a valid numeric AoE4 World ID."
		a.render(w, p, 400)
		return
	}
	tx, err := a.db.Begin()
	if err != nil {
		a.fail(w, r, false, err)
		return
	}
	defer tx.Rollback()
	var eventID string
	err = tx.QueryRow(`SELECT t.id FROM tournaments t JOIN settings s ON s.value=t.id AND s.key='registration_event'
		WHERE t.status IN ('registration','active')`).Scan(&eventID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && eventID != p.Event.ID) {
		p.Problem = "Registration changed. Reload the page before submitting again."
		a.render(w, p, 409)
		return
	}
	if err != nil {
		a.fail(w, r, false, err)
		return
	}
	var exists bool
	err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM registrations WHERE tournament_id=? AND world_id=? AND decision<>'rejected')`, eventID, world).Scan(&exists)
	if err != nil {
		a.fail(w, r, false, err)
		return
	}
	if exists {
		p.Problem = "A registration already exists for this player ID."
		a.render(w, p, 409)
		return
	}
	var playerID any
	if p.Account.Player > 0 && !p.Account.MustChange {
		var found int64
		err = tx.QueryRow("SELECT id FROM players WHERE id=? AND world_id=?", p.Account.Player, world).Scan(&found)
		if err == nil {
			playerID = found
		} else if !errors.Is(err, sql.ErrNoRows) {
			a.fail(w, r, false, err)
			return
		}
	}
	_, err = tx.Exec(`INSERT INTO registrations(player_id,player_name,world_id,telegram,kind,created,decision,tournament_id)
		VALUES(?,?,?,?,'Online',?,'pending',?)`, playerID, name, world, telegram, time.Now().UTC().Format(time.RFC3339), eventID)
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		a.fail(w, r, false, err)
		return
	}
	redirect(w, r, "/register", "Registration submitted for review.")
}

func (a *app) teamElo(w http.ResponseWriter, r *http.Request) {
	p := a.base(r, "Team Elo calculator", "elo", false)
	p.Query = r.URL.Query().Get("q")
	if p.Query != "" {
		results, err := searchWorld(r.Context(), p.Query)
		if err != nil {
			p.Problem = "Player search is unavailable. You can still enter numeric player IDs."
		} else {
			p.Results = results
		}
	}
	for i, key := range []string{"p1", "p2", "p3"} {
		p.IDs[i] = r.URL.Query().Get(key)
	}
	if p.IDs != [3]string{} {
		members, average, spread, err := estimateTeam(r.Context(), p.IDs[:])
		if err != nil {
			p.Problem = businessError(err)
		} else {
			p.Members, p.Average, p.Spread = members, average, spread
		}
	}
	a.render(w, p, 200)
}

func (a *app) civShop(w http.ResponseWriter, r *http.Request) {
	p := a.base(r, "Civ Shop", "civshop", false)
	p.DraftSeed = "Seed A"
	p.RegistrationOpen, p.Event = a.openRegistration()
	if err := a.catalogs(&p); err != nil {
		a.fail(w, r, false, err)
		return
	}
	if err := a.appendTable(&p, "Saved lineups", []string{"Player", "Seed", "Coins spent", "Lineup", "Date"},
		"SELECT player_name,seed,spent,selection,created FROM civ_picks ORDER BY id DESC LIMIT 30"); err != nil {
		a.fail(w, r, false, err)
		return
	}
	for i := range p.Tables[0].Rows {
		p.Tables[0].Rows[i][3] = formatPicks(p.Tables[0].Rows[i][3])
	}
	a.render(w, p, 200)
}

func (a *app) saveCivShop(w http.ResponseWriter, r *http.Request) {
	p := a.base(r, "Civ Shop", "civshop", false)
	if p.Account.ID == 0 {
		http.Redirect(w, r, "/login", 303)
		return
	}
	if p.Account.MustChange {
		http.Redirect(w, r, "/password", 303)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", 400)
		return
	}
	if err := a.catalogs(&p); err != nil {
		a.fail(w, r, false, err)
		return
	}
	seed := r.Form.Get("seed")
	p.DraftSeed = seed
	p.Draft = make(map[string]int)
	for _, civ := range p.Civs {
		if qty, err := strconv.Atoi(r.Form.Get("civ[" + civ.Name + "]")); err == nil && qty >= 0 && qty <= 10 {
			p.Draft[civ.Name] = qty
		}
	}
	p.RegistrationOpen, p.Event = a.openRegistration()
	budget := draftBudgetFor(seed)
	cart, cost, n, err := readCivCart(r.Form, p.Civs)
	if budget == 0 || cost > budget || n != 5 || err != nil {
		p.Problem = "A saved lineup needs an official seed, exactly five civilizations, and a total within the seed budget."
		a.render(w, p, 400)
		return
	}
	if !p.RegistrationOpen {
		p.Problem = "Lineup submissions are closed."
		a.render(w, p, 409)
		return
	}
	result, err := a.db.Exec(`INSERT INTO civ_picks(player_id,player_name,seed,budget,spent,minimum,count,selection,created,tournament_id)
		SELECT p.id,p.name,?,?,?,5,?,?,?,r.tournament_id FROM players p JOIN registrations r ON r.player_id=p.id
		JOIN settings s ON s.key='registration_event' AND s.value=r.tournament_id
		JOIN tournaments t ON t.id=r.tournament_id AND t.status IN ('registration','active')
		WHERE p.id=? AND r.tournament_id=? AND r.decision='approved'
		ON CONFLICT(tournament_id,player_id) WHERE tournament_id IS NOT NULL DO UPDATE SET
		seed=excluded.seed,budget=excluded.budget,spent=excluded.spent,count=excluded.count,selection=excluded.selection,created=excluded.created`,
		seed, budget, cost, n, jsonText(cart), time.Now().UTC().Format(time.RFC3339), p.Account.Player, p.Event.ID)
	if err != nil {
		a.fail(w, r, false, err)
		return
	}
	if changes, _ := result.RowsAffected(); changes == 0 {
		p.Problem = "An approved registration is required to save a lineup."
		a.render(w, p, 403)
		return
	}
	redirect(w, r, "/civ-shop", "Lineup saved.")
}

func presentMatch(m matchState, who account) shownMatch {
	item := shownMatch{matchState: m, DisplayStatus: statusLabel(m.Status)}
	if m.EventStatus == "archived" && m.Status != "settled" && m.Status != "completed" {
		item.DisplayStatus = "Archived"
	}
	if m.Score1 != 0 || m.Score2 != 0 {
		item.Scores = fmt.Sprintf("%d–%d", m.Score1, m.Score2)
	}
	if m.Status == "waiting_confirmation" || m.Status == "disputed" {
		var report resultReport
		if json.Unmarshal([]byte(m.Proposal), &report) == nil {
			item.Proposed = fmt.Sprintf("%d–%d", report.Score1, report.Score2)
			if report.Score1 == 0 && report.Score2 == 0 && report.Winner != "" {
				item.Proposed = report.Winner
			}
		}
	}
	if m.mutable() && (who.Role == "admin" || m.participant(who.Player)) {
		item.CanReport = m.Status == "pending" || m.Status == "active" || m.Status == "in_progress" || (who.Role == "admin" && m.Status != "settled")
		item.CanReview = (m.Status == "waiting_confirmation" && m.Reporter != who.Player) || (who.Role == "admin" && m.Status == "disputed")
		item.CanReset = who.Role == "admin"
	}
	return item
}

func (a *app) playerPage(w http.ResponseWriter, r *http.Request) {
	p := a.base(r, "Player dashboard", "player", false)
	if p.Account.ID == 0 {
		http.Redirect(w, r, "/login", 303)
		return
	}
	if p.Account.MustChange {
		http.Redirect(w, r, "/password", 303)
		return
	}
	matches, err := queryMatches(a.db, " WHERE (m.player1_id=? OR m.player2_id=?) ORDER BY t.status='active' DESC,m.rowid DESC LIMIT 100", p.Account.Player, p.Account.Player)
	if err != nil {
		a.fail(w, r, false, err)
		return
	}
	for _, m := range matches {
		p.Matches = append(p.Matches, presentMatch(m, p.Account))
	}
	if err = a.catalogs(&p); err != nil {
		a.fail(w, r, false, err)
		return
	}
	a.render(w, p, 200)
}

func resultFrom(r *http.Request) resultReport {
	score1, err1 := strconv.Atoi(r.Form.Get("score1"))
	score2, err2 := strconv.Atoi(r.Form.Get("score2"))
	if err1 != nil {
		score1 = -1
	}
	if err2 != nil {
		score2 = -1
	}
	return resultReport{Score1: score1, Score2: score2,
		Civ1: r.Form.Get("civ1"), Civ2: r.Form.Get("civ2"), Map: r.Form.Get("map")}
}

func (a *app) playerMatch(w http.ResponseWriter, r *http.Request) {
	p := a.account(r, false)
	if p.ID == 0 || p.MustChange {
		http.Redirect(w, r, "/player", 303)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", 400)
		return
	}
	if err := saveResult(a.db, p, r.PathValue("id"), r.Form.Get("action"), resultFrom(r)); err != nil {
		redirect(w, r, "/player", businessError(err))
		return
	}
	redirect(w, r, "/player", "Match updated.")
}
