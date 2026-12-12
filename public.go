package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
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
	signup, err := currentSignup(a.db)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, false, err)
		return
	}
	var closedSignup string
	err = a.db.QueryRow("SELECT value FROM settings WHERE key='closed_registration_name'").Scan(&closedSignup)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, false, err)
		return
	}
	if p.Account.Player > 0 && !p.Account.MustChange {
		player := p.Account.Player
		upcoming, err := queryMatches(a.db, playerFixtureScope+" AND "+playerActiveFixtures+" AND NOT "+finishedMatchSQL+
			" ORDER BY coalesce(m.status='waiting_confirmation' AND m.reported_by<>?,0) DESC,m.round_no,m.rowid LIMIT 1", player, player, player)
		if err != nil {
			a.fail(w, r, false, err)
			return
		}
		if err := a.loadFixtureCards(&p, upcoming); err != nil {
			a.fail(w, r, false, err)
			return
		}
	}
	p.HomeNews = homeNews(events, signup, closedSignup)
	queries := []struct{ label, href, query string }{
		{"Community members", "/leaderboard", "SELECT count(*) FROM players"},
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
	a.tournamentHub(w, r, r.URL.Query().Get("event"), r.URL.Query().Get("view"))
}

func (a *app) tournament(w http.ResponseWriter, r *http.Request) {
	a.tournamentHub(w, r, r.PathValue("id"), r.URL.Query().Get("view"))
}

func (a *app) tournamentHub(w http.ResponseWriter, r *http.Request, id, view string) {
	p := a.base(r, "Tournaments", "tournament-hub", false)
	events, err := a.getEvents(false)
	if err != nil {
		a.fail(w, r, false, err)
		return
	}
	p.Events = events
	p.RegistrationOpen, _ = a.openRegistration()
	for _, e := range events {
		if e.ID == id {
			p.Event, p.Title = e, e.Name
			break
		}
	}
	if id != "" && p.Event.ID == "" {
		http.NotFound(w, r)
		return
	}
	if view == "stats" {
		p.HubView, p.StatSort = "stats", r.URL.Query().Get("sort")
		p.Title = "Tournament statistics"
		if err := a.buildTournamentStats(&p); err != nil {
			a.fail(w, r, false, err)
			return
		}
	} else if p.Event.ID != "" {
		var raw string
		var options eventOptions
		if err := a.db.QueryRow("SELECT metadata FROM tournaments WHERE id=?", p.Event.ID).Scan(&raw); err != nil {
			a.fail(w, r, false, err)
			return
		}
		if err := json.Unmarshal([]byte(raw), &options); err != nil {
			a.fail(w, r, false, err)
			return
		}
		p.Maps = options.Maps
		if p.Event.BudgetDraft {
			p.Maps = budgetMaps
		}
		if p.Event.BracketVisible() {
			if err := a.loadPublicBracket(&p, r); err != nil {
				a.fail(w, r, false, err)
				return
			}
		}
	}
	a.render(w, p, http.StatusOK)
}

