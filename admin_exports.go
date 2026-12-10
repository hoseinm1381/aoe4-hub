package main

import (
	"encoding/csv"
	"net/http"
	"net/url"
	"strings"
)

func (a *app) exportRegistrations(w http.ResponseWriter, r *http.Request, _ account) {
	filter := r.URL.Query().Get("decision")
	search := strings.TrimSpace(r.URL.Query().Get("q"))
	scope, eventID := r.URL.Query().Get("registration_scope"), r.URL.Query().Get("event")
	if scope != "event" && scope != "general" {
		scope = "all"
	}
	rows, err := a.db.Query(`SELECT r.player_name,r.world_id,r.telegram,r.decision,COALESCE(t.name,
		CASE WHEN r.signup_window<>'' THEN 'General sign-up' ELSE 'Legacy registration' END),r.created
		FROM registrations r LEFT JOIN tournaments t ON t.id=r.tournament_id
		WHERE `+registrationScopeSQL+` AND (?='' OR r.decision=?) AND instr(lower(r.player_name||' '||r.world_id||' '||r.telegram),lower(?))>0
		ORDER BY r.id DESC`, scope, scope, scope, eventID, filter, filter, search)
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
	q := url.Values{"lineup_history": {"1"}, "lineup_q": {r.URL.Query().Get("q")}}
	destination := url.URL{Path: a.adminPrefix() + "/tournaments", RawQuery: q.Encode(), Fragment: "saved-lineups"}
	http.Redirect(w, r, destination.String(), http.StatusSeeOther)
}

func (a *app) loadAdminLineups(r *http.Request, p *page) error {
	p.LineupQuery = strings.TrimSpace(r.URL.Query().Get("lineup_q"))
	p.LineupHistory = r.URL.Query().Get("lineup_history") == "1"
	if err := a.appendTable(p, "Saved lineups", []string{"Player", "Seed", "Coins spent", "Lineup", "Date", "Tournament"},
		`SELECT c.player_name,c.seed,c.spent,c.selection,c.created,COALESCE(t.name,
		CASE WHEN c.signup_window<>'' THEN 'General sign-up' ELSE 'Legacy registration' END)
		FROM civ_picks c LEFT JOIN tournaments t ON t.id=c.tournament_id
		WHERE instr(lower(c.player_name),lower(?))>0 AND (? OR c.tournament_id=?)
		ORDER BY c.id DESC LIMIT 200`, p.LineupQuery, p.LineupHistory, p.ManagedEvent.ID); err != nil {
		return err
	}
	for i := range p.Tables[0].Rows {
		p.Tables[0].Rows[i][3] = formatPicks(p.Tables[0].Rows[i][3])
	}
	return nil
}
