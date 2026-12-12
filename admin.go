package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

func (a *app) adminHome(w http.ResponseWriter, r *http.Request, who account) {
	p := a.base(r, "Admin dashboard", "admin-home", true)
	for _, q := range []struct{ title, path, query string }{
		{"Results to review", "/matches?filter=review", `SELECT count(*) FROM matches m JOIN tournaments t ON t.id=m.tournament_id
			WHERE t.status='active' AND m.status IN ('waiting_confirmation','disputed')`},
		{"Pending registrations", "/tournaments?registration_scope=all&decision=pending#registration", "SELECT count(*) FROM registrations WHERE decision='pending'"},
		{"Active tournaments", "/tournaments", "SELECT count(*) FROM tournaments WHERE status='active'"},
		{"Player records", "/players", "SELECT count(*) FROM players"},
	} {
		var n int
		if err := a.db.QueryRow(q.query).Scan(&n); err != nil {
			a.fail(w, r, true, err)
			return
		}
		p.Cards = append(p.Cards, card{q.title, countText(n), p.Prefix + q.path})
	}
	open, event := a.openRegistration()
	p.RegistrationOpen, p.Event = open, event
	if err := a.appendTable(&p, "Recent activity", []string{"Actor", "Action", "Record", "Date"}, "SELECT actor,action,target,occurred FROM audit ORDER BY id DESC LIMIT 8"); err != nil {
		a.fail(w, r, true, err)
		return
	}
	a.render(w, p, 200)
}

func (a *app) adminMatches(w http.ResponseWriter, r *http.Request, who account) {
	p := a.base(r, "Match manager", "admin-matches", true)
	_, botErr := botConfig()
	p.BotReady = botErr == nil
	p.Query = strings.TrimSpace(r.URL.Query().Get("q"))
	p.ResultFocus = r.URL.Query().Get("result")
	p.MatchEvent = r.URL.Query().Get("event")
	p.MatchFilter = r.URL.Query().Get("filter")
	if !r.URL.Query().Has("filter") && p.Query == "" && p.MatchEvent == "" && p.ResultFocus == "" {
		var active bool
		if err := a.db.QueryRow("SELECT EXISTS(SELECT 1 FROM tournaments WHERE status='active')").Scan(&active); err != nil {
			a.fail(w, r, true, err)
			return
		}
		if active {
			p.MatchFilter = "active"
		}
	}
	if p.MatchFilter == "" && p.Query == "review" {
		p.MatchFilter, p.Query = "review", ""
	}
	query := ` WHERE instr(lower(m.id||' '||m.player1||' '||m.player2||' '||m.stage),lower(?))>0 AND (?='' OR m.tournament_id=?)`
	switch p.MatchFilter {
	case "review":
		query += " AND t.status='active' AND m.status IN ('waiting_confirmation','disputed')"
	case "active":
		query += " AND t.status='active'"
	case "played":
		query += " AND t.status='active' AND " + finishedMatchSQL + " AND lower(m.winner)<>'unplayed'"
	case "unplayed":
		query += " AND t.status='active' AND " + finishedMatchSQL + " AND lower(m.winner)='unplayed'"
	case "unreported":
		query += " AND t.status='active' AND m.status IN ('pending','active','in_progress') AND m.player1_id IS NOT NULL AND m.player2_id IS NOT NULL"
	case "archive":
		query += " AND COALESCE(t.status,'') NOT IN ('active','draft','registration')"
	default:
		p.MatchFilter = ""
	}
	args := []any{p.Query, p.MatchEvent, p.MatchEvent}
	if err := a.db.QueryRow("SELECT count(*) FROM matches m LEFT JOIN tournaments t ON t.id=m.tournament_id"+query, args...).Scan(&p.MatchCount); err != nil {
		a.fail(w, r, true, err)
		return
	}
	const size = 25
	p.MatchPages = max(1, (p.MatchCount+size-1)/size)
	num, _ := strconv.Atoi(r.URL.Query().Get("page"))
	p.MatchPage = min(max(num, 1), p.MatchPages)
	filters := url.Values{"q": {p.Query}, "event": {p.MatchEvent}, "filter": {p.MatchFilter}}
	pageLink := func(n int) string { filters.Set("page", strconv.Itoa(n)); return "?" + filters.Encode() }
	if p.MatchPage > 1 {
		p.PrevURL = pageLink(p.MatchPage - 1)
	}
	if p.MatchPage < p.MatchPages {
		p.NextURL = pageLink(p.MatchPage + 1)
	}
	p.ListQuery = pageLink(p.MatchPage)
	query += " ORDER BY t.status='active' DESC,m.status IN ('waiting_confirmation','disputed') DESC," + finishedMatchSQL +
		",lower(m.winner)='unplayed',m.rowid DESC"
	matches, err := queryMatches(a.db, query+" LIMIT ? OFFSET ?", append(args, size, (p.MatchPage-1)*size)...)
	if err != nil {
		a.fail(w, r, true, err)
		return
	}
	_, _, fixtureErr := editableRoster(a.db, p.MatchEvent)
	for _, m := range matches {
		view := presentMatch(m, who)
		view.CanEditFixture = fixtureErr == nil && m.Local && m.Status == "pending"
		if err := a.matchDraftStatus(&view); err != nil {
			a.fail(w, r, true, err)
			return
		}
		if view.BudgetDraft && (view.CanReport || view.CanEditDetails) {
			for i, player := range []int64{m.First, m.Second} {
				view.BudgetCivs[i], err = lineupCardsExcept(a.db, m.Event, player, m.ID)
				if err != nil {
					a.fail(w, r, true, err)
					return
				}
			}
		}
		p.Matches = append(p.Matches, view)
	}
	if err = a.catalogs(&p); err != nil {
		a.fail(w, r, true, err)
		return
	}
	a.render(w, p, 200)
}

