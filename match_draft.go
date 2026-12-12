package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var budgetMaps = []string{"Dry Arabia", "Continental", "Gorge", "King of the Hill", "Altai", "Holy Island", "Cliffside"}
var budgetCivs = []string{"Abbasid Dynasty", "Ayyubids", "Byzantines", "Chinese", "Delhi Sultanate", "English", "French",
	"Golden Horde", "Holy Roman Empire", "House of Lancaster", "Japanese", "Jeanne d'Arc", "Jin Dynasty", "Knights Templar",
	"Macedonian Dynasty", "Malians", "Mongols", "Order of the Dragon", "Ottomans", "Rus", "Scots", "Sengoku Daimyo",
	"Tughlaq Dynasty", "Vikings", "Zhu Xi's Legacy"}
var budgetMapTurns = [...]int{1, 2, 2, 1}
var draftReturnPath = regexp.MustCompile(`^/(?:player/)?match/[A-Za-z0-9_-]{1,120}/draft$`)

func allowedDraftReturn(path string) string {
	if draftReturnPath.MatchString(path) {
		return strings.TrimPrefix(path, "/player")
	}
	return ""
}

func matchDraftPath(id string) string {
	return "/match/" + url.PathEscape(id) + "/draft"
}

func budgetCivilization(name string) bool { return slices.Contains(budgetCivs, name) }

type draftRoom struct {
	ID, MatchID, Map  string
	Host, Guest       []byte
	Solo              bool
	Version           int
	Bans              []string
	Civ               [2]string
	Deadline, ResetBy int64
	LobbyReady        [2]bool
	WaitUntil         int64
}

type draftCard struct {
	Name, Flag, State    string
	Remaining, Purchased int
}

type matchDraftView struct {
	URL, Invite, SignInURL, Revision, RoomID, Map, Stage, First, Second, CurrentName string
	EventName, EventURL, ResultURL                                                   string
	OpponentTelegram, OpponentDorham                                                 string
	Deadline                                                                         int64
	Observer, Live                                                                   bool
	Practice, CanJoin, CanBan, CanPick, CanUndo, Waiting                             bool
	Reveal, Started, Official, Solo, CanCreate                                       bool
	Turn, Side                                                                       int
	LobbyReady, PickLocked                                                           [2]bool
	Lobby, CanReady, CanCancel                                                       bool
	Picks                                                                            [2]draftCard
	Maps, Civs                                                                       []draftCard
	Outcome                                                                          *resultReport
	CanReset, OwnReset                                                               bool
	ResetName                                                                        string
}

type pendingLineup struct {
	EventID, Name string
	Civs          []draftCard
}

func budgetDraftEnabled(q draftDB, match matchState) (bool, error) {
	if match.Format != "BO1" || match.First == 0 || match.Second == 0 {
		return false, nil
	}
	return budgetDraftEvent(q, match.Event)
}

func budgetDraftEvent(q draftDB, event string) (bool, error) {
	var enabled bool
	err := q.QueryRow(`SELECT EXISTS(SELECT 1 FROM settings WHERE key='budget_draft:'||? AND value='hekyr')`,
		event).Scan(&enabled)
	return enabled, err
}

func (a *app) matchDraftStatus(view *shownMatch) error {
	if view.EventStatus != "active" && !view.CanEditDetails {
		return nil
	}
	var err error
	view.BudgetDraft, err = budgetDraftEnabled(a.db, view.matchState)
	if err != nil || !view.BudgetDraft {
		return err
	}
	view.ResultMaps = budgetMaps
	room, err := loadDraftRoom(a.db, view.ID, "")
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	view.DraftReady = room.complete()
	if draftMoveOpen(view.matchState) {
		switch {
		case view.DraftReady:
			view.DisplayStatus = "Ready to report"
		case room.started():
			view.DisplayStatus = "Live draft"
		case room.LobbyReady[0] || room.LobbyReady[1]:
			view.DisplayStatus = "One player ready"
		}
	}
	if err == nil && view.DraftReady && view.CanReport && !view.HasFormScore && view.Status != "settled" {
		view.ResultForm.Civ1, view.ResultForm.Civ2, view.ResultForm.Map = room.Civ[0], room.Civ[1], room.Map
	}
	return err
}

