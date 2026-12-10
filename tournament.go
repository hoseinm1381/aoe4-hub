package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

type entry struct {
	ID   int64
	Name string
	Elo  int
}

type resultReport struct {
	Score1, Score2          int
	Civ1, Civ2, Map, Winner string
}

type matchState struct {
	ID, Event, Stage, Format, Player1, Player2, Status, Winner string
	Next, Proposal, EventStatus, EventName                     string
	First, Second, Reporter                                    int64
	Score1, Score2, Shift1, Shift2, Side, Round                int
	Local                                                      bool
}

const matchQuery = `SELECT m.id,COALESCE(m.tournament_id,''),m.stage,m.format,m.player1,m.player2,m.status,m.winner,
	COALESCE(m.next_match,''),m.proposal,COALESCE(t.status,''),COALESCE(m.player1_id,0),COALESCE(m.player2_id,0),COALESCE(m.reported_by,0),
	m.score1,m.score2,m.shift1,m.shift2,COALESCE(m.next_side,0),m.round_no,m.created_here,COALESCE(t.name,'') FROM matches m LEFT JOIN tournaments t ON t.id=m.tournament_id`

func (m *matchState) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&m.ID, &m.Event, &m.Stage, &m.Format, &m.Player1, &m.Player2, &m.Status, &m.Winner, &m.Next, &m.Proposal, &m.EventStatus,
		&m.First, &m.Second, &m.Reporter, &m.Score1, &m.Score2, &m.Shift1, &m.Shift2, &m.Side, &m.Round, &m.Local, &m.EventName)
}

func (m matchState) mutable() bool {
	return m.EventStatus == "active" && (m.Format == "BO1" || m.Format == "BO3" || m.Format == "BO5" || m.Format == "BO7") && m.First > 0 && m.Second > 0
}

func (m matchState) participant(player int64) bool {
	return player > 0 && (player == m.First || player == m.Second)
}

func (m matchState) acceptedScore(r resultReport) bool {
	n, _ := strconv.Atoi(strings.TrimPrefix(m.Format, "BO"))
	target := n/2 + 1
	return r.Score1 >= 0 && r.Score2 >= 0 &&
		((r.Score1 == target && r.Score2 < target) || (r.Score2 == target && r.Score1 < target))
}

func audit(tx *sql.Tx, who, action, target, detail string) error {
	_, err := tx.Exec("INSERT INTO audit(actor,action,target,detail) VALUES(?,?,?,?)", who, action, target, detail)
	return err
}

func saveResult(db *sql.DB, who account, matchID, action string, report resultReport) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var m matchState
	if err := m.scan(tx.QueryRow(matchQuery+" WHERE m.id=?", matchID)); err != nil {
		return err
	}
	admin := who.Role == "admin"
	if !m.mutable() || (!admin && !m.participant(who.Player)) {
		return errors.New("this match cannot be updated")
	}
	switch action {
	case "report":
		if !admin && m.Status != "pending" && m.Status != "active" && m.Status != "in_progress" {
			return errors.New("this match already has a result or is awaiting review")
		}
		if admin && m.Status == "settled" {
			return errors.New("reopen the settled match before editing its result")
		}
		if !m.acceptedScore(report) {
			return errors.New("the score must show a completed series for this match format")
		}
		enabled, err := budgetDraftEnabled(tx, m)
		if err != nil {
			return err
		}
		if enabled {
			room, err := loadDraftRoom(tx, m.ID, "")
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if !room.complete() {
				return errors.New("Complete the match draft before reporting the result.")
			}
			report.Civ1, report.Civ2, report.Map = room.Civ[0], room.Civ[1], room.Map
		} else if err := checkResultCatalog(tx, report); err != nil {
			return err
		}
		if admin {
			err = settle(tx, m, report)
		} else {
			_, err = tx.Exec("UPDATE matches SET status='waiting_confirmation',reported_by=?,proposal=? WHERE id=?", who.Player, jsonText(report), m.ID)
		}
	case "confirm", "dispute":
		if m.Status != "waiting_confirmation" && !(admin && m.Status == "disputed") {
			return errors.New("there is no pending result to review")
		}
		if !admin && m.Reporter == who.Player {
			return errors.New("the other player must review the result")
		}
		if action == "dispute" {
			_, err = tx.Exec("UPDATE matches SET status='disputed' WHERE id=?", m.ID)
		} else {
			if err := json.Unmarshal([]byte(m.Proposal), &report); err != nil {
				return err
			}
			if !m.acceptedScore(report) {
				return errors.New("the proposal has no complete series score")
			}
			err = settle(tx, m, report)
		}
	case "reset", "unplayed":
		if !admin {
			return errors.New("an administrator must resolve this match")
		}
		if m.Status == "settled" {
			if err := reverseSettlement(tx, m); err != nil {
				return err
			}
		}
		status, winner := "pending", ""
		if action == "unplayed" {
			status, winner = "settled", "Unplayed"
		}
		_, err = tx.Exec(`UPDATE matches SET status=?,winner=?,score1=0,score2=0,settled_at='',shift1=0,shift2=0,
			reported_by=NULL,proposal='{}',civ1='',civ2='',map_name='' WHERE id=?`, status, winner, m.ID)
	default:
		return errors.New("unknown result action")
	}
	if err != nil {
		return err
	}
	if err = audit(tx, who.Name, action, m.ID, ""); err != nil {
		return err
	}
	return tx.Commit()
}