func (a *app) adminMatch(w http.ResponseWriter, r *http.Request, who account) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", 400)
		return
	}
	id := r.PathValue("id")
	message := "Match updated."
	if r.Form.Get("action") == "fixture_format" {
		eventID, err := changeFixtureFormat(a.db, who, id, r.Form.Get("format"))
		if err != nil {
			message = businessError(err)
		}
		redirectToResult(w, r, a.adminPrefix()+"/matches", id, url.Values{"event": {eventID}}, message)
		return
	}
	action := r.Form.Get("action")
	if err := saveResult(a.db, who, id, action, resultFrom(r)); err != nil {
		message = businessError(err)
	} else if action == "reset_match" {
		message = "Match reset. Draft and recorded result cleared."
	} else if action == "reset" {
		message = "Match returned to pending. Draft kept."
	} else if action == "unplayed" {
		message = "Match closed without a result."
	}
	q := url.Values{"result": {id}}
	if r.URL.Query().Has("page") {
		for _, k := range []string{"page", "filter", "event", "q"} {
			q.Set(k, r.URL.Query().Get(k))
		}
	} else if eventID := r.Form.Get("event"); eventID != "" {
		q.Set("event", eventID)
	} else {
		q.Set("q", id)
	}
	redirectToResult(w, r, a.adminPrefix()+"/matches", id, q, message)
}

func (a *app) tournamentForm(r *http.Request) (page, error) {
	p := a.base(r, "Manage tournaments", "admin-tournaments", true)
	var err error
	p.Events, err = a.getEvents(true)
	if err != nil {
		return p, err
	}
	p.Players, err = roster(a.db)
	if err != nil {
		return p, err
	}
	p.SignupCandidates, err = generalRosterCandidates(a.db)
	if err != nil {
		return p, err
	}
	p.EventKind, p.GroupFormat, p.PlayoffFormat, p.GroupSize = "league", "BO1", "BO3", "8"
	err = a.loadTournamentControl(r, &p)
	return p, err
}

func (a *app) adminTournaments(w http.ResponseWriter, r *http.Request, who account) {
	p, err := a.tournamentForm(r)
	if err != nil {
		a.fail(w, r, true, err)
		return
	}
	a.render(w, p, 200)
}