func lineupCards(q draftDB, event string, player int64) ([]draftCard, error) {
	return lineupCardsExcept(q, event, player, "")
}

func lineupCardsExcept(q draftDB, event string, player int64, exceptMatch string) ([]draftCard, error) {
	var raw string
	err := q.QueryRow(`SELECT selection FROM civ_picks WHERE tournament_id=? AND player_id=? ORDER BY id DESC LIMIT 1`,
		event, player).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var picks map[string]int
	if err := json.Unmarshal([]byte(raw), &picks); err != nil {
		return nil, err
	}
	rows, err := q.Query(`WITH used_civs AS (
		SELECT v.choice FROM draft_moves v JOIN draft_rooms r ON r.id=v.room_id JOIN matches m ON m.id=r.match_id
		WHERE v.phase='civ' AND v.player_id=?1 AND m.tournament_id=?2 AND m.id<>?3 AND
		(NOT `+finishedMatchSQL+` OR (m.winner<>'' AND lower(m.winner)<>'unplayed' AND
		CASE WHEN m.player1_id=?1 THEN m.civ1 ELSE m.civ2 END=''))
		UNION ALL
		SELECT CASE WHEN m.player1_id=?1 THEN m.civ1 ELSE m.civ2 END FROM matches m
		WHERE m.tournament_id=?2 AND m.id<>?3 AND `+finishedMatchSQL+` AND m.winner<>'' AND lower(m.winner)<>'unplayed'
		AND (m.player1_id=?1 OR m.player2_id=?1))
		SELECT choice,count(*) FROM used_civs WHERE choice<>'' GROUP BY choice`, player, event, exceptMatch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	used := make(map[string]int)
	for rows.Next() {
		var name string
		var count int
		if err := rows.Scan(&name, &count); err != nil {
			return nil, err
		}
		used[name] = count
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var cards []draftCard
	for _, name := range budgetCivs {
		if count := picks[name]; count > 0 {
			cards = append(cards, draftCard{Name: name, Flag: civilizationFlag(name),
				Purchased: count, Remaining: max(0, count-used[name])})
		}
	}
	return cards, nil
}

func (a *app) playerLineup(player int64) (pendingLineup, error) {
	var lineup pendingLineup
	err := a.db.QueryRow(`SELECT t.id,t.name FROM tournaments t JOIN settings s ON s.key='budget_draft:'||t.id
		WHERE t.status IN ('draft','registration','active')
		AND EXISTS(SELECT 1 FROM civ_picks WHERE tournament_id=t.id AND player_id=?)
		ORDER BY (t.status='active') DESC,t.rowid DESC LIMIT 1`, player).Scan(&lineup.EventID, &lineup.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return lineup, nil
	}
	if err != nil {
		return lineup, err
	}
	lineup.Civs, err = lineupCards(a.db, lineup.EventID, player)
	return lineup, err
}

func loadDraftRoom(q draftDB, matchID, roomID string) (draftRoom, error) {
	var room draftRoom
	rows, err := q.Query(`SELECT r.id,COALESCE(r.match_id,''),r.host_key,r.guest_key,r.solo,r.version,r.selected_map,
		COALESCE((SELECT expires FROM draft_wait WHERE room_id=r.id),0),
        COALESCE((SELECT deadline FROM draft_clocks WHERE room_id=r.id),0), COALESCE(v.phase,''),COALESCE(v.side,0),COALESCE(v.choice,''),COALESCE(CAST(s.value AS INTEGER),0),
        EXISTS(SELECT 1 FROM draft_readiness WHERE room_id=r.id AND side=1 AND NOT EXISTS(SELECT 1 FROM draft_wait w WHERE w.room_id=r.id AND w.expires<=unixepoch())),
        EXISTS(SELECT 1 FROM draft_readiness WHERE room_id=r.id AND side=2 AND NOT EXISTS(SELECT 1 FROM draft_wait w WHERE w.room_id=r.id AND w.expires<=unixepoch())) FROM draft_rooms r
		LEFT JOIN draft_moves v ON v.room_id=r.id
		LEFT JOIN settings s ON s.key='draft_reset:'||r.match_id
		WHERE (r.match_id=? AND ?<>'') OR (r.id=? AND r.match_id IS NULL) ORDER BY v.turn`, matchID, matchID, roomID)
	if err != nil {
		return room, err
	}
	defer rows.Close()
	for rows.Next() {
		var phase, name string
		var side int
		if err := rows.Scan(&room.ID, &room.MatchID, &room.Host, &room.Guest, &room.Solo, &room.Version, &room.Map,
			&room.WaitUntil, &room.Deadline, &phase, &side, &name, &room.ResetBy, &room.LobbyReady[0], &room.LobbyReady[1]); err != nil {
			return room, err
		}
		if phase == "ban" {
			room.Bans = append(room.Bans, name)
		} else if phase == "civ" {
			room.Civ[side-1] = name
		}
	}
	if err := rows.Err(); err != nil {
		return room, err
	}
	if room.ID == "" {
		return room, sql.ErrNoRows
	}
	return room, nil
}

func (room draftRoom) complete() bool {
	return room.Map != "" && room.Civ[0] != "" && room.Civ[1] != ""
}

func (room draftRoom) started() bool {
	// Keep drafts with moves recorded before ready checks were introduced.
	return room.Solo || len(room.Bans) > 0 || room.Map != "" || (room.LobbyReady[0] && room.LobbyReady[1])
}

func (room draftRoom) revision() string {
	return room.ID + ":" + strconv.Itoa(room.Version)
}

func (room draftRoom) practiceSide(key []byte) int {
	if len(key) == 0 {
		return 0
	}
	if subtle.ConstantTimeCompare(key, room.Host) == 1 {
		if room.Solo {
			if len(room.Bans) < len(budgetMapTurns) {
				return budgetMapTurns[len(room.Bans)]
			}
			if room.Civ[0] != "" && !room.complete() {
				return 2
			}
		}
		return 1
	}
	if subtle.ConstantTimeCompare(key, room.Guest) == 1 {
		return 2
	}
	return 0
}

func draftMoveOpen(m matchState) bool {
	return m.EventStatus == "active" && (m.Status == "pending" || m.Status == "active" || m.Status == "in_progress")
}

func makeMatchDraftView(room draftRoom, side int, canMove bool, m matchState, cards []draftCard) matchDraftView {
	v := matchDraftView{Map: room.Map, Revision: room.revision(), RoomID: room.ID, First: m.Player1, Second: m.Player2,
		Deadline: room.Deadline, Turn: len(room.Bans) + 1, Side: side, Civs: cards, Official: room.MatchID != "" || m.ID != "",
		Started: room.started(), Reveal: room.complete(), Solo: room.Solo, LobbyReady: room.LobbyReady}
	if v.First == "" {
		v.First, v.Second, v.Practice = "Host", "Guest", true
	}
	v.CanJoin = v.Practice && side == 0 && len(room.Guest) == 0 && !room.Solo
	v.Lobby = !v.Started && (v.Practice || draftMoveOpen(m))
	v.CanReady = v.Lobby && canMove && side > 0 && !room.LobbyReady[side-1]
	v.CanCancel = v.Lobby && canMove && side > 0 && room.LobbyReady[side-1]
	v.PickLocked = [2]bool{room.Civ[0] != "", room.Civ[1] != ""}
	if !v.Started {
		v.Deadline = 0
	}
	v.CanReset = v.Official && v.Started && canMove && side > 0
	if v.CanReset && room.ResetBy > 0 {
		requester := matchDraftSide(m, room.ResetBy)
		if requester > 0 {
			v.ResetName = [2]string{v.First, v.Second}[requester-1]
			v.OwnReset = side == requester
		}
	}
	for i, name := range room.Civ {
		if v.Reveal || side == i+1 {
			v.Picks[i] = draftCard{Name: name, Flag: civilizationFlag(name)}
		}
	}
	if v.Lobby {
		v.Stage = "Waiting for both players to be ready"
	} else if !v.Started {
		v.Stage = "Draft unavailable"
	} else if v.Map == "" && len(room.Bans) < len(budgetMapTurns) {
		turnSide := budgetMapTurns[len(room.Bans)]
		v.Stage, v.CurrentName = "Map bans", [2]string{v.First, v.Second}[turnSide-1]
		v.CanBan = canMove && side == turnSide
	} else if v.Reveal {
		v.Stage = "Draft complete"
	} else {
		v.Stage = "Blind civilization picks"
		v.CanPick = canMove && room.Map != "" && side > 0 && !v.PickLocked[side-1]
		v.CanUndo = canMove && room.Map != "" && side > 0 && v.PickLocked[side-1] && !room.Solo
	}
	v.Waiting = canMove && side > 0 && !v.Reveal && !v.CanBan && !v.CanPick || v.Practice && side == 0 && !v.Reveal
	for _, name := range budgetMaps {
		state := ""
		if slices.Contains(room.Bans, name) {
			state = "Banned"
		} else if name == room.Map {
			state = "Selected map"
		} else if room.Map != "" {
			state = "Not drawn"
		}
		v.Maps = append(v.Maps, draftCard{Name: name, State: state})
	}
	return v
}

func (a *app) legacyMatchDraft(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	destination := url.URL{Path: "/match/" + r.PathValue("id") + "/draft", RawQuery: r.URL.RawQuery}
	http.Redirect(w, r, destination.String(), http.StatusSeeOther)
}

func (a *app) matchDraft(w http.ResponseWriter, r *http.Request) {
	p := a.base(r, "Match draft", "match-draft", false)
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	var m matchState
	if err := m.scan(a.db.QueryRow(matchQuery+" WHERE m.id=?", id)); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
		} else {
			a.fail(w, r, false, err)
		}
		return
	}
	enabled, err := budgetDraftEnabled(a.db, m)
	if err != nil {
		a.fail(w, r, false, err)
		return
	}
	if !enabled || (m.EventStatus != "active" && m.EventStatus != "archived" && m.EventStatus != "completed") {
		http.NotFound(w, r)
		return
	}
	participant := m.participant(p.Account.Player)
	observe := !participant || p.Account.MustChange
	if observe && r.Method == http.MethodPost {
		http.Error(w, "Only the two captains may submit draft moves.", http.StatusForbidden)
		return
	}
	if !observe && r.Method == http.MethodGet && r.URL.Query().Get("live") != "1" && r.URL.Query().Get("state") != "1" {
		if err := a.loadDorhamProfile(r, &p); err != nil {
			a.fail(w, r, false, err)
			return
		}
		p.Dorham.Return = matchDraftPath(m.ID)
	}
	a.serveDraft(w, r, &p, m, "", nil, observe)
}

