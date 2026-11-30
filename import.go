package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func integer(s string) int {
	return int(number(s))
}

func number(s string) float64 {
	v, _ := strconv.ParseFloat(s, 64)
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

func nameKey(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(s)), ""))
}

func blank(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func jsonText(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(data)
}

func legacyDate(s string) string {
	if s == "" {
		return ""
	}
	if serial := number(s); serial > 1000 && serial < 110000 {
		day, fraction := math.Modf(serial)
		t := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC).
			AddDate(0, 0, int(day)).
			Add(time.Duration(math.Round(fraction*86400)) * time.Second)
		if fraction == 0 {
			return t.Format(time.DateOnly)
		}
		return t.Format(time.DateTime)
	}
	for _, format := range []string{time.DateOnly, time.DateTime, "01/02/2006", "1/2/2006"} {
		if date, err := time.Parse(format, s); err == nil {
			return date.Format(formatForLegacyTime(date))
		}
	}
	return s
}

func formatForLegacyTime(date time.Time) string {
	if date.Hour() == 0 && date.Minute() == 0 && date.Second() == 0 {
		return time.DateOnly
	}
	return time.DateTime
}

var largeBestOf = regexp.MustCompile(`(?i)^BO\d+$`)

type importReport struct {
	Sheets                  map[string]int `json:"source_rows"`
	Tables                  map[string]int `json:"imported_rows"`
	ArchivedStatusConflicts int            `json:"open_match_rows_in_archived_events"`
	UnlinkedTeams           int            `json:"unlinked_match_player_slots"`
	UnlinkedWinners         int            `json:"unlinked_winner_names"`
	UnusualSeries           int            `json:"nonstandard_best_of_values"`
	PredictionRevisions     int            `json:"duplicate_legacy_prediction_rows"`
	UnlinkedPredictions     int            `json:"unlinked_prediction_rows"`
}

type workbookImport struct {
	tx       *sql.Tx
	players  map[string]int64
	worldIDs map[string]int64
	events   map[string]string
	matches  map[string]bool
	polls    map[string]bool
	bettors  map[string]bool
	report   importReport
}

