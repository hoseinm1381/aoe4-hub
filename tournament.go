package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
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
	Revision                string `json:"-"`
}

// Keep the first report inline so pending results written by older versions still load.
type resultProposal struct {
	resultReport
	Counter *resultReport `json:",omitempty"`
}

type matchState struct {
	ID, Event, Stage, Format, Player1, Player2, Status, Winner string
	Next, Proposal, EventStatus, EventName, Civ1, Civ2, Map    string
	First, Second, Reporter                                    int64
	Score1, Score2, Shift1, Shift2, Side, Round                int
	Local                                                      bool
	Maps                                                       []string
}

const finishedMatchSQL = "m.status IN ('settled','completed','archived')"

const matchQuery = `SELECT m.id,COALESCE(m.tournament_id,''),m.stage,m.format,m.player1,m.player2,m.status,m.winner,
	COALESCE(m.next_match,''),m.proposal,COALESCE(t.status,''),COALESCE(m.player1_id,0),COALESCE(m.player2_id,0),COALESCE(m.reported_by,0),
	m.score1,m.score2,m.shift1,m.shift2,COALESCE(m.next_side,0),m.round_no,m.created_here,COALESCE(t.name,''),m.civ1,m.civ2,m.map_name,
	CASE WHEN json_valid(t.metadata) THEN coalesce(json_extract(t.metadata,'$.Maps'),'[]') ELSE '[]' END
	FROM matches m LEFT JOIN tournaments t ON t.id=m.tournament_id`

func (m *matchState) scan(row interface{ Scan(...any) error }) error {
	var maps string
	if err := row.Scan(&m.ID, &m.Event, &m.Stage, &m.Format, &m.Player1, &m.Player2, &m.Status, &m.Winner, &m.Next, &m.Proposal, &m.EventStatus,
		&m.First, &m.Second, &m.Reporter, &m.Score1, &m.Score2, &m.Shift1, &m.Shift2, &m.Side, &m.Round, &m.Local, &m.EventName,
		&m.Civ1, &m.Civ2, &m.Map, &maps); err != nil {
		return err
	}
	return json.Unmarshal([]byte(maps), &m.Maps)
}

func (m matchState) finished() bool {
	return m.Status == "settled" || m.Status == "completed" || m.Status == "archived"
}

func (m matchState) mutable() bool {
	return m.EventStatus == "active" && (m.Format == "BO1" || m.Format == "BO3" || m.Format == "BO5" || m.Format == "BO7") && m.First > 0 && m.Second > 0
}

func (m matchState) participant(player int64) bool {
	return player > 0 && (player == m.First || player == m.Second)
}

func (m matchState) result() resultReport {
	return resultReport{Score1: m.Score1, Score2: m.Score2, Civ1: m.Civ1, Civ2: m.Civ2, Map: m.Map, Winner: m.Winner}
}

func (m matchState) archivedResult() bool {
	return (m.EventStatus == "archived" || m.EventStatus == "completed") &&
		(m.Status == "settled" || m.Status == "archived" || m.Status == "completed") &&
		m.Winner != "" && !strings.EqualFold(m.Winner, "Unplayed")
}