func (a *app) practiceDraft(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p := a.base(r, "Practice draft", "match-draft", false)
	p.MatchDraft = matchDraftView{Practice: true, CanCreate: true, URL: "/draft"}
	if r.Method == http.MethodGet {
		for _, name := range budgetMaps {
			p.MatchDraft.Maps = append(p.MatchDraft.Maps, draftCard{Name: name})
		}
		a.render(w, p, http.StatusOK)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}
	if !a.loginAllowed("draft-room:" + a.clientAddress(r)) {
		http.Error(w, "Too many rooms created. Try again later.", http.StatusTooManyRequests)
		return
	}
	id, key := newToken(16), a.practiceKey(w, r)
	now := time.Now().Unix()
	if _, err := a.db.Exec("DELETE FROM draft_rooms WHERE match_id IS NULL AND created_at<?", now-7*86400); err != nil {
		a.fail(w, r, false, err)
		return
	}
	tx, err := a.db.Begin()
	if err != nil {
		a.fail(w, r, false, err)
		return
	}
	defer tx.Rollback()
	solo := r.Form.Get("mode") == "solo"
	_, err = tx.Exec("INSERT INTO draft_rooms(id,host_key,solo,created_at) VALUES(?,?,?,?)", id, key, solo, now)
	if err == nil && solo {
		err = setDraftClock(tx, id)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		a.fail(w, r, false, err)
		return
	}
	http.Redirect(w, r, "/draft/"+id, http.StatusSeeOther)
}

