package main

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type playerDashboard struct {
	Section                    string
	Unfinished, Finished       int
	Tournaments                []event
	SavedLineups               []personalLineup
	LineupPrevious, LineupNext int
	DraftResets, Actions       []draftResetNotice
	TelegramPending            bool
	TelegramLinked             bool
}

type draftResetNotice struct {
	URL, Opponent, Tournament, Label, Action string
}

type personalLineup struct {
	Event, Seed, Created, Picks string
	Spent, Budget               int
}

func (a *app) playerPage(w http.ResponseWriter, r *http.Request) {
	p := a.base(r, "Player dashboard", "player", false)
	if p.Account.ID == 0 {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if p.Account.MustChange {
		http.Redirect(w, r, "/password", http.StatusSeeOther)
		return
	}
	a.presence.Store(p.Account.Player, time.Now())
	p.ResultFocus = r.URL.Query().Get("result")
	section := r.URL.Query().Get("view")
	switch section {
	case "matches", "archive", "stats", "lineups", "profile":
	default:
		section = "overview"
		if p.ResultFocus != "" {
			section = "matches"
		}
	}
	p.Dashboard.Section = section
	p.ShowArchive = section == "archive"
	if p.Lang == "fa" {
		p.Direction = "rtl"
	}
	w.Header().Set("Cache-Control", "private, no-store")
	if err := a.loadDraftResetNotices(r, &p); err != nil {
		a.fail(w, r, false, err)
		return
	}
	if r.URL.Query().Get("fragment") == "draft-resets" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := a.templates.ExecuteTemplate(w, "player-draft-resets", p); err != nil {
			a.fail(w, r, false, err)
		}
		return
	}
	if err := a.loadPlayerDashboard(r, &p); err != nil {
		a.fail(w, r, false, err)
		return
	}
	a.render(w, p, http.StatusOK)
}

func (a *app) loadDraftResetNotices(r *http.Request, p *page) error {
	rows, err := a.db.QueryContext(r.Context(), `SELECT m.id, opponent.name, t.name
		FROM matches m
		JOIN tournaments t ON t.id=m.tournament_id AND t.status='active'
		JOIN draft_rooms room ON room.match_id=m.id
		JOIN settings request ON request.key='draft_reset:'||m.id
		JOIN players opponent ON opponent.id=CASE WHEN m.player1_id=?1 THEN m.player2_id ELSE m.player1_id END
		WHERE (m.player1_id=?1 OR m.player2_id=?1) AND request.value=CAST(opponent.id AS TEXT)
		AND m.status IN ('pending','active','in_progress') ORDER BY t.name,m.round_no,m.id`, p.Account.Player)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var notice draftResetNotice
		if err := rows.Scan(&id, &notice.Opponent, &notice.Tournament); err != nil {
			return err
		}
		notice.URL = matchDraftPath(id) + "#draft-reset"
		p.Dashboard.DraftResets = append(p.Dashboard.DraftResets, notice)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	actions, err := a.db.QueryContext(r.Context(), `SELECT m.id, t.name,
      CASE WHEN m.player1_id=?1 THEN m.player2 ELSE m.player1 END, m.status
      FROM matches m JOIN tournaments t ON t.id=m.tournament_id AND t.status='active'
      LEFT JOIN draft_rooms room ON room.match_id=m.id
      LEFT JOIN draft_wait w ON w.room_id=room.id AND w.expires>unixepoch()
      WHERE (m.player1_id=?1 OR m.player2_id=?1) AND
       ((m.status='waiting_confirmation' AND m.reported_by<>?1)
        OR (m.status IN ('pending','active','in_progress') AND w.side=CASE WHEN m.player1_id=?1 THEN 2 ELSE 1 END))
      ORDER BY m.status='waiting_confirmation' DESC,m.round_no,m.id`, p.Account.Player)
	if err != nil {
		return err
	}
	defer actions.Close()
	for actions.Next() {
		var n draftResetNotice
		var id, status string
		if err := actions.Scan(&id, &n.Tournament, &n.Opponent, &status); err != nil {
			return err
		}
		n.Label, n.Action, n.URL = "Opponent ready", "Open match draft", matchDraftPath(id)
		if status == "waiting_confirmation" {
			n.Label, n.Action, n.URL = "Result needs your confirmation", "Review result", "/player?view=matches&result="+url.QueryEscape(id)+"#match-"+url.PathEscape(id)
		}
		p.Dashboard.Actions = append(p.Dashboard.Actions, n)
	}
	return actions.Err()
}