func (a *app) createTournament(w http.ResponseWriter, r *http.Request, who account) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", 400)
		return
	}
	p, err := a.tournamentForm(r)
	if err != nil {
		a.fail(w, r, true, err)
		return
	}
	p.EventName = strings.TrimSpace(r.Form.Get("name"))
	p.EventKind, p.GroupFormat, p.PlayoffFormat, p.GroupSize = r.Form.Get("kind"), r.Form.Get("format"), r.Form.Get("playoff"), r.Form.Get("group_size")
	p.FinalFormat = r.Form.Get("final")
	if p.EventKind == "custom" {
		p.GroupFormat, p.PlayoffFormat, p.FinalFormat, p.GroupSize = "BO1", "BO3", "", "8"
	}
	p.SelectedMaps = selectedMapNames(r.Form["maps"])
	p.Selected = make(map[int64]bool)
	for _, id := range r.Form["players"] {
		if n, err := strconv.ParseInt(id, 10, 64); err == nil {
			p.Selected[n] = true
		}
	}
	if r.Form.Get("include_general_roster") == "1" {
		for id := range p.SignupCandidates {
			p.Selected[id] = true
		}
	}
	var players []entry
	for _, candidate := range p.Players {
		if p.Selected[candidate.ID] {
			players = append(players, candidate)
		}
	}
	if len(p.EventName) < 3 || len(p.EventName) > 100 || !validSeries(p.GroupFormat) || !validSeries(p.PlayoffFormat) ||
		(p.FinalFormat != "" && !validSeries(p.FinalFormat)) ||
		(p.EventKind != "league" && p.EventKind != "world cup" && p.EventKind != "knockout" && p.EventKind != "custom") || integer(p.GroupSize) < 2 || integer(p.GroupSize) > 16 {
		p.Problem = "Enter an event name, a supported format, and a group size between 2 and 16."
		a.render(w, p, 400)
		return
	}
	maps, err := validateMapNames(p.MapCatalog, p.SelectedMaps, nil)
	if err != nil {
		p.Problem = businessError(err)
		a.render(w, p, 400)
		return
	}
	metadata := eventOptions{Group: p.GroupFormat, Playoff: p.PlayoffFormat, Final: p.FinalFormat, Size: integer(p.GroupSize), Maps: maps}
	var plan []plannedMatch
	if len(players) >= 2 && p.EventKind != "custom" {
		plan, err = planMatches(p.EventKind, p.GroupFormat, p.PlayoffFormat, metadata.Size, players)
		if err != nil {
			p.Problem = businessError(err)
			a.render(w, p, 400)
			return
		}
		if p.EventKind == "knockout" && p.FinalFormat != "" {
			plan[len(plan)-1].Format = p.FinalFormat
		}
		if r.Form.Get("action") == "preview" {
			p.PreviewLimit = len(plan)
			p.Preview = plan[:min(16, len(plan))]
			a.render(w, p, 200)
			return
		}
	} else if r.Form.Get("action") == "preview" {
		p.Problem = "Select at least two players and a bracket format to preview fixtures."
		a.render(w, p, 400)
		return
	}
	id := newToken(9)
	if err := a.storeTournament(id, who, p.EventName, p.EventKind, metadata, plan, players); err != nil {
		a.fail(w, r, true, err)
		return
	}
	tournamentRedirect(w, r, p.Prefix, id, "manage-event", "Tournament draft created.")
}

type eventOptions struct {
	Group, Playoff, Final string
	Size                  int
	Maps                  []string `json:",omitempty"`
}

func (a *app) storeTournament(id string, who account, name, kind string, options eventOptions, plan []plannedMatch, players []entry) error {
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("INSERT INTO tournaments(id,name,kind,status,metadata) VALUES(?,?,?,'draft',?)", id, name, kind, jsonText(options)); err != nil {
		return err
	}
	if err = insertPlan(tx, id, plan); err != nil {
		return err
	}
	for _, player := range players {
		if err := addRosterPlayer(tx, id, player.ID); err != nil {
			return err
		}
	}
	if err = audit(tx, who.Name, "create_tournament", id, name); err != nil {
		return err
	}
	return tx.Commit()
}

func (a *app) tournamentAction(w http.ResponseWriter, r *http.Request, who account) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", 400)
		return
	}
	verb, id := r.Form.Get("action"), r.PathValue("id")
	message := "Tournament updated."
	var err error
	switch verb {
	case "save_group":
		err = saveEventGroup(a.db, who, id, r.Form.Get("group_url"))
	case "finish_group_event":
		err = finishGroupEvent(a.db, who, id, r.Form.Get("winner"), r.Form.Get("runner_up"))
	case "save_maps":
		err = changeTournamentMaps(a.db, who, id, selectedMapNames(r.Form["maps"]))
	case "add_player", "create_player":
		err = changeRoster(a.db, who, id, verb, r.Form)
	default:
		err = changeTournament(a.db, who, id, verb)
	}
	if err != nil {
		message = businessError(err)
	}
	if err == nil && (verb == "delete_draft" || verb == "archive" || verb == "finish_group_event") {
		id = ""
	}
	section := "manage-event"
	if verb == "add_player" || verb == "create_player" {
		section = "registration"
	}
	tournamentRedirect(w, r, a.adminPrefix(), id, section, message)
}