func (a *app) loadPublicBracket(p *page, r *http.Request) error {
	matches, err := queryMatches(a.db, " WHERE m.tournament_id=? ORDER BY m.stage,m.round_no,m.rowid", p.Event.ID)
	if err != nil {
		return err
	}
	p.Standings = groupStandings(matches)
	p.Query = strings.TrimSpace(r.URL.Query().Get("q"))
	p.RoundFilter = r.URL.Query().Get("round")
	ready := map[string]string{}
	if p.Event.BudgetDraft {
		rows, err := a.db.QueryContext(r.Context(), `SELECT m.id,CASE
          WHEN (SELECT count(*) FROM draft_moves WHERE room_id=r.id AND phase='civ')=2 THEN 'View match draft'
          WHEN EXISTS(SELECT 1 FROM draft_clocks WHERE room_id=r.id) THEN 'Live draft'
          ELSE 'Draft lobby' END
          FROM matches m LEFT JOIN draft_rooms r ON r.match_id=m.id WHERE m.tournament_id=?`, p.Event.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, label string
			if err := rows.Scan(&id, &label); err != nil {
				return err
			}
			ready[id] = label
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	seenRounds := map[int]bool{}
	p.StageFilter = r.URL.Query().Get("stage")
	p.MatchFilter = r.URL.Query().Get("results")
	seenStages := map[string]bool{}
	for _, m := range matches {
		if !seenStages[m.Stage] {
			seenStages[m.Stage] = true
			p.StageNames = append(p.StageNames, m.Stage)
		}
		if m.Round > 0 && !seenRounds[m.Round] {
			p.Rounds = append(p.Rounds, m.Round)
			seenRounds[m.Round] = true
		}
		if p.RoundFilter != "" && strconv.Itoa(m.Round) != p.RoundFilter || p.Query != "" && !strings.Contains(strings.ToLower(m.Player1+" "+m.Player2), strings.ToLower(p.Query)) ||
			p.MatchFilter == "mine" && !m.participant(p.Account.Player) || p.MatchFilter == "live" && ready[m.ID] != "Live draft" {
			continue
		}
		played := m.Winner != "" && !strings.EqualFold(m.Winner, "Unplayed")
		if (p.StageFilter != "" && p.StageFilter != m.Stage) ||
			(p.MatchFilter == "played" && !played) || (p.MatchFilter == "pending" && played) {
			continue
		}
		stage := m.Stage
		if m.Stage == "Playoffs" && m.Local {
			stage = fmt.Sprintf("Playoffs · Round %d", m.Round)
		} else if m.Local && p.Event.Kind == "league" && m.Round > 0 {
			stage = fmt.Sprintf("%s · Round %d", m.Stage, m.Round)
		}
		stages := &p.Stages
		if m.EventStatus == "active" && m.finished() {
			stages = &p.PlayedStages
		}
		if len(*stages) == 0 || (*stages)[len(*stages)-1].Name != stage {
			*stages = append(*stages, stageView{Name: stage, Lang: p.Lang})
		}
		last := len(*stages) - 1
		view := presentMatch(m, account{})
		view.BudgetDraft = p.Event.BudgetDraft && m.Format == "BO1" && m.First > 0 && m.Second > 0 &&
			(m.EventStatus == "active" || p.Event.finished())
		view.DraftLabel = ready[m.ID]
		if view.DraftLabel == "" || m.finished() {
			view.DraftLabel = "View match draft"
		} else if m.participant(p.Account.Player) && draftMoveOpen(m) && ready[m.ID] != "View match draft" {
			view.DraftLabel = "Open match draft"
		}
		(*stages)[last].Rows = append((*stages)[last].Rows, view)
	}
	return nil
}

func (a *app) leaderboard(w http.ResponseWriter, r *http.Request) {
	p := a.base(r, "Player records", "player-ranks", false)
	p.Query = strings.TrimSpace(r.URL.Query().Get("q"))
	p.PlayerSort = r.URL.Query().Get("sort")
	rows, err := a.db.Query(`SELECT id,name,elo,matches_played,tournaments_won,pc_1v1,pos FROM (
        SELECT *,row_number() OVER (ORDER BY CASE WHEN ?='titles' THEN tournaments_won END DESC,elo DESC,tournaments_won DESC,name,id) pos
        FROM players) WHERE instr(name_key,?)>0 ORDER BY pos LIMIT 200`, p.PlayerSort, nameKey(p.Query))
	if err != nil {
		a.fail(w, r, false, err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var player rankedPlayer
		if err := rows.Scan(&player.ID, &player.Name, &player.Elo, &player.Matches, &player.Titles, &player.Ranked, &player.Position); err != nil {
			a.fail(w, r, false, err)
			return
		}
		p.PlayerRanks = append(p.PlayerRanks, player)
	}
	if err := rows.Err(); err != nil {
		a.fail(w, r, false, err)
		return
	}
	a.render(w, p, 200)
}

func (a *app) predictions(w http.ResponseWriter, r *http.Request) {
	p := a.base(r, "Predictions", "prediction-history", false)
	if err := a.appendTable(&p, "Points leaderboard", []string{"Player", "Points"},
		"SELECT name,points FROM bettors ORDER BY points DESC,name LIMIT 100"); err != nil {
		a.fail(w, r, false, err)
		return
	}
	if err := a.loadPredictionHistory(&p, r.URL.Query().Get("person")); err != nil {
		a.fail(w, r, false, err)
		return
	}
	a.render(w, p, 200)
}

func (a *app) formats(w http.ResponseWriter, r *http.Request) {
	a.render(w, a.base(r, "Formats & tools", "formats", false), http.StatusOK)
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
	item := shownMatch{matchState: m, DisplayStatus: statusLabel(m.Status), ResultMaps: m.Maps}
	if m.EventStatus == "active" && m.finished() {
		item.FinishedActive = true
		if m.Winner == "Unplayed" {
			item.DisplayStatus = "Unplayed"
		} else if m.Score1 > 0 || m.Score2 > 0 {
			item.DisplayStatus = "Played"
		}
	}
	series, _ := strconv.Atoi(strings.TrimPrefix(m.Format, "BO"))
	item.ResultMax = series/2 + 1
	if m.EventStatus == "archived" && m.Status != "settled" && m.Status != "completed" {
		item.DisplayStatus = "Archived"
	}
	if m.Score1 != 0 || m.Score2 != 0 {
		item.Scores = fmt.Sprintf("%d–%d", m.Score1, m.Score2)
	}
	admin := who.Role == "admin"
	if m.reviewingResult() {
		var proposal resultProposal
		if json.Unmarshal([]byte(m.Proposal), &proposal) == nil && m.acceptedScore(proposal.resultReport) {
			first, second := m.Player1, m.Player2
			if m.Reporter == m.Second {
				first, second = second, first
			}
			item.Reports = append(item.Reports, showReport(first, proposal.resultReport))
			if proposal.Counter != nil {
				item.Reports = append(item.Reports, showReport(second, *proposal.Counter))
			}
			switch {
			case admin || m.Reporter == who.Player:
				item.ResultForm, item.HasFormScore = proposal.resultReport, true
			case proposal.Counter != nil:
				item.ResultForm, item.HasFormScore = *proposal.Counter, true
			}
			item.ResultRevision = resultRevision(m.Proposal)
		}
	}
	if admin && (m.Status == "settled" || m.archivedResult()) {
		item.ResultForm, item.HasFormScore = m.result(), m.acceptedScore(m.result())
	}
	item.CanEditDetails = admin && m.archivedResult()
	if m.mutable() && (admin || m.participant(who.Player)) {
		item.CanReport = admin || draftMoveOpen(m) || m.reviewingResult()
		item.CanReview = !admin && m.Status == "waiting_confirmation" && m.Reporter != who.Player && len(item.Reports) > 0
		item.CanReset = admin && (m.Status == "settled" || m.reviewingResult())
	}
	return item
}

func showReport(player string, report resultReport) shownReport {
	return shownReport{player, fmt.Sprintf("%d–%d", report.Score1, report.Score2), report}
}

func (a *app) loadFixtureCards(p *page, matches []matchState) error {
	for _, m := range matches {
		view := presentMatch(m, p.Account)
		if err := a.matchDraftStatus(&view); err != nil {
			return err
		}
		if p.Dashboard.Section == "matches" && m.EventStatus == "active" && !m.finished() && m.participant(p.Account.Player) {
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
	return nil
}

const playerFixtureScope = " WHERE (m.player1_id=? OR m.player2_id=?) AND COALESCE(t.status,'') NOT IN ('draft','registration')"
const playerActiveFixtures = "COALESCE(t.status,'')='active'"

func (a *app) dashboardMatchCounts(p *page) error {
	player := p.Account.Player
	total := 0
	err := a.db.QueryRow("SELECT count(*),count(CASE WHEN "+playerActiveFixtures+" THEN 1 END),"+
		"count(CASE WHEN "+playerActiveFixtures+" AND NOT "+finishedMatchSQL+" THEN 1 END) FROM matches m "+
		"LEFT JOIN tournaments t ON t.id=m.tournament_id"+playerFixtureScope, player, player).Scan(&total, &p.ActiveMatches, &p.Dashboard.Unfinished)
	p.ArchiveMatches = total - p.ActiveMatches
	p.Dashboard.Finished = p.ActiveMatches - p.Dashboard.Unfinished
	return err
}

func (a *app) dashboardMatches(p *page, pageNumber string) ([]matchState, error) {
	const pageSize = 20
	player := p.Account.Player
	if err := a.dashboardMatchCounts(p); err != nil {
		return nil, err
	}
	if !p.ShowArchive {
		return queryMatches(a.db, playerFixtureScope+" AND "+playerActiveFixtures+" ORDER BY "+finishedMatchSQL+",(m.id=?) DESC,t.name,m.round_no,m.rowid", player, player, p.ResultFocus)
	}
	scope := playerFixtureScope + " AND NOT (" + playerActiveFixtures + ")"
	args := []any{player, player}
	if p.Query != "" {
		scope += " AND instr(lower(m.player1||' '||m.player2||' '||coalesce(t.name,'')),lower(?))>0"
		args = append(args, p.Query)
		if err := a.db.QueryRow("SELECT count(*) FROM matches m LEFT JOIN tournaments t ON t.id=m.tournament_id"+scope, args...).Scan(&p.ArchiveMatches); err != nil {
			return nil, err
		}
	}
	p.ArchivePages = max(1, (p.ArchiveMatches+pageSize-1)/pageSize)
	current, _ := strconv.Atoi(pageNumber)
	p.ArchivePage = min(max(1, current), p.ArchivePages)
	if p.ArchivePage > 1 {
		p.ArchivePrevious = p.ArchivePage - 1
	}
	if p.ArchivePage < p.ArchivePages {
		p.ArchiveNext = p.ArchivePage + 1
	}
	const ordered = " ORDER BY COALESCE(NULLIF(m.settled_at,''),NULLIF(t.ends,''),t.starts,'') DESC,m.rowid DESC LIMIT ? OFFSET ?"
	return queryMatches(a.db, scope+ordered, append(args, pageSize, (p.ArchivePage-1)*pageSize)...)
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
	switch r.Form.Get("winner_side") {
	case "1":
		score1, score2 = 1, 0
	case "2":
		score1, score2 = 0, 1
	}
	return resultReport{Score1: score1, Score2: score2, Revision: r.Form.Get("revision"),
		Civ1: r.Form.Get("civ1"), Civ2: r.Form.Get("civ2"), Map: r.Form.Get("map")}
}

func (a *app) playerMatch(w http.ResponseWriter, r *http.Request) {
	p := a.account(r, false)
	if p.ID == 0 || p.MustChange || p.Role != "player" {
		http.Redirect(w, r, "/player", 303)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", 400)
		return
	}
	id, action := r.PathValue("id"), r.Form.Get("action")
	report := resultFrom(r)
	q := url.Values{"result": {id}}
	if action == "confirm" && report.Revision == "" {
		redirectToResult(w, r, "/player", id, q, "The reported result changed. Review it again before confirming.")
		return
	}
	if err := saveResult(a.db, p, id, action, report); err != nil {
		redirectToResult(w, r, "/player", id, q, businessError(err))
		return
	}
	message := "Result reported."
	var status string
	if err := a.db.QueryRow("SELECT status FROM matches WHERE id=?", id).Scan(&status); err == nil {
		switch status {
		case "settled":
			redirectToResult(w, r, "/player", id, q, "Result confirmed and recorded.")
			return
		case "waiting_confirmation":
			message = "Result reported. Waiting for your opponent."
		case "disputed":
			message = "Reports differ. The admin can review both scores."
		}
	}
	redirectToResult(w, r, "/player", id, q, message)
}

func redirectToResult(w http.ResponseWriter, r *http.Request, path, id string, query url.Values, message string) {
	query.Set("message", message)
	destination := url.URL{Path: path, RawQuery: query.Encode(), Fragment: "match-" + id}
	http.Redirect(w, r, destination.String(), http.StatusSeeOther)
}
