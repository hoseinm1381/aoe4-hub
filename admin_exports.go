package main

import (
	"encoding/csv"
	"net/http"
	"strings"
)

func (a *app) exportRegistrations(w http.ResponseWriter, r *http.Request, _ account) {
	filter := r.URL.Query().Get("decision")
	search := strings.TrimSpace(r.URL.Query().Get("q"))
	rows, err := a.db.Query(`SELECT r.player_name,r.world_id,r.telegram,r.decision,COALESCE(t.name,
		CASE WHEN r.signup_window<>'' THEN 'General sign-up' ELSE 'Legacy registration' END),r.created
		FROM registrations r LEFT JOIN tournaments t ON t.id=r.tournament_id
		WHERE (?='' OR r.decision=?) AND instr(lower(r.player_name||' '||r.world_id||' '||r.telegram),lower(?))>0
		ORDER BY r.id DESC`, filter, filter, search)
	if err != nil {
		a.fail(w, r, true, err)
		return
	}
	defer rows.Close()
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="aoe4-registrations.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte{0xef, 0xbb, 0xbf})
	c := csv.NewWriter(w)
	defer c.Flush()
	if err := c.Write([]string{"Player", "AoE4 World ID", "Telegram", "Decision", "Event", "Submitted"}); err != nil {
		return
	}
	for rows.Next() {
		record := make([]string, 6)
		if err := rows.Scan(&record[0], &record[1], &record[2], &record[3], &record[4], &record[5]); err != nil {
			return
		}
		for i, value := range record {
			record[i] = safeCSVCell(value)
		}
		if err := c.Write(record); err != nil {
			return
		}
	}
}

func safeCSVCell(value string) string {
	trimmed := strings.TrimLeft(value, " \t\r\n")
	if trimmed != "" && strings.ContainsRune("=+-@", rune(trimmed[0])) {
		return "'" + value
	}
	return value
}

func (a *app) adminLineups(w http.ResponseWriter, r *http.Request, _ account) {
	p := a.base(r, "Tournament lineups", "tables", true)
	p.Query = strings.TrimSpace(r.URL.Query().Get("q"))
	if err := a.appendTable(&p, "Saved lineups", []string{"Player", "Seed", "Coins spent", "Lineup", "Date", "Tournament"},
		`SELECT c.player_name,c.seed,c.spent,c.selection,c.created,COALESCE(t.name,
		CASE WHEN c.signup_window<>'' THEN 'General sign-up' ELSE 'Legacy registration' END)
		FROM civ_picks c LEFT JOIN tournaments t ON t.id=c.tournament_id
		WHERE instr(lower(c.player_name),lower(?))>0 ORDER BY c.id DESC LIMIT 200`, p.Query); err != nil {
		a.fail(w, r, true, err)
		return
	}
	for i := range p.Tables[0].Rows {
		p.Tables[0].Rows[i][3] = formatPicks(p.Tables[0].Rows[i][3])
	}
	a.render(w, p, http.StatusOK)
}