func changeTournament(db *sql.DB, who account, id, verb string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status, kind, raw string
	var matches int
	err = tx.QueryRow(`SELECT status,kind,metadata,(SELECT count(*) FROM matches WHERE tournament_id=tournaments.id)
		FROM tournaments WHERE id=?`, id).Scan(&status, &kind, &raw, &matches)
	if err != nil {
		return err
	}
	budget, err := budgetDraftEvent(tx, id)
	if err != nil {
		return err
	}
	switch verb {
	case "delete_draft":
		if err := deleteTournamentDraft(tx, id, status); err != nil {
			return err
		}
	case "feature":
		if err := featureEvent(tx, id); err != nil {
			return err
		}
	case "unfeature":
		if _, err := tx.Exec("DELETE FROM settings WHERE key='featured_tournament' AND value=?", id); err != nil {
			return err
		}
	case "open_registration":
		if budget {
			return errors.New("The imported league already has a finalized roster.")
		}
		if status != "draft" && status != "registration" {
			return errors.New("registration can be opened on a draft tournament")
		}
		var published bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM settings WHERE key='event_bracket:'||? AND value='1')", id).Scan(&published); err != nil {
			return err
		}
		if published {
			return errors.New("Hide the published bracket before reopening registration.")
		}
		if signup, err := currentSignup(tx); !errors.Is(err, sql.ErrNoRows) && (err != nil || signup.ID != id) {
			if err != nil {
				return err
			}
			return errors.New("registration is already open for another roster")
		}
		if _, err := tx.Exec("UPDATE tournaments SET status='registration' WHERE id=?", id); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO settings VALUES('registration_event',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, id); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM settings WHERE key='registration_window'"); err != nil {
			return err
		}
		if err := featureEvent(tx, id); err != nil {
			return err
		}
	case "close_registration":
		if _, err := tx.Exec("DELETE FROM settings WHERE key='registration_event' AND value=?", id); err != nil {
			return err
		}
		if status == "registration" {
			if err := featureEvent(tx, id); err != nil {
				return err
			}
		}
	case "generate_fixtures", "publish_bracket", "activate", "start_group_event":
		if status != "draft" && status != "registration" {
			return errors.New("Only a draft or registration tournament can publish fixtures or start.")
		}
		if verb == "publish_bracket" {
			var open bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM settings WHERE key='registration_event' AND value=?)", id).Scan(&open); err != nil {
				return err
			}
			if open {
				return errors.New("Close registration before publishing the bracket.")
			}
		}
		if verb == "generate_fixtures" {
			if _, _, err := editableRoster(tx, id); err != nil {
				return err
			}
		}
		if kind == "custom" && (verb == "publish_bracket" || verb == "generate_fixtures") {
			return errors.New("Custom events use registration without a generated bracket.")
		}
		if verb == "start_group_event" || kind == "custom" {
			var linked bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM settings WHERE key='event_group:'||? AND value<>'')", id).Scan(&linked); err != nil {
				return err
			}
			if (kind != "custom" && !linked) || matches != 0 {
				return errors.New("Group-only events need a group link and an empty bracket.")
			}
		} else if matches == 0 {
			roster, err := approvedRoster(tx, id)
			if err != nil {
				return err
			}
			var opts eventOptions
			if err := json.Unmarshal([]byte(raw), &opts); err != nil {
				return err
			}
			plan, err := planMatches(kind, opts.Group, opts.Playoff, opts.Size, roster)
			if err != nil {
				return err
			}
			if kind == "knockout" && validSeries(opts.Final) {
				plan[len(plan)-1].Format = opts.Final
			}
			if err = insertPlan(tx, id, plan); err != nil {
				return err
			}
		}
		if verb == "generate_fixtures" {
			break
		}
		if err := featureEvent(tx, id); err != nil {
			return err
		}
		if verb == "publish_bracket" {
			if err := setEventSetting(tx, "event_bracket:"+id, "1"); err != nil {
				return err
			}
			break
		}
		if _, err := tx.Exec("UPDATE tournaments SET status='active',starts=CASE WHEN starts='' THEN date('now') ELSE starts END WHERE id=?", id); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM settings WHERE key='registration_event' AND value=?", id); err != nil {
			return err
		}
		if verb != "start_group_event" && kind != "custom" {
			if err := setEventSetting(tx, "event_bracket:"+id, "1"); err != nil {
				return err
			}
		}
		if budget {
			if _, err := tx.Exec("DELETE FROM settings WHERE key='registration_window' AND value='legacy-registration'"); err != nil {
				return err
			}
		}
	case "unpublish_bracket":
		if status != "draft" && status != "registration" {
			return errors.New("A tournament in progress keeps its public fixtures.")
		}
		if err := setEventSetting(tx, "event_bracket:"+id, ""); err != nil {
			return err
		}
	case "playoffs":
		if status != "active" || kind != "world cup" {
			return errors.New("playoffs require an active World Cup tournament")
		}
		var opts eventOptions
		if err := json.Unmarshal([]byte(raw), &opts); err != nil {
			return err
		}
		if err := makePlayoffs(tx, id, opts.Playoff, opts.Final); err != nil {
			return err
		}
	case "archive":
		if status != "active" {
			return errors.New("only an active tournament can be archived")
		}
		if err := archiveEvent(tx, id, kind); err != nil {
			return err
		}
	default:
		return errors.New("unknown tournament action")
	}
	if err := audit(tx, who.Name, verb, id, ""); err != nil {
		return err
	}
	return tx.Commit()
}