func importWorkbook(db *sql.DB, filename string) (string, error) {
	sheets, checksum, err := workbookData(filename)
	if err != nil {
		return "", err
	}
	tx, err := db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var previous string
	err = tx.QueryRow("SELECT report FROM import_runs WHERE checksum=?", checksum).Scan(&previous)
	if err == nil {
		return previous, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	var populated int
	if err := tx.QueryRow("SELECT (SELECT count(*) FROM players)+(SELECT count(*) FROM tournaments)+(SELECT count(*) FROM import_runs)").Scan(&populated); err != nil {
		return "", err
	}
	if populated != 0 {
		return "", errors.New("import into a fresh database to preserve existing records")
	}
	m := workbookImport{tx: tx, players: map[string]int64{}, worldIDs: map[string]int64{}, events: map[string]string{}, matches: map[string]bool{}, polls: map[string]bool{}, bettors: map[string]bool{},
		report: importReport{Sheets: map[string]int{}, Tables: map[string]int{}}}
	byName := make(map[string]sourceSheet)
	for _, sheet := range sheets {
		byName[strings.ToLower(sheet.Name)] = sheet
		if err := m.archive(sheet); err != nil {
			return "", err
		}
	}
	for _, name := range []string{"players", "tournaments", "matches"} {
		if len(byName[name].Rows) == 0 {
			return "", fmt.Errorf("missing required sheet %s", name)
		}
	}
	steps := []struct {
		sheet, key string
		write      func(sourceRecord) error
	}{
		{"players", "player_name", m.player}, {"tournaments", "tournament_id", m.event},
		{"matches", "match_id", m.match}, {"registration", "player_name", m.registration},
		{"config_maps", "map_id", m.mapRecord}, {"config_civs", "civilization_name", m.civ},
		{"player_civs", "civilization", m.playerCiv}, {"civ_shop_picks", "timestamp", m.pick},
		{"poll_logs", "poll_id", m.poll}, {"bet_leaderboard", "telegram_id", m.bettor},
		{"bet_logs", "poll_id", m.prediction},
	}
	for _, step := range steps {
		for index, row := range byName[step.sheet].records(step.key) {
			if err := step.write(row); err != nil {
				return "", fmt.Errorf("%s data record %d: %w", step.sheet, index+1, err)
			}
		}
	}
	if err := seedDraftCatalog(tx); err != nil {
		return "", err
	}
	for _, table := range []string{"players", "tournaments", "matches", "registrations", "maps", "civs", "player_civs", "civ_picks", "prediction_polls", "bettors", "predictions", "legacy_rows"} {
		var count int
		if err := tx.QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil {
			return "", err
		}
		m.report.Tables[table] = count
	}
	result := jsonText(m.report)
	if _, err := tx.Exec("INSERT INTO import_runs(checksum,report) VALUES(?,?)", checksum, result); err != nil {
		return "", err
	}
	return result, tx.Commit()
}

func seedDraftCatalog(tx *sql.Tx) error {
	for _, tier := range []struct {
		name string
		cost int
		civs []string
	}{
		{"S", 5, []string{"Chinese", "Zhu Xi's Legacy", "Byzantines", "Vikings"}},
		{"A", 4, []string{"Rus", "Malians", "House of Lancaster", "Tughlaq Dynasty", "Knights Templar"}},
		{"B", 3, []string{"French", "Macedonian Dynasty", "Ottomans", "Golden Horde", "Scots", "Holy Roman Empire", "Ayyubids", "Jin Dynasty"}},
		{"C", 2, []string{"Abbasid Dynasty", "Japanese", "Order of the Dragon", "Jeanne d'Arc", "Delhi Sultanate", "Sengoku Daimyo", "English"}},
		{"D", 1, []string{"Mongols"}},
	} {
		for _, name := range tier.civs {
			if _, err := tx.Exec("INSERT INTO civs(name,cost,tier) VALUES(?,?,?) ON CONFLICT(name) DO UPDATE SET cost=excluded.cost,tier=excluded.tier", name, tier.cost, tier.name); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *workbookImport) archive(sheet sourceSheet) error {
	m.report.Sheets[sheet.Name] = len(sheet.Rows)
	if _, err := m.tx.Exec("INSERT INTO legacy_sheets VALUES(?,?)", sheet.Name, sheet.Visibility); err != nil {
		return err
	}
	sensitive := make(map[int]bool)
	for _, row := range sheet.Rows {
		for i, cell := range row.Cells {
			switch keyName(cell) {
			case "web_pin", "password", "token", "secret", "api_key":
				sensitive[i] = true
			}
		}
	}
	for _, row := range sheet.Rows {
		for i := range sensitive {
			if i < len(row.Cells) {
				row.Cells[i] = "[removed]"
			}
		}
		if _, err := m.tx.Exec("INSERT INTO legacy_rows VALUES(?,?,?)", sheet.Name, row.Number, jsonText(row.Cells)); err != nil {
			return err
		}
	}
	return nil
}

func (m *workbookImport) exec(query string, args ...any) error {
	_, err := m.tx.Exec(query, args...)
	return err
}

func (m *workbookImport) player(r sourceRecord) error {
	elo := integer(r["tournament_elo"])
	if r["tournament_elo"] == "" {
		elo = 1000
	}
	result, err := m.tx.Exec(`INSERT INTO players(world_id,name,name_key,telegram_handle,telegram_chat_id,status,elo,matches_played,tournaments_won,pc_1v1,pc_2v2,pc_3v3,pc_4v4,console_1v1)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, blank(r["aoe4_world_id"]), r["player_name"], nameKey(r["player_name"]), r["telegram_handle"], r["telegram_chat_id"],
		r["status"], elo, integer(r["matches_played"]), integer(r["tournaments_won"]), integer(r["pc_1v1"]), integer(r["pc_2v2"]), integer(r["pc_3v3"]), integer(r["pc_4v4"]), integer(r["console_1v1"]))
	if err != nil {
		return err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return err
	}
	m.players[nameKey(r["player_name"])] = id
	if r["aoe4_world_id"] != "" {
		m.worldIDs[r["aoe4_world_id"]] = id
	}
	return nil
}

func (m *workbookImport) id(name, world string) any {
	if v := m.worldIDs[world]; v > 0 {
		return v
	}
	if v := m.players[nameKey(name)]; v > 0 {
		return v
	}
	return nil
}

func (m *workbookImport) event(r sourceRecord) error {
	id := r["tournament_id"]
	m.events[id] = strings.ToLower(r["status"])
	return m.exec(`INSERT INTO tournaments(id,name,kind,status,starts,ends,winner,runner_up,notes,metadata) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		id, r["tournament_name"], r["tournament_type"], m.events[id], legacyDate(r["start_date"]), legacyDate(r["end_date"]), r["winner_id"], r["runner_up_id"], r["notes"], jsonText(r))
}

func (m *workbookImport) match(r sourceRecord) error {
	id, event := r["match_id"], r["tournament_id"]
	m.matches[id] = true
	status := strings.ToLower(r["match_status"])
	var eventID any
	if eventStatus, ok := m.events[event]; ok {
		eventID = event
		if eventStatus == "archived" && status != "archived" && status != "settled" && status != "completed" {
			m.report.ArchivedStatusConflicts++
		}
	}
	one := m.id(r["player1_id"], r["player1_id"])
	two := m.id(r["player2_id"], r["player2_id"])
	for _, candidate := range []struct {
		id   any
		name string
	}{{one, r["player1_id"]}, {two, r["player2_id"]}} {
		if candidate.id == nil && candidate.name != "" && !strings.EqualFold(candidate.name, "bye") {
			m.report.UnlinkedTeams++
		}
	}
	winner := r["winner_id"]
	if winner != "" && !strings.EqualFold(winner, "unplayed") && m.id(winner, winner) == nil {
		m.report.UnlinkedWinners++
	}
	format := strings.ToUpper(r["format"])
	if largeBestOf.MatchString(format) && format != "BO1" && format != "BO3" && format != "BO5" && format != "BO7" {
		m.report.UnusualSeries++
	}
	proposal := map[string]any{"Winner": r["proposed_winner"], "Civ1": r["proposed_p1_civ"], "Civ2": r["proposed_p2_civ"], "Map": r["proposed_map"]}
	return m.exec(`INSERT INTO matches(id,tournament_id,stage,format,player1,player2,player1_id,player2_id,score1,score2,status,winner,settled_at,shift1,shift2,civ1,civ2,map_name,reported_by,proposal)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, eventID, r["stage"], format, r["player1_id"], r["player2_id"], one, two,
		integer(r["p1_score"]), integer(r["p2_score"]), status, winner, legacyDate(r["settled_at"]), integer(r["p1_elo_shift"]), integer(r["p2_elo_shift"]),
		r["p1_civ"], r["p2_civ"], r["map_name"], m.id(r["submitted_by"], ""), jsonText(proposal))
}

func (m *workbookImport) registration(r sourceRecord) error {
	return m.exec("INSERT INTO registrations(player_id,player_name,world_id,telegram,kind,created,decision) VALUES(?,?,?,?,?,?,'imported')",
		m.id(r["player_name"], r["aoe4_id"]), r["player_name"], r["aoe4_id"], r["telegram"], r["type"], legacyDate(r["timestamp"]))
}

func (m *workbookImport) mapRecord(r sourceRecord) error {
	return m.exec("INSERT INTO maps VALUES(?,?,?,?)", r["map_id"], r["map_name"], r["map_type"], r["map_status"])
}

func (m *workbookImport) civ(r sourceRecord) error {
	return m.exec("INSERT INTO civs(name,tier) VALUES(?,?)", r["civilization_name"], r["dlc"])
}

func (m *workbookImport) playerCiv(r sourceRecord) error {
	player := m.id(r["player_name"], r["aoe4_world_id"])
	if player == nil {
		return nil
	}
	return m.exec("INSERT INTO player_civs VALUES(?,?,?,?,?,?,?)", player, r["civilization"], integer(r["games_played"]), integer(r["wins"]), number(r["raw_win_rate"]), number(r["bayesian_win_rate"]), number(r["elo_modifier"]))
}

func (m *workbookImport) pick(r sourceRecord) error {
	return m.exec("INSERT INTO civ_picks(player_id,player_name,seed,budget,spent,minimum,count,selection,created) VALUES(?,?,?,?,?,?,?,?,?)",
		m.id(r["player_name"], r["aoe4_world_id"]), r["player_name"], r["seed_tier"], integer(r["coin_budget"]), integer(r["coins_spent"]),
		integer(r["min_civs_required"]), integer(r["civs_count"]), r["selected_civs"], legacyDate(r["timestamp"]))
}

func (m *workbookImport) poll(r sourceRecord) error {
	var match any
	if m.matches[r["match_id"]] {
		match = r["match_id"]
	}
	m.polls[r["poll_id"]] = true
	return m.exec("INSERT INTO prediction_polls VALUES(?,?,?,?,?,?,?)", r["poll_id"], match, r["player_1"], r["player_2"], number(r["p1_prob"]), number(r["p2_prob"]), strings.ToLower(r["status"]))
}

func (m *workbookImport) bettor(r sourceRecord) error {
	m.bettors[r["telegram_id"]] = true
	return m.exec("INSERT INTO bettors VALUES(?,?,?,?,?)", r["telegram_id"], r["first_name"], r["username"], integer(r["points"]), legacyDate(r["updated_at"]))
}

func (m *workbookImport) prediction(r sourceRecord) error {
	poll, bettor := r["poll_id"], r["telegram_id"]
	if !m.polls[poll] || !m.bettors[bettor] {
		m.report.UnlinkedPredictions++
		return nil // The source row remains in the workbook archive.
	}
	var exists bool
	if err := m.tx.QueryRow("SELECT EXISTS(SELECT 1 FROM predictions WHERE poll_id=? AND bettor_id=?)", poll, bettor).Scan(&exists); err != nil {
		return err
	}
	if exists {
		m.report.PredictionRevisions++
	}
	status := strings.ToLower(r["outcome"])
	if status == "" {
		status = "pending"
	}
	return m.exec(`INSERT INTO predictions VALUES(?,?,?,?,?,?) ON CONFLICT(poll_id,bettor_id) DO UPDATE SET
		choice=excluded.choice,payout=excluded.payout,outcome=excluded.outcome,created=excluded.created
		WHERE excluded.created>=predictions.created`, poll, bettor, integer(r["option_id"]), integer(r["payout"]), status, legacyDate(r["created_at"]))
}
