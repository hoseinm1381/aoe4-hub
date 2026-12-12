package main

import (
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"strconv"
)

type rankedPlayer struct {
	ID                                     int64
	Name                                   string
	Elo, Matches, Titles, Ranked, Position int
}

type playerTotals struct {
	Wins, Losses int
}

func (t *playerTotals) record(won bool) {
	if won {
		t.Wins++
	} else {
		t.Losses++
	}
}

func (t playerTotals) WinRate() float64 {
	if t.Wins+t.Losses == 0 {
		return 0
	}
	return 100 * float64(t.Wins) / float64(t.Wins+t.Losses)
}

type playerMatchRecord struct {
	OpponentID                 int64
	Opponent, Civ, Map, Format string
	Score, Against             int
	Won                        bool
}

type recentPlayerResult struct {
	playerMatchRecord
	Event, Recorded string
}

type playerEventRecord struct {
	ID, Name string
	playerTotals
	Matches []playerMatchRecord
}

type opponentRecord struct {
	ID   int64
	Name string
	playerTotals
}

type playerRecord struct {
	Player rankedPlayer
	playerTotals
	Events        []playerEventRecord
	Opponents     []opponentRecord
	Civilizations []tournamentStat
	Maps          []tournamentStat
	Recent        []recentPlayerResult
}

func (a *app) publicPlayer(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	p := a.base(r, "Player records", "player-record", false)
	record := &p.PlayerRecord
	err = a.loadPlayerIdentity(r, record, id)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		a.fail(w, r, false, err)
		return
	}
	p.Title = record.Player.Name
	if err := a.readPlayerMatches(r, record); err != nil {
		a.fail(w, r, false, err)
		return
	}
	a.render(w, p, http.StatusOK)
}

func (a *app) loadPlayerIdentity(r *http.Request, record *playerRecord, id int64) error {
	p := &record.Player
	return a.db.QueryRowContext(r.Context(), `SELECT id,name,elo,matches_played,tournaments_won,pc_1v1 FROM players WHERE id=?`, id).
		Scan(&p.ID, &p.Name, &p.Elo, &p.Matches, &p.Titles, &p.Ranked)
}

func (a *app) readPlayerMatches(r *http.Request, record *playerRecord) error {
	rows, err := a.db.QueryContext(r.Context(), `SELECT t.id,t.name,COALESCE(m.player1_id,0),COALESCE(m.player2_id,0),
		COALESCE(p1.name,m.player1),COALESCE(p2.name,m.player2),trim(m.civ1),trim(m.civ2),trim(m.map_name),m.format,
		m.score1,m.score2,`+recordedWinningSide+`,COALESCE(NULLIF(m.settled_at,''),NULLIF(t.ends,''),t.starts)
		FROM matches m JOIN tournaments t ON t.id=m.tournament_id
		LEFT JOIN players p1 ON p1.id=m.player1_id LEFT JOIN players p2 ON p2.id=m.player2_id
		WHERE (m.player1_id=? OR m.player2_id=?) AND t.status IN ('active','archived','completed')
		AND lower(trim(m.winner)) NOT IN ('','unplayed','tbd','bye')
		AND lower(trim(m.player1)) NOT IN ('','tbd','bye') AND lower(trim(m.player2)) NOT IN ('','tbd','bye')
		ORDER BY COALESCE(NULLIF(t.ends,''),t.starts) DESC,t.id,m.settled_at DESC,m.rowid DESC`, record.Player.ID, record.Player.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	events := make(map[string]int)
	opponents := make(map[string]*opponentRecord)
	civs := make(map[string]*tournamentStat)
	maps := make(map[string]*tournamentStat)
	for rows.Next() {
		var eventID, eventName, first, second, civ1, civ2, mapName, format, recorded string
		var firstID, secondID int64
		var score1, score2, winningSide int
		if err := rows.Scan(&eventID, &eventName, &firstID, &secondID, &first, &second, &civ1, &civ2,
			&mapName, &format, &score1, &score2, &winningSide, &recorded); err != nil {
			return err
		}
		if winningSide == 0 || firstID == secondID {
			continue
		}
		match := playerMatchRecord{OpponentID: secondID, Opponent: second, Civ: civ1, Map: mapName,
			Score: score1, Against: score2, Won: winningSide == 1}
		if firstID != record.Player.ID {
			match.OpponentID, match.Opponent, match.Civ = firstID, first, civ2
			match.Score, match.Against, match.Won = score2, score1, winningSide == 2
		}
		if validSeries(format) {
			match.Format = format
		}
		record.record(match.Won)
		index, exists := events[eventID]
		if !exists {
			index = len(record.Events)
			events[eventID] = index
			record.Events = append(record.Events, playerEventRecord{ID: eventID, Name: eventName})
		}
		event := &record.Events[index]
		event.record(match.Won)
		event.Matches = append(event.Matches, match)
		record.Recent = append(record.Recent, recentPlayerResult{match, eventName, recorded})
		sort.SliceStable(record.Recent, func(i, j int) bool { return record.Recent[i].Recorded > record.Recent[j].Recorded })
		record.Recent = record.Recent[:min(3, len(record.Recent))]
		opponentKey := "name:" + nameKey(match.Opponent)
		if match.OpponentID != 0 {
			opponentKey = "id:" + strconv.FormatInt(match.OpponentID, 10)
		}
		if opponents[opponentKey] == nil {
			opponents[opponentKey] = &opponentRecord{ID: match.OpponentID, Name: match.Opponent}
		}
		opponents[opponentKey].record(match.Won)
		recordPlayerPick(civs, match.Civ, match.Won)
		recordPlayerPick(maps, match.Map, match.Won)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, stats := range opponents {
		record.Opponents = append(record.Opponents, *stats)
	}
	sort.Slice(record.Opponents, func(i, j int) bool {
		left, right := record.Opponents[i], record.Opponents[j]
		if left.Wins+left.Losses != right.Wins+right.Losses {
			return left.Wins+left.Losses > right.Wins+right.Losses
		}
		return left.Name < right.Name
	})
	record.Civilizations = sortedPlayerPicks(civs)
	for i := range record.Civilizations {
		record.Civilizations[i].Flag = civilizationFlag(record.Civilizations[i].Name)
	}
	record.Maps = sortedPlayerPicks(maps)
	return nil
}

func recordPlayerPick(stats map[string]*tournamentStat, name string, won bool) {
	if name == "" {
		return
	}
	key := nameKey(name)
	if stats[key] == nil {
		stats[key] = &tournamentStat{Name: name}
	}
	pick := stats[key]
	pick.Recorded++
	pick.Decided++
	if won {
		pick.Wins++
	}
}

func sortedPlayerPicks(stats map[string]*tournamentStat) []tournamentStat {
	picks := make([]tournamentStat, 0, len(stats))
	for _, entry := range stats {
		picks = append(picks, *entry)
	}
	sort.Slice(picks, func(i, j int) bool {
		left, right := picks[i], picks[j]
		if left.Recorded != right.Recorded {
			return left.Recorded > right.Recorded
		}
		return left.Name < right.Name
	})
	return picks
}