func approvedRoster(q draftDB, event string) ([]entry, error) {
	rows, err := q.Query(`SELECT p.id,p.name,p.elo FROM players p JOIN registrations r ON r.player_id=p.id
		WHERE r.tournament_id=? AND r.decision='approved' AND lower(p.status)<>'banned' ORDER BY p.elo DESC,p.name`, event)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var roster []entry
	for rows.Next() {
		var e entry
		if err := rows.Scan(&e.ID, &e.Name, &e.Elo); err != nil {
			return nil, err
		}
		roster = append(roster, e)
	}
	return roster, rows.Err()
}

func makePlayoffs(tx *sql.Tx, event, format, final string) error {
	current, err := queryMatches(tx, " WHERE m.tournament_id=? ORDER BY m.round_no,m.rowid", event)
	if err != nil {
		return err
	}
	for _, m := range current {
		if m.Stage == "Playoffs" {
			return errors.New("playoffs already exist")
		}
		if m.Status != "settled" {
			return errors.New("settle or mark all group matches unplayed first")
		}
	}
	var finalist []entry
	counts := map[string]int{}
	for _, s := range groupStandings(current) {
		if counts[s.Stage] < 2 && s.ID > 0 {
			finalist = append(finalist, entry{ID: s.ID, Name: s.Name, Elo: s.Wins*100 + s.Difference})
			counts[s.Stage]++
		}
	}
	if len(finalist) < 2 || !validSeries(format) {
		return errors.New("could not determine playoff seeds")
	}
	sort.SliceStable(finalist, func(i, j int) bool { return finalist[i].Elo > finalist[j].Elo })
	plan := planKnockout(finalist, format)
	if validSeries(final) {
		plan[len(plan)-1].Format = final
	}
	return insertPlan(tx, event, plan)
}