func (a *app) practiceKey(w http.ResponseWriter, r *http.Request) []byte {
	const name = "aoe4_draft_seat"
	if cookie, err := r.Cookie(name); err == nil && len(cookie.Value) == 43 {
		return tokenHash(cookie.Value)
	}
	if r.Method == http.MethodGet {
		// A browser visiting as a spectator does not receive a seat.
		return nil
	}
	token := newToken(32)
	http.SetCookie(w, &http.Cookie{Name: name, Value: token, Path: "/draft", HttpOnly: true, MaxAge: 7 * 86400,
		SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil || a.publicHost != ""})
	return tokenHash(token)
}

func (a *app) practiceRoom(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p := a.base(r, "Practice draft", "match-draft", false)
	a.serveDraft(w, r, &p, matchState{}, r.PathValue("id"), a.practiceKey(w, r), false)
}

func (a *app) serveDraft(w http.ResponseWriter, r *http.Request, p *page, m matchState, id string, key []byte, observe bool) {
	path := "/draft/" + id
	if m.ID != "" {
		path = matchDraftPath(m.ID)
	}
	live := r.URL.Query().Get("live") == "1"
	status := http.StatusOK
	if r.Method == http.MethodPost {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Invalid form", http.StatusBadRequest)
			return
		}
		err := a.updateDraftRoom(m.ID, id, p.Account.Player, key, r.Form.Get("action"), r.Form.Get("choice"), r.Form.Get("revision"), r.Form.Get("room"))
		if err == nil && !live {
			http.Redirect(w, r, path, http.StatusSeeOther)
			return
		}
		if err != nil {
			var invalid draftError
			if !errors.As(err, &invalid) {
				a.fail(w, r, false, err)
				return
			}
			status, p.Problem = invalid.status, invalid.text
		}
	}
	room, err := loadDraftRoom(a.db, m.ID, id)
	if errors.Is(err, sql.ErrNoRows) && m.ID == "" {
		http.NotFound(w, r)
		return
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, false, err)
		return
	}
	if r.URL.Query().Get("state") == "1" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(room.revision()))
		return
	}
	side := room.practiceSide(key)
	canMove := len(room.Guest) > 0 || room.Solo
	var cards []draftCard
	if m.ID != "" {
		if !observe {
			side, canMove = matchDraftSide(m, p.Account.Player), draftMoveOpen(m)
			cards, err = lineupCards(a.db, m.Event, p.Account.Player)
			if err != nil {
				a.fail(w, r, false, err)
				return
			}
		}
	} else {
		for _, name := range budgetCivs {
			cards = append(cards, draftCard{Name: name, Flag: civilizationFlag(name), Remaining: 1})
		}
	}
	// Only a visible, authenticated seat polling this room may renew its own wait.
	if live && r.Method == "GET" && side > 0 && canMove && !room.started() && room.LobbyReady[side-1] && room.WaitUntil <= time.Now().Unix()+7 {
		if _, err := a.db.ExecContext(r.Context(), `UPDATE draft_wait SET expires=unixepoch()+10 WHERE room_id=? AND side=? AND expires>unixepoch() AND expires<=unixepoch()+7`, room.ID, side); err != nil {
			a.fail(w, r, false, err)
			return
		}
	}
	p.MatchDraft = makeMatchDraftView(room, side, canMove, m, cards)
	p.MatchDraft.URL, p.MatchDraft.Invite = path, path
	p.MatchDraft.Observer = observe || p.MatchDraft.Practice && side == 0 && !p.MatchDraft.CanJoin
	p.MatchDraft.Live = m.EventStatus == "active" || (m.ID == "" && !room.complete())
	if m.ID != "" {
		if m.finished() && m.Winner != "" {
			outcome := m.result()
			p.MatchDraft.Outcome = &outcome
			p.MatchDraft.Stage = "Recorded match result"
		}
		p.MatchDraft.EventName, p.MatchDraft.EventURL = m.EventName, "/tournament/"+url.PathEscape(m.Event)
		if !observe && draftMoveOpen(m) {
			telegram, dorham, err := a.opponentContacts(r, m, p.Account.Player)
			if err != nil {
				a.fail(w, r, false, err)
				return
			}
			p.MatchDraft.OpponentTelegram, p.MatchDraft.OpponentDorham = telegram, dorham
		}
		if p.Account.Player == 0 {
			p.MatchDraft.SignInURL = "/login?next=" + url.QueryEscape(path)
		} else if observe && m.participant(p.Account.Player) {
			p.MatchDraft.SignInURL = "/password?next=" + url.QueryEscape(path)
		}
		if !observe && room.complete() && (draftMoveOpen(m) || m.reviewingResult()) {
			p.MatchDraft.ResultURL = (&url.URL{Path: "/player", RawQuery: url.Values{"result": {m.ID}}.Encode(), Fragment: "match-" + m.ID}).String()
		}
	}
	if m.ID == "" && len(room.Guest) == 0 && !room.Solo {
		p.MatchDraft.Stage = "Waiting for a guest"
		p.MatchDraft.Waiting = true
	}
	if (m.ID != "" && !draftMoveOpen(m)) || room.complete() {
		p.MatchDraft.Deadline = 0
	}
	if live {
		a.renderDraftFragment(w, r, *p, status)
		return
	}
	a.render(w, *p, status)
}

