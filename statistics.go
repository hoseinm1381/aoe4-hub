package main

import (
	"net/http"
	"strings"
)

type tournamentStat struct {
	Name, Flag     string
	Recorded, Wins int
}

const recordedTournamentMatches = `WITH matches_in_scope AS (
	SELECT m.map_name,m.civ1,m.civ2,
	CASE WHEN lower(m.winner)=lower(m.player1) OR m.winner=p1.world_id THEN 1
		WHEN lower(m.winner)=lower(m.player2) OR m.winner=p2.world_id THEN 2 ELSE 0 END AS winning_side
	FROM matches m JOIN tournaments t ON t.id=m.tournament_id
	LEFT JOIN players p1 ON p1.id=m.player1_id LEFT JOIN players p2 ON p2.id=m.player2_id
	WHERE t.status IN ('active','archived','completed') AND (?='' OR t.id=?)
	AND lower(trim(m.winner)) NOT IN ('','unplayed','tbd')
)
`

func (a *app) stats(w http.ResponseWriter, r *http.Request) {
	p := a.base(r, "Tournament statistics", "tournament-stats", false)
	if err := a.buildTournamentStats(&p, strings.TrimSpace(r.URL.Query().Get("event"))); err != nil {
		a.fail(w, r, false, err)
		return
	}
	a.render(w, p, http.StatusOK)
}

func (a *app) buildTournamentStats(p *page, selection string) error {
	var err error
	p.Events, err = a.getEvents(false)
	if err != nil {
		return err
	}
	for _, event := range p.Events {
		if selection == event.ID {
			p.Event = event
			break
		}
	}
	if err := a.db.QueryRow(recordedTournamentMatches+"SELECT count(*) FROM matches_in_scope", p.Event.ID, p.Event.ID).Scan(&p.StatMatches); err != nil {
		return err
	}
	p.MapStatistics, err = a.readTournamentStats(recordedTournamentMatches+`SELECT trim(map_name),count(*),0
		FROM matches_in_scope WHERE trim(map_name)<>'' GROUP BY trim(map_name) COLLATE NOCASE ORDER BY count(*) DESC,1`, p.Event.ID, false)
	if err != nil {
		return err
	}
	p.CivStatistics, err = a.readTournamentStats(recordedTournamentMatches+`, selections AS (
		SELECT trim(civ1) AS civ,winning_side=1 AS won FROM matches_in_scope
		UNION ALL SELECT trim(civ2),winning_side=2 FROM matches_in_scope)
		SELECT civ,count(*),sum(won) FROM selections WHERE civ<>'' GROUP BY civ COLLATE NOCASE ORDER BY count(*) DESC,civ`, p.Event.ID, true)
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
		if err := rows.Scan(&item.Name, &item.Recorded, &item.Wins); err != nil {
			return nil, err
		}
		if flags {
			item.Flag = civilizationFlag(item.Name)
		}
		stats = append(stats, item)
	}
	return stats, rows.Err()
}