func checkResultCatalog(tx *sql.Tx, r resultReport) error {
	for _, name := range []string{r.Civ1, r.Civ2} {
		if name == "" {
			continue
		}
		var exists bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM civs WHERE name=? AND enabled=1)", name).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return errors.New("choose a listed civilization")
		}
	}
	if r.Map != "" {
		var exists bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM maps WHERE name=?)", r.Map).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return errors.New("choose a listed map")
		}
	}
	return nil
}

func settle(tx *sql.Tx, m matchState, r resultReport) error {
	winner, winnerID := m.Player1, m.First
	outcome := 1.0
	if r.Score2 > r.Score1 {
		winner, winnerID, outcome = m.Player2, m.Second, 0
	}
	var elo1, elo2 int
	if err := tx.QueryRow("SELECT elo FROM players WHERE id=?", m.First).Scan(&elo1); err != nil {
		return err
	}
	if err := tx.QueryRow("SELECT elo FROM players WHERE id=?", m.Second).Scan(&elo2); err != nil {
		return err
	}
	expect := 1 / (1 + math.Pow(10, float64(elo2-elo1)/400))
	shift := int(math.Round(32 * (outcome - expect)))
	for _, delta := range []struct {
		id    int64
		delta int
	}{{m.First, shift}, {m.Second, -shift}} {
		if _, err := tx.Exec("UPDATE players SET elo=elo+?,matches_played=matches_played+1 WHERE id=?", delta.delta, delta.id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE matches SET score1=?,score2=?,winner=?,status='settled',settled_at=?,shift1=?,shift2=?,
		civ1=?,civ2=?,map_name=?,reported_by=NULL,proposal='{}' WHERE id=?`,
		r.Score1, r.Score2, winner, time.Now().UTC().Format(time.RFC3339), shift, -shift, r.Civ1, r.Civ2, r.Map, m.ID); err != nil {
		return err
	}
	if err := placeAdvance(tx, m, winner, winnerID); err != nil {
		return err
	}
	return settlePredictions(tx, m.ID, r.Score2 > r.Score1, false)
}

func placeAdvance(tx *sql.Tx, m matchState, name string, id int64) error {
	if m.Next == "" {
		return nil
	}
	if m.Side == 1 {
		_, err := tx.Exec("UPDATE matches SET player1=?,player1_id=? WHERE id=?", name, optionalID(id), m.Next)
		return err
	}
	_, err := tx.Exec("UPDATE matches SET player2=?,player2_id=? WHERE id=?", name, optionalID(id), m.Next)
	return err
}

func optionalID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

func reverseSettlement(tx *sql.Tx, m matchState) error {
	if m.Winner == "" || strings.EqualFold(m.Winner, "unplayed") {
		return nil
	}
	if m.Next != "" {
		var status string
		if err := tx.QueryRow("SELECT status FROM matches WHERE id=?", m.Next).Scan(&status); err != nil {
			return err
		}
		if status != "pending" {
			return errors.New("resolve the downstream match before reopening this result")
		}
		if err := placeAdvance(tx, m, "", 0); err != nil {
			return err
		}
	}
	for _, delta := range []struct {
		id    int64
		shift int
	}{{m.First, m.Shift1}, {m.Second, m.Shift2}} {
		if _, err := tx.Exec("UPDATE players SET elo=elo-?,matches_played=max(0,matches_played-1) WHERE id=?", delta.shift, delta.id); err != nil {
			return err
		}
	}
	return settlePredictions(tx, m.ID, false, true)
}

func roster(db *sql.DB) ([]entry, error) {
	rows, err := db.Query("SELECT id,name,elo FROM players WHERE lower(status) NOT IN ('inactive','banned') ORDER BY elo DESC,name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []entry
	for rows.Next() {
		var p entry
		if err := rows.Scan(&p.ID, &p.Name, &p.Elo); err != nil {
			return nil, err
		}
		entries = append(entries, p)
	}
	return entries, rows.Err()
}

type plannedMatch struct {
	ID, Stage, Format, Next string
	Round, Side             int
	First, Second           entry
	Bye                     bool
}

func planMatches(kind, groupFormat, playoffFormat string, groupSize int, players []entry) ([]plannedMatch, error) {
	if len(players) < 2 || len(players) > 128 {
		return nil, errors.New("select 2–128 players")
	}
	if groupSize < 2 || groupSize > 16 {
		return nil, errors.New("group size must be between 2 and 16")
	}
	if !validSeries(groupFormat) || !validSeries(playoffFormat) {
		return nil, errors.New("choose BO1, BO3, BO5, or BO7")
	}
	switch kind {
	case "knockout":
		return planKnockout(players, playoffFormat), nil
	case "league", "world cup":
		groups := splitGroups(kind, players, groupSize)
		var result []plannedMatch
		for i, group := range groups {
			stage := fmt.Sprintf("League %c", 'A'+i)
			if kind == "world cup" {
				stage = fmt.Sprintf("Group %c", 'A'+i)
			}
			result = append(result, roundRobin(group, stage, groupFormat)...)
		}
		return result, nil
	default:
		return nil, errors.New("choose a supported tournament format")
	}
}

func validSeries(format string) bool {
	return format == "BO1" || format == "BO3" || format == "BO5" || format == "BO7"
}

func splitGroups(kind string, players []entry, size int) [][]entry {
	n := (len(players) + size - 1) / size
	if kind == "league" {
		groups := make([][]entry, 0, n)
		for len(players) > 0 {
			width := min(size, len(players))
			if len(players)-width == 1 && width > 2 {
				width--
			}
			groups = append(groups, players[:width])
			players = players[width:]
		}
		return groups
	}
	n = min(n, len(players)/2)
	groups := make([][]entry, n)
	for i, player := range players {
		index := i % n
		if i/n%2 == 1 {
			index = n - 1 - index
		}
		groups[index] = append(groups[index], player)
	}
	return groups
}

func roundRobin(players []entry, stage, format string) []plannedMatch {
	list := append([]entry(nil), players...)
	if len(list)%2 == 1 {
		list = append(list, entry{})
	}
	var result []plannedMatch
	for round := 1; round < len(list); round++ {
		for j := 0; j < len(list)/2; j++ {
			one, two := list[j], list[len(list)-1-j]
			if one.ID != 0 && two.ID != 0 {
				result = append(result, plannedMatch{Stage: stage, Format: format, Round: round, First: one, Second: two})
			}
		}
		last := list[len(list)-1]
		copy(list[2:], list[1:])
		list[1] = last
	}
	return result
}

func planKnockout(players []entry, format string) []plannedMatch {
	width := 2
	for width < len(players) {
		width *= 2
	}
	seeds := []int{1, 2}
	for len(seeds) < width {
		var expanded []int
		for _, seed := range seeds {
			expanded = append(expanded, seed, 2*len(seeds)+1-seed)
		}
		seeds = expanded
	}
	positions := make([]entry, width)
	for i, seed := range seeds {
		if seed <= len(players) {
			positions[i] = players[seed-1]
		}
	}
	var result []plannedMatch
	for round, count := 1, width/2; count > 0; round, count = round+1, count/2 {
		for i := 0; i < count; i++ {
			m := plannedMatch{ID: newToken(10), Format: format, Stage: "Playoffs", Round: round}
			if round == 1 {
				m.First, m.Second = positions[i*2], positions[i*2+1]
				m.Bye = m.First.ID == 0 || m.Second.ID == 0
			}
			result = append(result, m)
		}
	}
	offset, count := 0, width/2
	for count > 1 {
		for i := 0; i < count; i++ {
			current := &result[offset+i]
			next := &result[offset+count+i/2]
			current.Next, current.Side = next.ID, i%2+1
			if current.Bye {
				winner := current.First
				if winner.ID == 0 {
					winner = current.Second
				}
				if current.Side == 1 {
					next.First = winner
				} else {
					next.Second = winner
				}
			}
		}
		offset, count = offset+count, count/2
	}
	return result
}

func insertPlan(tx *sql.Tx, event string, plan []plannedMatch) error {
	for _, m := range plan {
		if m.ID == "" {
			m.ID = newToken(10)
		}
		status, winner := "pending", ""
		if m.Bye {
			status, winner = "settled", m.First.Name
			if winner == "" {
				winner = m.Second.Name
			}
		}
		if _, err := tx.Exec(`INSERT INTO matches(id,tournament_id,stage,round_no,format,player1,player2,player1_id,player2_id,status,winner,next_match,next_side,created_here)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,1)`, m.ID, event, m.Stage, m.Round, m.Format, m.First.Name, m.Second.Name, optionalID(m.First.ID), optionalID(m.Second.ID),
			status, winner, blank(m.Next), optionalID(int64(m.Side))); err != nil {
			return err
		}
	}
	return nil
}

type standing struct {
	Stage, Name              string
	Wins, Losses, Difference int
	ID                       int64
	Elo                      int
}

func groupStandings(matches []matchState) []standing {
	rows := make(map[string]standing)
	for _, m := range matches {
		if m.Stage == "Playoffs" {
			continue
		}
		for i, p := range []struct {
			Name string
			ID   int64
		}{{m.Player1, m.First}, {m.Player2, m.Second}} {
			if p.Name == "" || strings.EqualFold(p.Name, "bye") {
				continue
			}
			key := m.Stage + "\x00" + nameKey(p.Name)
			s := rows[key]
			s.Stage, s.Name, s.ID = m.Stage, p.Name, p.ID
			if (m.Status == "settled" || m.Status == "archived" || m.Status == "completed") &&
				(nameKey(m.Winner) == nameKey(m.Player1) || nameKey(m.Winner) == nameKey(m.Player2)) {
				if nameKey(m.Winner) == nameKey(p.Name) {
					s.Wins++
				} else {
					s.Losses++
				}
				delta := m.Score1 - m.Score2
				if i == 1 {
					delta = -delta
				}
				s.Difference += delta
			}
			rows[key] = s
		}
	}
	result := make([]standing, 0, len(rows))
	for _, s := range rows {
		result = append(result, s)
	}
	sort.Slice(result, func(i, j int) bool {
		a, b := result[i], result[j]
		if a.Stage != b.Stage {
			return a.Stage < b.Stage
		}
		if a.Wins != b.Wins {
			return a.Wins > b.Wins
		}
		if a.Difference != b.Difference {
			return a.Difference > b.Difference
		}
		if a.Losses != b.Losses {
			return a.Losses < b.Losses
		}
		return a.Name < b.Name
	})
	return result
}