func (m matchState) reviewingResult() bool {
	return m.Status == "waiting_confirmation" || m.Status == "disputed"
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
	if (!m.mutable() && !(admin && action == "details" && m.archivedResult())) ||
		(!admin && !m.participant(who.Player)) {
		return errors.New("this match cannot be updated")
	}
	detail := ""
	switch action {
	case "report":
		if !admin && !draftMoveOpen(m) && !m.reviewingResult() {
			return errors.New("this match already has a result or is awaiting review")
		}
		if !m.acceptedScore(report) {
			return errors.New("the score must show a completed series for this match format")
		}
		if admin {
			detail = jsonText(struct {
				Before, After resultReport
				Reports       json.RawMessage
			}{m.result(), report, json.RawMessage(m.Proposal)})
			err = saveAdminResult(tx, m, report)
			break
		}
		enabled, draftErr := budgetDraftEnabled(tx, m)
		if draftErr != nil {
			return draftErr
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
		} else if err := checkMatchResult(tx, m, resultReport{}, report); err != nil {
			return err
		}
		detail = jsonText(report)
		err = savePlayerReport(tx, m, who.Player, report)
	case "details":
		if !admin || !m.archivedResult() {
			return errors.New("this match cannot be updated")
		}
		budget, err := budgetDraftEnabled(tx, m)
		if err != nil {
			return err
		}
		if budget {
			m.Maps = budgetMaps
			if err := checkBudgetResultCivs(tx, m, report); err != nil {
				return err
			}
		}
		if err := checkMatchResult(tx, m, m.result(), report); err != nil {
			return err
		}
		detail = jsonText(struct{ Before, After [3]string }{
			[3]string{m.Civ1, m.Civ2, m.Map}, [3]string{report.Civ1, report.Civ2, report.Map},
		})
		_, err = tx.Exec("UPDATE matches SET civ1=?,civ2=?,map_name=? WHERE id=?", report.Civ1, report.Civ2, report.Map, m.ID)
		if err != nil {
			return err
		}
	case "confirm", "dispute":
		if m.Status != "waiting_confirmation" && !(admin && m.Status == "disputed") {
			return errors.New("there is no pending result to review")
		}
		if !admin && m.Reporter == who.Player {
			return errors.New("the other player must review the result")
		}
		if report.Revision != "" && report.Revision != resultRevision(m.Proposal) {
			return errors.New("The reported result changed. Review it again before confirming.")
		}
		if action == "dispute" {
			_, err = tx.Exec("UPDATE matches SET status='disputed' WHERE id=?", m.ID)
		} else {
			var pending resultProposal
			if err := json.Unmarshal([]byte(m.Proposal), &pending); err != nil {
				return err
			}
			report = pending.resultReport
			if !m.acceptedScore(report) {
				return errors.New("the proposal has no complete series score")
			}
			detail = m.Proposal
			err = settle(tx, m, report)
		}
	case "reset", "reset_match", "unplayed":
		if !admin {
			return errors.New("an administrator must resolve this match")
		}
		if m.Status == "settled" {
			if action == "reset" {
				enabled, err := budgetDraftEnabled(tx, m)
				if err != nil {
					return err
				}
				if enabled {
					if err := checkBudgetResultCivs(tx, m, resultReport{}); err != nil {
						return err
					}
				}
			}
			if err := reverseSettlement(tx, m); err != nil {
				return err
			}
		}
		if action == "reset_match" {
			// Delete the room in the same transaction so reopening never reserves
			// obsolete draft picks or leaves half of the reset committed.
			if err := deleteOfficialDraft(tx, m.ID); err != nil {
				return err
			}
			detail = jsonText(m.result())
		} else if err := clearDraftReset(tx, m.ID); err != nil {
			return err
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
	if err = audit(tx, who.Name, action, m.ID, detail); err != nil {
		return err
	}
	return tx.Commit()
}

func savePlayerReport(tx *sql.Tx, m matchState, player int64, report resultReport) error {
	proposed := resultProposal{resultReport: report}
	first := player
	status := "waiting_confirmation"
	if m.reviewingResult() {
		if err := json.Unmarshal([]byte(m.Proposal), &proposed); err != nil {
			return err
		}
		first = m.Reporter
		if player == first {
			proposed.resultReport = report
		} else {
			proposed.Counter = &report
		}
		if proposed.Counter != nil {
			if agreed, ok := agreedResult(proposed.resultReport, *proposed.Counter); ok {
				return settle(tx, m, agreed)
			}
			status = "disputed"
		} else if m.Status == "disputed" {
			status = "disputed" // Preserve an older dispute without a counter-report.
		}
	}
	_, err := tx.Exec("UPDATE matches SET status=?,reported_by=?,proposal=? WHERE id=?", status, first, jsonText(proposed), m.ID)
	return err
}

func agreedResult(first, second resultReport) (resultReport, bool) {
	if first.Score1 != second.Score1 || first.Score2 != second.Score2 {
		return first, false
	}
	for _, field := range []struct {
		first  *string
		second string
	}{{&first.Civ1, second.Civ1}, {&first.Civ2, second.Civ2}, {&first.Map, second.Map}} {
		if *field.first == "" {
			*field.first = field.second
		} else if field.second != "" && *field.first != field.second {
			return first, false
		}
	}
	return first, true
}

func saveAdminResult(tx *sql.Tx, m matchState, report resultReport) error {
	before := m.result()
	budget, err := budgetDraftEnabled(tx, m)
	if err != nil {
		return err
	}
	if budget {
		m.Maps = budgetMaps
		if err := checkBudgetResultCivs(tx, m, report); err != nil {
			return err
		}
	}
	if err := checkMatchResult(tx, m, before, report); err != nil {
		return err
	}
	if m.Status == "settled" {
		if m.acceptedScore(before) && (before.Score2 > before.Score1) == (report.Score2 > report.Score1) {
			_, err := tx.Exec("UPDATE matches SET score1=?,score2=?,civ1=?,civ2=?,map_name=? WHERE id=?",
				report.Score1, report.Score2, report.Civ1, report.Civ2, report.Map, m.ID)
			return err
		}
		if err := reverseSettlement(tx, m); err != nil {
			return err
		}
	}
	return settle(tx, m, report)
}

func resultRevision(proposal string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(proposal)))
}