func (a *app) renderDraftFragment(w http.ResponseWriter, r *http.Request, p page, status int) {
	// Hash the role-filtered view, never the underlying private picks.
	state, err := json.Marshal([]any{p.Lang, p.MatchDraft, p.Problem, p.Account.MustChange})
	if err != nil {
		a.fail(w, r, false, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	etag := fmt.Sprintf(`"%x"`, sha256.Sum256(state))
	w.Header().Set("ETag", etag)
	if r.Method == http.MethodGet && r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	var out bytes.Buffer
	if err := a.templates.ExecuteTemplate(&out, "draft-live-panel", p); err != nil {
		a.fail(w, r, false, err)
		return
	}
	w.WriteHeader(status)
	_, _ = out.WriteTo(w)
}

func matchDraftSide(m matchState, player int64) int {
	if m.First == player {
		return 1
	}
	if m.Second == player {
		return 2
	}
	return 0
}

func (a *app) updateDraftRoom(matchID, id string, player int64, key []byte, action, choice, revision, roomID string) error {
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var m matchState
	side := 0
	if matchID != "" {
		if err := m.scan(tx.QueryRow(matchQuery+" WHERE m.id=?", matchID)); err != nil {
			return err
		}
		side = matchDraftSide(m, player)
		enabled, err := budgetDraftEnabled(tx, m)
		if err != nil {
			return err
		}
		if !enabled || side == 0 || !draftMoveOpen(m) {
			return draftError{http.StatusForbidden, "This draft is not open for changes."}
		}
	}
	room, err := loadDraftRoom(tx, matchID, id)
	if errors.Is(err, sql.ErrNoRows) && matchID != "" {
		if action != "ready" || roomID != "" {
			return draftError{http.StatusConflict, "Both players must be ready before starting the draft."}
		}
		room.ID, room.MatchID = newToken(16), matchID
		if _, err := tx.Exec("INSERT INTO draft_rooms(id,match_id,created_at) VALUES(?,?,?)", room.ID, matchID, time.Now().Unix()); err != nil {
			return err
		}
	} else if errors.Is(err, sql.ErrNoRows) {
		return draftError{http.StatusNotFound, "Draft room not found."}
	} else if err != nil {
		return err
	}
	if matchID == "" {
		side, player = room.practiceSide(key), 0
		if action == "join" && side == 0 && len(key) > 0 && len(room.Guest) == 0 && !room.Solo {
			if _, err := tx.Exec("UPDATE draft_rooms SET guest_key=?,version=version+1 WHERE id=?", key, room.ID); err != nil {
				return err
			}
			return tx.Commit()
		}
		if side == 0 || (!room.Solo && len(room.Guest) == 0) {
			return draftError{http.StatusForbidden, "Both captains must join before drafting."}
		}
	}
	if action == "unready" {
		if room.started() || roomID != room.ID {
			return draftError{http.StatusConflict, "The draft changed. Please try again."}
		}
		if !room.LobbyReady[side-1] {
			return nil
		}
		if err := clearDraftWait(tx, room.ID); err != nil {
			return err
		}
		return tx.Commit()
	}
	if action == "ready" {
		if roomID != "" && roomID != room.ID {
			return draftError{http.StatusConflict, "The draft changed. Please try again."}
		}
		if room.started() || room.LobbyReady[side-1] {
			return nil
		}
		if !room.LobbyReady[2-side] {
			if err := clearDraftWait(tx, room.ID); err != nil {
				return err
			}
			if _, err := tx.Exec("INSERT INTO draft_wait VALUES(?,?,unixepoch()+10)", room.ID, side); err != nil {
				return err
			}
		} else if _, err := tx.Exec("DELETE FROM draft_wait WHERE room_id=?", room.ID); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO draft_readiness(room_id,side) VALUES(?,?)", room.ID, side); err != nil {
			return err
		}
		if room.LobbyReady[2-side] {
			if err := setDraftClock(tx, room.ID); err != nil {
				return err
			}
			if _, err := tx.Exec("DELETE FROM draft_notifications WHERE room_id=?", room.ID); err != nil {
				return err
			}
		} else if matchID != "" {
			res, err := tx.Exec(`INSERT INTO draft_invite_limit VALUES(?,?,unixepoch()) ON CONFLICT(room_id,side) DO UPDATE SET sent=unixepoch() WHERE sent<=unixepoch()-60`, room.ID, side)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				err = a.queueDraftDM(tx, m, room, player, true)
			}
			if err != nil {
				return err
			}
		}
		if _, err := tx.Exec("UPDATE draft_rooms SET version=version+1 WHERE id=?", room.ID); err != nil {
			return err
		}
		return tx.Commit()
	}
	if !room.started() {
		return draftError{http.StatusConflict, "Both players must be ready before starting the draft."}
	}
	if room.Deadline > 0 && room.Deadline <= time.Now().Unix() && (action == "ban" || action == "pick" || action == "undo") {
		return draftError{http.StatusConflict, "Time is up. Updating the draft."}
	}
	switch action {
	case "request_reset", "approve_reset", "cancel_reset":
		if matchID == "" || revision != room.revision() {
			return draftError{http.StatusConflict, "The draft changed. Review it before resetting."}
		}
		if err := updateDraftReset(tx, room, player, action); err != nil {
			return err
		}
		if action == "request_reset" {
			if err := a.queueDraftDM(tx, m, room, player, false); err != nil {
				return err
			}
		}
		return tx.Commit()
	case "ban":
		if err := room.banMap(tx, side, player, choice, revision); err != nil {
			return err
		}
	case "pick", "undo":
		if roomID != room.ID || room.Map == "" || room.complete() {
			return draftError{http.StatusConflict, "This civilization step has changed."}
		}
		if err := room.civilizationMove(tx, m.Event, side, player, action, choice); err != nil {
			return err
		}
	default:
		return draftError{http.StatusBadRequest, "Choose a draft action."}
	}
	if action == "ban" || room.Deadline == 0 || room.Solo && action == "pick" {
		if err := setDraftClock(tx, room.ID); err != nil {
			return err
		}
	}
	if action == "pick" && room.Civ[2-side] != "" {
		if _, err := tx.Exec("DELETE FROM draft_clocks WHERE room_id=?", room.ID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("UPDATE draft_rooms SET selected_map=?,version=version+1 WHERE id=?", room.Map, room.ID); err != nil {
		return err
	}
	if room.ResetBy != 0 {
		if err := clearDraftReset(tx, matchID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func clearDraftWait(tx *sql.Tx, id string) error {
	for _, q := range []string{"DELETE FROM draft_wait WHERE room_id=?", "DELETE FROM draft_notifications WHERE room_id=?", "DELETE FROM draft_readiness WHERE room_id=?", "UPDATE draft_rooms SET version=version+1 WHERE id=?"} {
		if _, err := tx.Exec(q, id); err != nil {
			return err
		}
	}
	return nil
}

func updateDraftReset(tx *sql.Tx, room draftRoom, player int64, action string) error {
	switch {
	case action == "request_reset" && room.ResetBy == 0:
		_, err := tx.Exec("INSERT INTO settings(key,value) VALUES('draft_reset:'||?,?)", room.MatchID, strconv.FormatInt(player, 10))
		return err
	case action == "cancel_reset" && room.ResetBy != 0:
		return clearDraftReset(tx, room.MatchID)
	case action == "approve_reset" && room.ResetBy != 0 && room.ResetBy != player:
		if err := deleteOfficialDraft(tx, room.MatchID); err != nil {
			return err
		}
		return audit(tx, strconv.FormatInt(player, 10), "players_reset_draft", room.MatchID, strconv.FormatInt(room.ResetBy, 10))
	default:
		return draftError{http.StatusConflict, "Only the other player can approve an open reset request."}
	}
}

func clearDraftReset(tx *sql.Tx, id string) error {
	if _, err := tx.Exec("DELETE FROM draft_notifications WHERE room_id IN (SELECT id FROM draft_rooms WHERE match_id=?)", id); err != nil {
		return err
	}
	_, err := tx.Exec("DELETE FROM settings WHERE key='draft_reset:'||?", id)
	return err
}

func (room *draftRoom) banMap(tx *sql.Tx, side int, player int64, choice, revision string) error {
	turn := len(room.Bans)
	if revision != room.revision() || turn >= len(budgetMapTurns) || budgetMapTurns[turn] != side {
		return draftError{http.StatusConflict, "It is not your turn to ban a map."}
	}
	if !slices.Contains(budgetMaps, choice) || slices.Contains(room.Bans, choice) {
		return draftError{http.StatusBadRequest, "Choose an available map from the tournament pool."}
	}
	if _, err := tx.Exec("INSERT INTO draft_moves VALUES(?,'ban',?,?,?,?)", room.ID, turn+1, side, optionalID(player), choice); err != nil {
		return err
	}
	if turn+1 == len(budgetMapTurns) {
		remaining := slices.DeleteFunc(slices.Clone(budgetMaps), func(name string) bool {
			return name == choice || slices.Contains(room.Bans, name)
		})
		index, err := rand.Int(rand.Reader, big.NewInt(int64(len(remaining))))
		if err != nil {
			return err
		}
		room.Map = remaining[index.Int64()]
	}
	return nil
}

func (room draftRoom) civilizationMove(tx *sql.Tx, event string, side int, player int64, action, choice string) error {
	if action == "undo" {
		if room.Civ[side-1] == "" || room.Solo {
			return draftError{http.StatusConflict, "There is no unrevealed pick to release."}
		}
		_, err := tx.Exec("DELETE FROM draft_moves WHERE room_id=? AND phase='civ' AND side=?", room.ID, side)
		return err
	}
	if room.Civ[side-1] != "" || !budgetCivilization(choice) {
		return draftError{http.StatusBadRequest, "Choose an available civilization."}
	}
	if player != 0 {
		cards, err := lineupCards(tx, event, player)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(cards, func(card draftCard) bool { return card.Name == choice && card.Remaining > 0 }) {
			return draftError{http.StatusConflict, "You have no remaining copies of that civilization."}
		}
	}
	_, err := tx.Exec("INSERT INTO draft_moves VALUES(?,'civ',?,?,?,?)", room.ID, side, side, optionalID(player), choice)
	return err
}

func (a *app) resetMatchDraft(w http.ResponseWriter, r *http.Request, who account) {
	err := resetMatchDraft(a.db, r.PathValue("id"), who.Name)
	if err != nil {
		redirect(w, r, a.adminPrefix()+"/matches", businessError(err))
		return
	}
	q := url.Values{}
	if r.URL.Query().Has("page") {
		for _, k := range []string{"page", "filter", "event", "q"} {
			q.Set(k, r.URL.Query().Get(k))
		}
	}
	redirectToResult(w, r, a.adminPrefix()+"/matches", r.PathValue("id"), q, "Draft reset and civilization copies released.")
}

func resetMatchDraft(db *sql.DB, matchID, actor string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var m matchState
	if err := m.scan(tx.QueryRow(matchQuery+" WHERE m.id=?", matchID)); err != nil {
		return err
	}
	if !draftMoveOpen(m) {
		return errors.New("Reopen the match result before resetting its draft.")
	}
	enabled, err := budgetDraftEnabled(tx, m)
	if err != nil {
		return err
	}
	if !enabled {
		return errors.New("This match has no tournament draft.")
	}
	if err := deleteOfficialDraft(tx, matchID); err != nil {
		return err
	}
	if err := audit(tx, actor, "reset_match_draft", m.ID, ""); err != nil {
		return err
	}
	return tx.Commit()
}

func deleteOfficialDraft(tx *sql.Tx, id string) error {
	if _, err := tx.Exec("DELETE FROM draft_rooms WHERE match_id=?", id); err != nil {
		return err
	}
	return clearDraftReset(tx, id)
}