func (a *app) loadPlayerDashboard(r *http.Request, p *page) error {
	player := p.Account.Player
	if err := a.loadPlayerIdentity(r, &p.PlayerRecord, player); err != nil {
		return err
	}
	if p.Dashboard.Section == "matches" || p.ShowArchive {
		p.Query = strings.TrimSpace(r.URL.Query().Get("q"))
		matches, err := a.dashboardMatches(p, r.URL.Query().Get("page"))
		if err != nil {
			return err
		}
		if err := a.loadFixtureCards(p, matches); err != nil || p.ShowArchive {
			return err
		}
		return a.catalogs(p)
	}
	if err := a.dashboardMatchCounts(p); err != nil {
		return err
	}
	switch p.Dashboard.Section {
	case "lineups":
		return a.loadDashboardLineups(r, p)
	case "stats":
		return a.readPlayerMatches(r, &p.PlayerRecord)
	case "profile":
		if err := a.db.QueryRow("SELECT CAST(telegram_chat_id AS INTEGER)>0 FROM players WHERE id=?", player).Scan(&p.Dashboard.TelegramLinked); err != nil {
			return err
		}
		if err := a.db.QueryRow("SELECT EXISTS(SELECT 1 FROM settings WHERE key='telegram_verify:'||? AND json_extract(value,'$.expires')>unixepoch())", player).Scan(&p.Dashboard.TelegramPending); err != nil {
			return err
		}
		return a.loadDorhamProfile(r, p)
	default:
		return a.loadDashboardOverview(r, p)
	}
}

func (a *app) loadDashboardOverview(r *http.Request, p *page) error {
	if err := a.loadDorhamProfile(r, p); err != nil {
		return err
	}
	if err := a.readPlayerMatches(r, &p.PlayerRecord); err != nil {
		return err
	}
	player := p.Account.Player
	matches, err := queryMatches(a.db, playerFixtureScope+" AND "+playerActiveFixtures+" AND NOT "+finishedMatchSQL+
		" ORDER BY coalesce(m.status='waiting_confirmation' AND m.reported_by<>?,0) DESC,t.name,m.round_no,m.rowid LIMIT 3", player, player, player)
	if err != nil {
		return err
	}
	if err := a.loadFixtureCards(p, matches); err != nil {
		return err
	}
	target, err := currentSignup(a.db)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if target.key() != "" {
		p.RegistrationOpen, p.Event = true, target.event
		err := a.db.QueryRowContext(r.Context(), `SELECT decision FROM registrations
			WHERE player_id=? AND tournament_id IS ? AND signup_window=?
			ORDER BY (decision IN ('approved','pending')) DESC,id DESC LIMIT 1`,
			player, blank(target.ID), target.Window).Scan(&p.SignupStatus)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	rows, err := a.db.QueryContext(r.Context(), `SELECT t.id,t.name FROM tournaments t WHERE t.status='active' AND
		(EXISTS(SELECT 1 FROM registrations r WHERE r.tournament_id=t.id AND r.player_id=? AND r.decision='approved')
		OR EXISTS(SELECT 1 FROM matches m WHERE m.tournament_id=t.id AND (m.player1_id=? OR m.player2_id=?)))
		ORDER BY t.starts DESC,t.name`, player, player, player)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var tournament event
		if err := rows.Scan(&tournament.ID, &tournament.Name); err != nil {
			return err
		}
		p.Dashboard.Tournaments = append(p.Dashboard.Tournaments, tournament)
	}
	return rows.Err()
}

func (a *app) loadDashboardLineups(r *http.Request, p *page) error {
	player := p.Account.Player
	var err error
	p.PlayerLineup, err = a.playerLineup(player)
	if err != nil {
		return err
	}
	const pageSize = 12
	var total int
	if err := a.db.QueryRowContext(r.Context(), "SELECT count(*) FROM civ_picks WHERE player_id=?", player).Scan(&total); err != nil {
		return err
	}
	current, _ := strconv.Atoi(r.URL.Query().Get("page"))
	last := max(1, (total+pageSize-1)/pageSize)
	current = min(max(1, current), last)
	if current > 1 {
		p.Dashboard.LineupPrevious = current - 1
	}
	if current < last {
		p.Dashboard.LineupNext = current + 1
	}
	rows, err := a.db.QueryContext(r.Context(), `SELECT COALESCE(t.name,CASE WHEN c.signup_window<>'' THEN 'General registration' ELSE 'Legacy registration' END),
		c.seed,c.created,c.selection,c.spent,c.budget
		FROM civ_picks c LEFT JOIN tournaments t ON t.id=c.tournament_id WHERE c.player_id=?
		ORDER BY c.id DESC LIMIT ? OFFSET ?`, player, pageSize, (current-1)*pageSize)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var lineup personalLineup
		if err := rows.Scan(&lineup.Event, &lineup.Seed, &lineup.Created, &lineup.Picks, &lineup.Spent, &lineup.Budget); err != nil {
			return err
		}
		lineup.Picks = formatPicks(lineup.Picks)
		p.Dashboard.SavedLineups = append(p.Dashboard.SavedLineups, lineup)
	}
	return rows.Err()
}