func checkBudgetResultCivs(tx *sql.Tx, m matchState, report resultReport) error {
	if report.Civ1 == "" || report.Civ2 == "" {
		room, err := loadDraftRoom(tx, m.ID, "")
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if report.Civ1 == "" {
			report.Civ1 = room.Civ[0]
		}
		if report.Civ2 == "" {
			report.Civ2 = room.Civ[1]
		}
	}
	for _, pick := range []struct {
		player        int64
		name, current string
	}{{m.First, report.Civ1, m.Civ1}, {m.Second, report.Civ2, m.Civ2}} {
		if pick.name == "" || (m.finished() && pick.name == pick.current) {
			continue
		}
		cards, err := lineupCardsExcept(tx, m.Event, pick.player, m.ID)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(cards, func(card draftCard) bool {
			return card.Name == pick.name && card.Remaining > 0
		}) {
			return errors.New("Choose a civilization with a copy available in that player's tournament lineup.")
		}
	}
	return nil
}

func checkMatchResult(tx *sql.Tx, m matchState, before, after resultReport) error {
	if after.Civ1 == before.Civ1 {
		after.Civ1 = ""
	}
	if after.Civ2 == before.Civ2 {
		after.Civ2 = ""
	}
	if after.Map == before.Map {
		after.Map = ""
	}
	if len(m.Maps) > 0 && after.Map != "" {
		if !slices.Contains(m.Maps, after.Map) {
			return errors.New("Choose a map from this tournament's pool.")
		}
		after.Map = ""
	}
	return checkResultCatalog(tx, after)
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
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM maps WHERE name=? AND lower(trim(status)) IN ('','active'))", r.Map).Scan(&exists); err != nil {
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
		var used bool
		if err := tx.QueryRow(`SELECT status, EXISTS(SELECT 1 FROM prediction_polls WHERE match_id=?1)
			OR EXISTS(SELECT 1 FROM draft_rooms WHERE match_id=?1) FROM matches WHERE id=?1`, m.Next).Scan(&status, &used); err != nil {
			return err
		}
		if status != "pending" || used {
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
	rows, err := db.Query("SELECT id,name,elo FROM players WHERE lower(status)<>'banned' ORDER BY elo DESC,name")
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
