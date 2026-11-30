package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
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
	p.StageFilter = r.URL.Query().Get("stage")
	p.MatchFilter = r.URL.Query().Get("results")
	seenStages := map[string]bool{}
	for _, m := range matches {
		if !seenStages[m.Stage] {
			seenStages[m.Stage] = true
			p.StageNames = append(p.StageNames, m.Stage)
		}
		played := m.Winner != "" && !strings.EqualFold(m.Winner, "Unplayed")
		if (p.StageFilter != "" && p.StageFilter != m.Stage) ||
			(p.MatchFilter == "played" && !played) || (p.MatchFilter == "pending" && played) {
			continue
		}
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
	p := a.base(r, "Custom tournament leaderboard", "tables", false)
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

func (a *app) teamElo(w http.ResponseWriter, r *http.Request) {
	p := a.base(r, "Team Elo calculator", "elo", false)
	p.Query = r.URL.Query().Get("q")
	if p.Query != "" && r.URL.Query().Get("action") != "calculate" {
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
	if p.IDs != [3]string{} && r.URL.Query().Get("action") != "search" {
		members, average, spread, err := estimateTeam(r.Context(), p.IDs[:])
		if err != nil {
			p.Problem = businessError(err)
		} else {
			p.Members, p.Average, p.Spread = members, average, spread
		}
	}
	a.render(w, p, 200)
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
		view := presentMatch(m, p.Account)
		if m.EventStatus == "active" && m.participant(p.Account.Player) {
			opponent := m.First
			if opponent == p.Account.Player {
				opponent = m.Second
			}
			var contact string
			if err := a.db.QueryRow("SELECT telegram_handle FROM players WHERE id=?", opponent).Scan(&contact); err == nil {
				if handle, ok := signupTelegram(contact); ok && handle != "" {
					view.OpponentContact = "https://t.me/" + strings.TrimPrefix(handle, "@")
				}
			}
		}
		p.Matches = append(p.Matches, view)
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
