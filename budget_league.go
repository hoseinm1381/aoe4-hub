package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const budgetPreset = "https://aoe2cm.net/preset/hekyr"

type budgetLeague struct {
	ID, Name, Withdrawn string
	Players             []budgetEntrant
}

type budgetEntrant struct {
	Name, World, Telegram, Status, PINHash string
	Registered, Kind, Selected, Seed       string
	Elo, Budget, Spent                     int
	Civs                                   map[string]int
}

type budgetLeagueReport struct {
	EventID                            string
	Players, Fixtures, CreatedAccounts int
	Reused, Applied                    bool
}

var budgetLineupItem = regexp.MustCompile(`^(.+?)(?:\s+#([1-9][0-9]*))?\s+\[([A-Z]+):([0-9]+)\]$`)
var legacyEventID = regexp.MustCompile(`^TOURNEY-[A-Z0-9]{6,24}$`)
var legacyWorldNumber = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)?(?:[Ee][+-]?[0-9]{1,2})?$`)

func budgetLineup(row sourceRecord) (map[string]int, error) {
	choices := make(map[string]int)
	var count, spent int
	for _, raw := range strings.Split(row["selected_civs"], ",") {
		item := budgetLineupItem.FindStringSubmatch(strings.TrimSpace(raw))
		if item == nil || !budgetCivilization(item[1]) {
			return nil, errors.New("an imported civilization is missing from preset hekyr")
		}
		ordinal := 1
		if item[2] != "" {
			ordinal = integer(item[2])
		}
		if ordinal != choices[item[1]]+1 {
			return nil, errors.New("civilization copies are out of sequence")
		}
		choices[item[1]]++
		count++
		spent += integer(item[4])
	}
	if count != 10 || count != integer(row["civs_count"]) || spent != integer(row["coins_spent"]) || spent > integer(row["coin_budget"]) {
		return nil, errors.New("the lineup does not match the saved slot count or cost")
	}
	return choices, nil
}

func prepareBudgetLeague(path, id, withdrawn string, out io.Writer) error {
	if !legacyEventID.MatchString(id) || nameKey(withdrawn) == "" {
		return errors.New("supply the source tournament ID and its confirmed withdrawn player")
	}
	sheets, _, err := workbookData(path)
	if err != nil {
		return err
	}
	tabs := make(map[string]sourceSheet)
	for _, sheet := range sheets {
		tabs[strings.ToLower(sheet.Name)] = sheet
	}
	batch := budgetLeague{ID: id, Withdrawn: withdrawn}
	declared := 0
	for _, event := range tabs["tournaments"].records("tournament_id") {
		if event["tournament_id"] == id && event["map_draft_bo1"] == budgetPreset && event["civ_draft_bo1"] == budgetPreset {
			if strings.EqualFold(event["status"], "archived") || strings.EqualFold(event["status"], "completed") {
				return errors.New("the source tournament is already archived")
			}
			batch.Name, declared = event["tournament_name"], integer(event["total_participants"])
		}
	}
	if batch.Name == "" || declared < 2 || declared > 16 {
		return errors.New("the source tournament and its BO1 preset could not be verified")
	}
	players := make(map[string]sourceRecord)
	for _, row := range tabs["players"].records("player_name") {
		key := nameKey(row["player_name"])
		if players[key] != nil {
			return errors.New("duplicate player names in the workbook")
		}
		players[key] = row
	}
	picks := make(map[string]sourceRecord)
	for _, row := range tabs["civ_shop_picks"].records("player_name") {
		key := nameKey(row["player_name"])
		if picks[key] != nil {
			return errors.New("more than one lineup was stored for a player")
		}
		picks[key] = row
	}
	withdrawals := 0
	for _, reg := range tabs["registration"].records("player_name") {
		key := nameKey(reg["player_name"])
		if key == nameKey(withdrawn) {
			withdrawals++
			continue
		}
		player, pick := players[key], picks[key]
		if player == nil || pick == nil {
			return fmt.Errorf("registration for %s has no player record or lineup", reg["player_name"])
		}
		delete(picks, key)
		world := budgetWorldID(player["aoe4_world_id"])
		for _, raw := range []string{reg["aoe4_id"], pick["aoe4_world_id"]} {
			if raw != "" && (budgetWorldID(raw) == "" || budgetWorldID(raw) != world) {
				return fmt.Errorf("profile IDs disagree for %s", reg["player_name"])
			}
		}
		if world == "" {
			registered, ok := signupTelegram(reg["telegram"])
			account, valid := signupTelegram(player["telegram_handle"])
			if !ok || !valid || account == "" || !strings.EqualFold(registered, account) {
				return fmt.Errorf("registration and account identity disagree for %s", reg["player_name"])
			}
		}
		civs, err := budgetLineup(pick)
		if err != nil {
			return fmt.Errorf("%s: %w", reg["player_name"], err)
		}
		pin := player["web_pin"]
		hash := ""
		if len(pin) >= 4 && len(pin) <= 128 {
			hash = saltedPassword(pin, newToken(18))
		}
		telegram := reg["telegram"]
		if player["telegram_handle"] != "" {
			telegram = player["telegram_handle"]
		}
		batch.Players = append(batch.Players, budgetEntrant{
			Name: player["player_name"], World: world, Telegram: telegram, Status: player["status"], PINHash: hash,
			Registered: legacyDate(reg["timestamp"]), Kind: reg["type"], Selected: legacyDate(pick["timestamp"]),
			Seed: pick["seed_tier"], Elo: integer(player["tournament_elo"]), Budget: integer(pick["coin_budget"]),
			Spent: integer(pick["coins_spent"]), Civs: civs,
		})
	}
	if withdrawals != 1 || len(picks) != 0 || len(batch.Players) != declared {
		return errors.New("the declared participant total, withdrawals and submitted lineups do not agree")
	}
	return json.NewEncoder(out).Encode(batch)
}

func budgetWorldID(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) > 32 || !legacyWorldNumber.MatchString(raw) {
		return ""
	}
	id, ok := new(big.Rat).SetString(raw)
	if !ok || !id.IsInt() || !id.Num().IsInt64() || id.Sign() <= 0 {
		return ""
	}
	return id.Num().String()
}

func stageBudgetLeague(db *sql.DB, in io.Reader, apply bool) (budgetLeagueReport, error) {
	var batch budgetLeague
	var report budgetLeagueReport
	decoder := json.NewDecoder(io.LimitReader(in, 256<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&batch); err != nil || !legacyEventID.MatchString(batch.ID) ||
		len(batch.Name) < 3 || len(batch.Name) > 100 || nameKey(batch.Withdrawn) == "" ||
		len(batch.Players) < 2 || len(batch.Players) > 16 {
		return report, errors.New("invalid staged league input")
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return report, errors.New("unexpected data after the staged league")
	}
	report.EventID, report.Players = batch.ID, len(batch.Players)
	tx, err := db.Begin()
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	var existing string
	err = tx.QueryRow("SELECT status FROM tournaments WHERE id=?", batch.ID).Scan(&existing)
	if err == nil {
		var same bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM settings WHERE key='budget_draft:'||? AND value='hekyr')", batch.ID).Scan(&same); err != nil {
			return report, err
		}
		if !same {
			return report, errors.New("an event with this ID already exists outside the staged league")
		}
		report.Reused = true
		err = tx.QueryRow("SELECT count(*) FROM matches WHERE tournament_id=?", batch.ID).Scan(&report.Fixtures)
		return report, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return report, err
	}
	opts := eventOptions{Group: "BO1", Playoff: "BO1", Size: len(batch.Players)}
	if _, err := tx.Exec(`INSERT INTO tournaments(id,name,kind,status,metadata) VALUES(?,?,'league','draft',?)`,
		batch.ID, batch.Name, jsonText(opts)); err != nil {
		return report, err
	}
	if err := setEventSetting(tx, "budget_draft:"+batch.ID, "hekyr"); err != nil {
		return report, err
	}
	var roster []entry
	seen := map[int64]bool{}
	for _, player := range batch.Players {
		if err := validateBudgetEntrant(player); err != nil {
			return report, err
		}
		e, created, err := importBudgetEntrant(tx, player)
		if err != nil {
			return report, fmt.Errorf("%s: %w", player.Name, err)
		}
		if seen[e.ID] || nameKey(player.Name) == nameKey(batch.Withdrawn) {
			return report, errors.New("the league roster contains an ineligible or duplicate player")
		}
		seen[e.ID] = true
		if created {
			report.CreatedAccounts++
		}
		roster = append(roster, e)
		if _, err := tx.Exec(`INSERT INTO registrations(player_id,player_name,world_id,telegram,kind,created,decision,tournament_id)
			VALUES (?,?,?,?,?,?,'approved',?)`, e.ID, e.Name, player.World, player.Telegram, player.Kind, player.Registered, batch.ID); err != nil {
			return report, err
		}
		if _, err := tx.Exec(`INSERT INTO civ_picks(player_id,player_name,seed,budget,spent,minimum,count,selection,created,tournament_id)
			VALUES (?,?,?,?,?,10,10,?,?,?)`, e.ID, e.Name, player.Seed, player.Budget, player.Spent,
			jsonText(player.Civs), player.Selected, batch.ID); err != nil {
			return report, err
		}
	}
	sort.Slice(roster, func(i, j int) bool {
		if roster[i].Elo != roster[j].Elo {
			return roster[i].Elo > roster[j].Elo
		}
		return roster[i].Name < roster[j].Name
	})
	plan, err := planMatches("league", "BO1", "BO1", len(roster), roster)
	if err != nil {
		return report, err
	}
	report.Fixtures = len(plan)
	if err := insertPlan(tx, batch.ID, plan); err != nil {
		return report, err
	}
	if err := audit(tx, "migration", "stage_budget_league", batch.ID,
		strconv.Itoa(report.Players)+" registered players with lineups; 1 confirmed withdrawal"); err != nil {
		return report, err
	}
	if apply {
		if err := tx.Commit(); err != nil {
			return report, err
		}
		report.Applied = true
	}
	return report, nil
}

func validateBudgetEntrant(player budgetEntrant) error {
	if nameKey(player.Name) == "" || len(player.Name) > 100 || len(player.Telegram) > 120 || len(player.Status) > 30 ||
		(player.World != "" && !validWorldID(player.World)) || player.Budget <= 0 || player.Spent < 0 || player.Spent > player.Budget {
		return errors.New("invalid roster data")
	}
	total := 0
	for name, copies := range player.Civs {
		if !budgetCivilization(name) || copies < 1 || copies > 10 {
			return errors.New("invalid civilization inventory")
		}
		total += copies
	}
	if total != 10 {
		return errors.New("a league lineup must have exactly ten slots")
	}
	return nil
}

func importBudgetEntrant(tx *sql.Tx, player budgetEntrant) (entry, bool, error) {
	var e entry
	var world, status string
	err := tx.QueryRow(`SELECT id,name,elo,COALESCE(world_id,''),status FROM players WHERE name_key=?`, nameKey(player.Name)).
		Scan(&e.ID, &e.Name, &e.Elo, &world, &status)
	if errors.Is(err, sql.ErrNoRows) {
		contact, valid := signupTelegram(player.Telegram)
		if (player.World == "" && (!valid || contact == "")) || strings.EqualFold(player.Status, "inactive") || strings.EqualFold(player.Status, "banned") {
			return e, false, errors.New("the new player's identity or status could not be verified")
		}
		conflict := false
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM players WHERE
			(?<>'' AND world_id IS NOT NULL AND CAST(world_id AS REAL)=CAST(? AS REAL)) OR
			(?<>'' AND lower(replace(trim(telegram_handle),'@',''))=lower(?)))`,
			player.World, player.World, contact, strings.TrimPrefix(contact, "@")).Scan(&conflict); err != nil {
			return e, false, err
		}
		if conflict {
			return e, false, errors.New("the profile ID belongs to an existing player under a different name")
		}
		e.Name, e.Elo = player.Name, player.Elo
		if e.Elo <= 0 || e.Elo > 10000 {
			e.Elo = 1000
		}
		err = tx.QueryRow(`INSERT INTO players(world_id,name,name_key,telegram_handle,status,elo)
			VALUES(?,?,?,?,'Active',?) RETURNING id`, blank(player.World), e.Name, nameKey(e.Name), player.Telegram, e.Elo).Scan(&e.ID)
	} else if err == nil && (world != "" && player.World != "" && budgetWorldID(world) != player.World ||
		strings.EqualFold(status, "inactive") || strings.EqualFold(status, "banned")) {
		return e, false, errors.New("the existing player's profile or status conflicts with the roster")
	}
	if err != nil {
		return e, false, err
	}
	var hasAccount bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM accounts WHERE player_id=?)", e.ID).Scan(&hasAccount); err != nil {
		return e, false, err
	}
	if hasAccount {
		return e, false, nil
	}
	if !validLegacyHash(player.PINHash) {
		return e, false, errors.New("this player has no usable legacy sign-in credential")
	}
	_, err = tx.Exec(`INSERT INTO accounts(username,password_hash,role,player_id,must_change,legacy_pin)
		VALUES(?,?,'player',?,1,1)`, e.Name, player.PINHash, e.ID)
	return e, err == nil, err
}