func archiveEvent(tx *sql.Tx, event, kind string) error {
	matches, err := queryMatches(tx, " WHERE m.tournament_id=? ORDER BY m.round_no DESC,m.rowid", event)
	if err != nil {
		return err
	}
	var winner, runner string
	for _, m := range matches {
		if m.Status != "settled" {
			return errors.New("settle or mark remaining matches unplayed before archiving")
		}
		if m.Stage == "Playoffs" && m.Next == "" {
			winner = m.Winner
			runner = m.Player2
			if nameKey(winner) == nameKey(runner) {
				runner = m.Player1
			}
		}
	}
	if kind == "world cup" && winner == "" {
		return errors.New("complete the playoff bracket before archiving")
	}
	if winner == "" && kind == "league" {
		standings := groupStandings(matches)
		sort.SliceStable(standings, func(i, j int) bool {
			a, b := standings[i], standings[j]
			if a.Wins != b.Wins {
				return a.Wins > b.Wins
			}
			return a.Difference > b.Difference
		})
		if len(standings) > 1 {
			winner, runner = standings[0].Name, standings[1].Name
		}
	}
	if winner == "Unplayed" {
		winner, runner = "", ""
	}
	if _, err := tx.Exec("UPDATE tournaments SET status='archived',ends=date('now'),winner=?,runner_up=? WHERE id=?", winner, runner, event); err != nil {
		return err
	}
	if winner != "" {
		if _, err := tx.Exec("UPDATE players SET tournaments_won=tournaments_won+1 WHERE name_key=?", nameKey(winner)); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("UPDATE matches SET status='archived' WHERE tournament_id=?", event); err != nil {
		return err
	}
	_, err = tx.Exec("DELETE FROM settings WHERE key='registration_event' AND value=?", event)
	return err
}

type registrationRow struct {
	ID                                              int64
	Name, World, Telegram, Decision, Event, Created string
	Editable                                        bool
}

func (a *app) adminRegistrations(w http.ResponseWriter, r *http.Request, who account) {
	q := r.URL.Query()
	q.Set("registration_scope", "all")
	destination := url.URL{Path: a.adminPrefix() + "/tournaments", RawQuery: q.Encode(), Fragment: "registration"}
	http.Redirect(w, r, destination.String(), http.StatusSeeOther)
}

const registrationScopeSQL = `(?='all' OR (?='general' AND r.tournament_id IS NULL) OR (?='event' AND r.tournament_id=?))`

func (a *app) loadAdminRegistrations(r *http.Request, p *page) error {
	p.RegistrationOpen, p.Event = a.openRegistration()
	p.RegistrationFilter = r.URL.Query().Get("decision")
	p.Query = strings.TrimSpace(r.URL.Query().Get("q"))
	p.RegistrationScope = r.URL.Query().Get("registration_scope")
	if p.RegistrationScope != "all" && p.RegistrationScope != "general" {
		p.RegistrationScope = "general"
		if p.ManagedEvent.ID != "" {
			p.RegistrationScope = "event"
		}
	}
	if err := a.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM settings WHERE key='last_registration_window'),
		EXISTS(SELECT 1 FROM registrations WHERE decision='imported' AND player_id IS NOT NULL)`).
		Scan(&p.CanReopenSignup, &p.CanReopenLegacy); err != nil {
		return err
	}
	rows, err := a.db.Query(`SELECT r.id,r.player_name,r.world_id,r.telegram,r.decision,
		COALESCE(t.name,CASE WHEN r.signup_window<>'' THEN 'General sign-up' ELSE 'Legacy registration' END),r.created,
		(CASE WHEN t.id IS NULL THEN r.signup_window<>'' AND
			(r.decision='pending' OR r.signup_window=COALESCE((SELECT value FROM settings WHERE key='last_registration_window'),''))
		ELSE t.status IN ('draft','registration') AND NOT EXISTS(SELECT 1 FROM settings
			WHERE (key='event_bracket:'||t.id AND value='1') OR key='budget_draft:'||t.id) END)
		FROM registrations r LEFT JOIN tournaments t ON t.id=r.tournament_id
		WHERE `+registrationScopeSQL+` AND (?='' OR r.decision=?) AND instr(lower(r.player_name||' '||r.world_id||' '||r.telegram),lower(?))>0
		ORDER BY r.decision='pending' DESC,r.id DESC LIMIT 300`,
		p.RegistrationScope, p.RegistrationScope, p.RegistrationScope, p.ManagedEvent.ID, p.RegistrationFilter, p.RegistrationFilter, p.Query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var reg registrationRow
		if err := rows.Scan(&reg.ID, &reg.Name, &reg.World, &reg.Telegram, &reg.Decision, &reg.Event, &reg.Created, &reg.Editable); err != nil {
			return err
		}
		p.Registration = append(p.Registration, reg)
	}
	return rows.Err()
}

func (a *app) setSignup(w http.ResponseWriter, r *http.Request, who account) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}
	action := r.Form.Get("action")
	message := "Public registration updated."
	var err error
	if action == "reopen_legacy" {
		_, err = reopenLegacyRegistration(a.db, who)
	} else {
		err = changeSignupNamed(a.db, who, action, strings.TrimSpace(r.Form.Get("name")))
	}
	if err != nil {
		message = businessError(err)
	}
	tournamentRedirect(w, r, a.adminPrefix(), r.Form.Get("event"), "registration", message)
}

func changeSignup(db *sql.DB, who account, action string) error {
	return changeSignupNamed(db, who, action, "")
}

func changeSignupNamed(db *sql.DB, who account, action, name string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	switch action {
	case "open_general", "reopen_general":
		if err := requireClosedSignup(tx, ""); err != nil {
			return err
		}
		window := newToken(18)
		if action == "reopen_general" {
			if err := tx.QueryRow("SELECT value FROM settings WHERE key='last_registration_window'").Scan(&window); err != nil {
				return err
			}
		}
		if err := setGeneralWindow(tx, window, name, action == "open_general"); err != nil {
			return err
		}
	case "close":
		target, err := currentSignup(tx)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if target.Window != "" {
			if err := setEventSetting(tx, "closed_registration_name", target.Name); err != nil {
				return err
			}
		} else if target.ID != "" {
			if err := featureEvent(tx, target.ID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec("DELETE FROM settings WHERE key IN ('registration_window','registration_event')"); err != nil {
			return err
		}
	case "clear_home_update":
		if err := setEventSetting(tx, "closed_registration_name", ""); err != nil {
			return err
		}
	default:
		return errors.New("unknown registration action")
	}
	if err := audit(tx, who.Name, "registration_"+action, "public signup", ""); err != nil {
		return err
	}
	return tx.Commit()
}

func (a *app) registrationAction(w http.ResponseWriter, r *http.Request, who account) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", 400)
		return
	}
	id, action := r.PathValue("id"), r.Form.Get("action")
	message := "Registration updated."
	if err := changeRegistration(a.db, who, id, action, r.Form.Get("confirm_name")); err != nil {
		message = businessError(err)
	}
	tournamentRedirect(w, r, a.adminPrefix(), r.Form.Get("event"), "registration", message)
}

func changeRegistration(db *sql.DB, who account, id, action, confirmation string) error {
	if action != "approved" && action != "rejected" && action != "removed" {
		return errors.New("unknown registration action")
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var name, world, telegram, status, initialHash, eventID, window string
	var player sql.NullInt64
	err = tx.QueryRow(`SELECT player_name,world_id,telegram,decision,player_id,initial_hash,COALESCE(tournament_id,''),signup_window
		FROM registrations WHERE id=?`, id).
		Scan(&name, &world, &telegram, &status, &player, &initialHash, &eventID, &window)
	if err != nil {
		return err
	}
	if status != "pending" && !(status == "approved" && action == "removed") {
		return errors.New("this registration was already reviewed")
	}
	if action == "removed" && (status != "approved" || strings.TrimSpace(confirmation) != name) {
		return errors.New("Type the registered player’s name to confirm removal.")
	}
	var kind string
	var options eventOptions
	if eventID != "" {
		kind, options, err = editableRoster(tx, eventID)
		if err != nil {
			return err
		}
		if err := seedDraftRoster(tx, eventID); err != nil {
			return err
		}
	} else if action == "removed" || window == "" {
		var current string
		if err := tx.QueryRow("SELECT COALESCE((SELECT value FROM settings WHERE key='last_registration_window'),'')").Scan(&current); err != nil {
			return err
		}
		if window == "" || window != current {
			return errors.New("This registration roster is no longer editable.")
		}
	}
	if action == "approved" && !player.Valid {
		var current int64
		var currentName string
		err = tx.QueryRow("SELECT id,name FROM players WHERE (?<>'' AND world_digits(world_id)=?) OR name_key=? LIMIT 1", world, world, nameKey(name)).Scan(&current, &currentName)
		if errors.Is(err, sql.ErrNoRows) {
			res, err := tx.Exec("INSERT INTO players(world_id,name,name_key,telegram_handle) VALUES(?,?,?,?)", blank(world), name, nameKey(name), telegram)
			if err != nil {
				return err
			}
			current, err = res.LastInsertId()
			if err != nil {
				return err
			}
			if initialHash != "" {
				if _, err := tx.Exec(`INSERT INTO accounts(username,password_hash,role,player_id)
					VALUES(?,?,'player',?)`, name, initialHash, current); err != nil {
					return err
				}
			}
		} else if err != nil {
			return err
		} else if nameKey(name) != nameKey(currentName) {
			return errors.New("this AoE4 World ID belongs to a different player name")
		} else if initialHash != "" {
			return errors.New("this player already exists and must sign in before registering")
		}
		player = sql.NullInt64{Int64: current, Valid: true}
	}
	if action == "approved" {
		res, err := tx.Exec(`UPDATE players SET world_id=COALESCE(world_id,?),
			telegram_handle=CASE WHEN telegram_handle='' THEN ? ELSE telegram_handle END
			WHERE id=? AND lower(status)<>'banned' AND (?='' OR world_id IS NULL OR world_digits(world_id)=?)`,
			blank(world), telegram, player, world, world)
		if err != nil {
			return err
		}
		if count, _ := res.RowsAffected(); count != 1 {
			return errors.New("the player's status or AoE4 World ID changed after signup")
		}
	}
	if _, err = tx.Exec("UPDATE registrations SET decision=?,player_id=?,initial_hash='' WHERE id=?", action, player, id); err != nil {
		return err
	}
	if eventID != "" && action != "rejected" {
		if err := refreshDraftFixtures(tx, eventID, kind, options); err != nil {
			return err
		}
	}
	if err = audit(tx, who.Name, "registration_"+action, id, ""); err != nil {
		return err
	}
	return tx.Commit()
}

func (a *app) adminPlayers(w http.ResponseWriter, r *http.Request, who account) {
	p := a.base(r, "Players", "admin-players", true)
	p.Query = strings.TrimSpace(r.URL.Query().Get("q"))
	err := a.appendTable(&p, "Player records", []string{"ID", "Player", "AoE4 World", "Telegram", "Rating", "Status", "Login"},
		`SELECT p.id,p.name,world_digits(COALESCE(p.world_id,'')),p.telegram_handle,p.elo,CASE WHEN lower(trim(p.status))='zzz' THEN 'Inactive' ELSE p.status END,COALESCE(a.username,'')
		FROM players p LEFT JOIN accounts a ON a.player_id=p.id WHERE instr(lower(p.name||' '||world_digits(COALESCE(p.world_id,''))||' '||p.telegram_handle),lower(?))>0 ORDER BY p.name`, strings.TrimPrefix(p.Query, "@"))
	if err != nil {
		a.fail(w, r, true, err)
		return
	}
	a.render(w, p, 200)
}

func (a *app) playerAction(w http.ResponseWriter, r *http.Request, who account) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", 400)
		return
	}
	id := r.PathValue("id")
	message := "Player updated."
	switch r.Form.Get("action") {
	case "access":
		p := a.base(r, "Player sign-in setup", "player-access", true)
		var err error
		p.LoginName, p.Password, err = issuePlayerPIN(a.db, who, id, r.Form.Get("username"))
		if err != nil {
			p.Problem = businessError(err)
			a.render(w, p, 409)
			return
		}
		a.render(w, p, 200)
		return
	case "update":
		rating, err := strconv.Atoi(r.Form.Get("elo"))
		if err != nil || rating < 0 || rating > 10000 {
			message = "Enter a rating between 0 and 10000."
		} else if err := updatePlayerRating(a.db, who, id, rating); err != nil {
			message = businessError(err)
		}
	default:
		message = "Unknown player action."
	}
	redirect(w, r, a.adminPrefix()+"/players", message)
}

func updatePlayerRating(db *sql.DB, who account, id string, rating int) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec("UPDATE players SET elo=? WHERE id=?", rating, id)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return sql.ErrNoRows
	}
	if err := audit(tx, who.Name, "update_player", id, fmt.Sprintf("Rating %d", rating)); err != nil {
		return err
	}
	return tx.Commit()
}

func (a *app) adminSettings(w http.ResponseWriter, r *http.Request, who account) {
	p := a.base(r, "Catalogs and integrations", "admin-settings", true)
	p.TelegramStatus = "Setup required"
	if _, err := botConfig(); err == nil {
		p.TelegramStatus = "Apps Script relay configured"
	} else if relay, err := configuredRelay(); err == nil && relay.endpoint != "" {
		p.TelegramStatus = "Relay configured · awaiting webhook"
	}
	p.RegistrationOpen, p.Event = a.openRegistration()
	var err error
	p.DraftBudgets, p.DraftPaused, err = draftConfig(a.db)
	if err != nil {
		a.fail(w, r, true, err)
		return
	}
	if err := a.catalogs(&p); err != nil {
		a.fail(w, r, true, err)
		return
	}
	p.MapCatalog, err = listMapCatalog(a.db)
	if err != nil {
		a.fail(w, r, true, err)
		return
	}
	for _, t := range []struct {
		title   string
		columns []string
		query   string
	}{
		{"Prediction polls", []string{"Match", "Player 1", "Player 2", "Status"}, "SELECT COALESCE(match_id,''),player1,player2,status FROM prediction_polls ORDER BY rowid DESC LIMIT 60"},
	} {
		if err := a.appendTable(&p, t.title, t.columns, t.query); err != nil {
			a.fail(w, r, true, err)
			return
		}
	}
	a.render(w, p, 200)
}

func (a *app) updateSettings(w http.ResponseWriter, r *http.Request, who account) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", 400)
		return
	}
	kind, name := r.Form.Get("action"), strings.TrimSpace(r.Form.Get("name"))
	var err error
	if kind == "draft" {
		err = updateDraftConfig(a.db, who, r.Form)
	} else {
		err = changeCatalog(a.db, who, r, kind, name)
	}
	msg := "Settings saved."
	if err != nil {
		msg = businessError(err)
	}
	if kind == "map" || kind == "edit_map" {
		destination := url.URL{Path: a.adminPrefix() + "/settings", RawQuery: url.Values{"message": {msg}}.Encode(), Fragment: "map-catalog"}
		http.Redirect(w, r, destination.String(), http.StatusSeeOther)
		return
	}
	redirect(w, r, a.adminPrefix()+"/settings", msg)
}

func changeCatalog(db *sql.DB, who account, r *http.Request, kind, name string) error {
	if name == "" || len(name) > 80 {
		return errors.New("enter a valid name")
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	switch kind {
	case "civ":
		cost, err := strconv.Atoi(r.Form.Get("cost"))
		tier := strings.TrimSpace(r.Form.Get("tier"))
		if err != nil || cost < 0 || cost > 20 || len(tier) > 30 {
			return errors.New("enter a cost between 0 and 20")
		}
		_, err = tx.Exec(`INSERT INTO civs VALUES(?,?,?,?) ON CONFLICT(name) DO UPDATE SET cost=excluded.cost,tier=excluded.tier,enabled=excluded.enabled`,
			name, cost, tier, r.Form.Get("enabled") == "1")
		if err != nil {
			return err
		}
	case "map", "edit_map":
		if err := saveMapRecord(tx, r.Form, name, kind); err != nil {
			return err
		}
	default:
		return errors.New("unknown catalog action")
	}
	if err := audit(tx, who.Name, "update_"+kind, name, time.Now().UTC().Format(time.DateOnly)); err != nil {
		return err
	}
	return tx.Commit()
}

func (a *app) adminAudit(w http.ResponseWriter, r *http.Request, who account) {
	p := a.base(r, "Audit history", "tables", true)
	if err := a.appendTable(&p, "Recent changes", []string{"Actor", "Action", "Record", "Details", "UTC"},
		"SELECT actor,action,target,detail,occurred FROM audit ORDER BY id DESC LIMIT 200"); err != nil {
		a.fail(w, r, true, err)
		return
	}
	a.render(w, p, 200)
}
