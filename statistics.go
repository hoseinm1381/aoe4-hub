package main

import (
	"net/http"
	"sort"
)

type tournamentStat struct {
	Name, Flag              string
	Recorded, Wins, Decided int
}

func (s tournamentStat) WinRate() float64 {
	if s.Decided == 0 {
		return 0
	}
	return 100 * float64(s.Wins) / float64(s.Decided)
}

const recordedWinningSide = `CASE
	WHEN lower(trim(m.winner))=lower(trim(m.player1)) OR m.winner=p1.world_id THEN 1
	WHEN lower(trim(m.winner))=lower(trim(m.player2)) OR m.winner=p2.world_id THEN 2 ELSE 0 END`

const recordedTournamentMatches = `WITH matches_in_scope AS (
	SELECT m.map_name,m.civ1,m.civ2,
	` + recordedWinningSide + ` AS winning_side
	FROM matches m JOIN tournaments t ON t.id=m.tournament_id
	LEFT JOIN players p1 ON p1.id=m.player1_id LEFT JOIN players p2 ON p2.id=m.player2_id
	WHERE t.status IN ('active','archived','completed') AND (?='' OR t.id=?)
	AND lower(trim(m.winner)) NOT IN ('','unplayed','tbd')
)
`

func (a *app) stats(w http.ResponseWriter, r *http.Request) {
	a.tournamentHub(w, r, r.URL.Query().Get("event"), "stats")
}

func (a *app) buildTournamentStats(p *page) error {
	var err error
	if err := a.db.QueryRow(recordedTournamentMatches+"SELECT count(*) FROM matches_in_scope", p.Event.ID, p.Event.ID).Scan(&p.StatMatches); err != nil {
		return err
	}
	p.MapStatistics, err = a.readTournamentStats(recordedTournamentMatches+`SELECT trim(map_name),count(*),0,0
		FROM matches_in_scope WHERE trim(map_name)<>'' GROUP BY trim(map_name) COLLATE NOCASE ORDER BY count(*) DESC,1`, p.Event.ID, false)
	if err != nil {
		return err
	}
	p.CivStatistics, err = a.readTournamentStats(recordedTournamentMatches+`, selections AS (
		SELECT trim(civ1) AS civ,winning_side=1 AS won,winning_side<>0 AS decided FROM matches_in_scope
		UNION ALL SELECT trim(civ2),winning_side=2,winning_side<>0 FROM matches_in_scope)
		SELECT civ,count(*),sum(won),sum(decided) FROM selections WHERE civ<>'' GROUP BY civ COLLATE NOCASE ORDER BY count(*) DESC,civ`, p.Event.ID, true)
	if p.StatSort == "winrate" {
		sort.SliceStable(p.CivStatistics, func(i, j int) bool {
			left, right := p.CivStatistics[i], p.CivStatistics[j]
			if (left.Decided == 0) != (right.Decided == 0) {
				return left.Decided != 0
			}
			return left.WinRate() > right.WinRate()
		})
	}
	return err
}

func (a *app) readTournamentStats(query, event string, flags bool) ([]tournamentStat, error) {
	rows, err := a.db.Query(query, event, event)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var stats []tournamentStat
	for rows.Next() {
		var item tournamentStat
		if err := rows.Scan(&item.Name, &item.Recorded, &item.Wins, &item.Decided); err != nil {
			return nil, err
		}
		if flags {
			item.Flag = civilizationFlag(item.Name)
		}
		stats = append(stats, item)
	}
	return stats, rows.Err()
}
