package main

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

const worldBase = "https://aoe4world.com/api/v0"

var worldClient = &http.Client{Timeout: 8 * time.Second}

type worldMode struct {
	Rating int `json:"rating"`
	Games  int `json:"games_count"`
	Wins   int `json:"wins_count"`
}

type worldProfile struct {
	ID    int64                `json:"profile_id"`
	Name  string               `json:"name"`
	Modes map[string]worldMode `json:"modes"`
}

func worldGet(ctx context.Context, path string, dest any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, worldBase+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Dorham-AoE4-Hub/1")
	req.Header.Set("Accept", "application/json")
	resp, err := worldClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("AoE4 World returned %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(dest)
}

func validWorldID(id string) bool {
	n, err := strconv.ParseInt(id, 10, 64)
	return err == nil && n > 0 && strconv.FormatInt(n, 10) == id
}

func (p worldProfile) modeDetails(keys ...string) worldMode {
	for _, key := range keys {
		if m, ok := p.Modes[key]; ok && m.Rating > 0 {
			return m
		}
	}
	return worldMode{}
}

func (p worldProfile) mode(keys ...string) (rating, games int) {
	m := p.modeDetails(keys...)
	return m.Rating, m.Games
}

func (p worldProfile) ranked() [5]int {
	one, _ := p.mode("rm_1v1_elo", "rm_solo_elo", "rm_solo", "qm_1v1")
	two, _ := p.mode("rm_2v2_elo", "rm_2v2", "qm_2v2")
	three, _ := p.mode("rm_3v3_elo", "rm_3v3", "qm_3v3")
	four, _ := p.mode("rm_4v4_elo", "rm_4v4", "qm_4v4")
	console, _ := p.mode("rm_1v1_console_elo", "rm_solo_console_elo", "rm_solo_console", "qm_1v1_console")
	return [5]int{one, two, three, four, console}
}

func syncWorld(db *sql.DB) error {
	rows, err := db.Query("SELECT id,world_digits(world_id) FROM players WHERE world_id IS NOT NULL ORDER BY id")
	if err != nil {
		return err
	}
	type player struct {
		id    int64
		world string
	}
	var players []player
	for rows.Next() {
		var p player
		if err := rows.Scan(&p.id, &p.world); err != nil {
			rows.Close()
			return err
		}
		players = append(players, p)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	var succeeded, failed int
	for _, p := range players {
		if !validWorldID(p.world) {
			continue
		}
		var profile worldProfile
		if err := worldGet(context.Background(), "/players/"+p.world, &profile); err != nil {
			failed++
		} else {
			r := profile.ranked()
			if r == [5]int{} {
				failed++
			} else {
				if _, err := db.Exec("UPDATE players SET pc_1v1=?,pc_2v2=?,pc_3v3=?,pc_4v4=?,console_1v1=? WHERE id=?", r[0], r[1], r[2], r[3], r[4], p.id); err != nil {
					return err
				}
				succeeded++
			}
		}
		time.Sleep(400 * time.Millisecond)
	}
	_, err = db.Exec("INSERT INTO audit(actor,action,target,detail) VALUES('system','ratings_sync','AoE4 World',?)", fmt.Sprintf("%d updated, %d unavailable", succeeded, failed))
	if err != nil {
		return err
	}
	if failed > 0 && succeeded == 0 {
		return errors.New("no player ratings could be refreshed")
	}
	return nil
}

type teamMember struct {
	ID, Name    string
	Rating      int
	Modes       [4]teamMode
	RankedGames int
}

type teamMode struct {
	Label string
	worldMode
}

func estimateTeam(ctx context.Context, ids []string) ([]teamMember, int, int, error) {
	seen := make(map[string]bool)
	var members []teamMember
	total, low, high := 0, 0, 0
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if !validWorldID(id) || seen[id] {
			return nil, 0, 0, errors.New("enter distinct numeric AoE4 World player IDs")
		}
		seen[id] = true
		var p worldProfile
		if err := worldGet(ctx, "/players/"+id, &p); err != nil {
			return nil, 0, 0, err
		}
		m := teamMember{ID: id, Name: p.Name}
		weighted, weights := 0.0, 0.0
		for i, keys := range [][]string{{"rm_1v1_elo", "rm_solo_elo", "rm_solo"}, {"rm_2v2_elo", "rm_2v2"}, {"rm_3v3_elo", "rm_3v3"}, {"rm_4v4_elo", "rm_4v4"}} {
			mode := p.modeDetails(keys...)
			rating, games := mode.Rating, mode.Games
			m.Modes[i] = teamMode{[]string{"1v1", "2v2", "3v3", "4v4"}[i], mode}
			m.RankedGames += games
			if rating > 0 && games > 0 {
				weight := []float64{.20, .15, .50, .15}[i] * math.Sqrt(float64(games))
				weighted += weight * float64(rating)
				weights += weight
			}
		}
		m.Rating = 1000
		if weights > 0 {
			m.Rating = int(math.Round(weighted / weights))
		}
		members = append(members, m)
		total += m.Rating
		if low == 0 || m.Rating < low {
			low = m.Rating
		}
		if m.Rating > high {
			high = m.Rating
		}
	}
	if len(members) == 0 {
		return nil, 0, 0, errors.New("enter at least one player ID")
	}
	return members, int(math.Round(float64(total) / float64(len(members)))), high - low, nil
}

func searchWorld(ctx context.Context, query string) ([]worldProfile, error) {
	query = strings.TrimSpace(query)
	if len(query) < 2 || len(query) > 80 {
		return nil, errors.New("enter a player name between 2 and 80 bytes")
	}
	var resp struct {
		Players []worldProfile `json:"players"`
	}
	err := worldGet(ctx, "/players/search?query="+url.QueryEscape(query), &resp)
	return resp.Players[:min(10, len(resp.Players))], err
}

type pointChange struct {
	Poll, Bettor, Outcome string
	Payout, Choice        int
	P1, P2                float64
}

func settlePredictions(tx *sql.Tx, match string, secondWon, reverse bool) error {
	rows, err := tx.Query(`SELECT p.poll_id,p.bettor_id,p.outcome,p.payout,p.choice,m.probability1,m.probability2
		FROM predictions p JOIN prediction_polls m ON m.id=p.poll_id WHERE m.match_id=?`, match)
	if err != nil {
		return err
	}
	var picks []pointChange
	for rows.Next() {
		var c pointChange
		if err := rows.Scan(&c.Poll, &c.Bettor, &c.Outcome, &c.Payout, &c.Choice, &c.P1, &c.P2); err != nil {
			rows.Close()
			return err
		}
		picks = append(picks, c)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, p := range picks {
		delta, payout, outcome := 0, 0, "pending"
		if reverse {
			switch p.Outcome {
			case "won":
				delta = 50 - p.Payout
			case "lost":
				delta = 50
			default:
				continue
			}
		} else {
			if p.Outcome != "pending" {
				continue
			}
			delta, outcome = -50, "lost"
			if (p.Choice == 1) == secondWon {
				prob := p.P1
				if secondWon {
					prob = p.P2
				}
				if prob <= 0 || prob > 1 {
					prob = .5
				}
				payout = int(math.Round(50 / prob))
				delta, outcome = payout-50, "won"
			}
		}
		now := time.Now().UTC().Format(time.RFC3339)
		if _, err := tx.Exec("UPDATE bettors SET points=points+?,updated=? WHERE id=?", delta, now, p.Bettor); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE predictions SET outcome=?,payout=? WHERE poll_id=? AND bettor_id=?", outcome, payout, p.Poll, p.Bettor); err != nil {
			return err
		}
	}
	status := "settled"
	if reverse {
		status = "closed"
	}
	_, err = tx.Exec("UPDATE prediction_polls SET status=? WHERE match_id=?", status, match)
	return err
}

type telegramUpdate struct {
	ID     int64 `json:"update_id"`
	Answer *struct {
		Poll    string `json:"poll_id"`
		Options []int  `json:"option_ids"`
		User    struct {
			ID       int64  `json:"id"`
			Name     string `json:"first_name"`
			Username string `json:"username"`
		} `json:"user"`
	} `json:"poll_answer"`
}

func (a *app) telegram(w http.ResponseWriter, r *http.Request) {
	secret := os.Getenv("AOE4_TELEGRAM_WEBHOOK_SECRET")
	if secret == "" || subtle.ConstantTimeCompare([]byte(secret), []byte(r.Header.Get("X-Telegram-Bot-Api-Secret-Token"))) != 1 {
		http.NotFound(w, r)
		return
	}
	var update telegramUpdate
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&update); err != nil || update.ID <= 0 {
		http.Error(w, "Invalid update", http.StatusBadRequest)
		return
	}
	if err := saveTelegram(a.db, update); err != nil {
		http.Error(w, "Could not save update", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func saveTelegram(db *sql.DB, u telegramUpdate) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec("INSERT OR IGNORE INTO telegram_updates(id,received) VALUES(?,?)", u.ID, time.Now().Unix())
	if err != nil {
		return err
	}
	count, _ := result.RowsAffected()
	if count == 0 || u.Answer == nil || u.Answer.User.ID <= 0 {
		return tx.Commit()
	}
	answer := u.Answer
	var status string
	if err := tx.QueryRow("SELECT status FROM prediction_polls WHERE id=?", answer.Poll).Scan(&status); errors.Is(err, sql.ErrNoRows) {
		return tx.Commit()
	} else if err != nil {
		return err
	}
	if status != "open" && status != "active" {
		return tx.Commit()
	}
	user := strconv.FormatInt(answer.User.ID, 10)
	if len(answer.Options) == 0 {
		_, err = tx.Exec("DELETE FROM predictions WHERE poll_id=? AND bettor_id=? AND outcome='pending'", answer.Poll, user)
	} else if len(answer.Options) == 1 && (answer.Options[0] == 0 || answer.Options[0] == 1) {
		now := time.Now().UTC().Format(time.RFC3339)
		if _, err := tx.Exec(`INSERT INTO bettors VALUES(?,?,?,1000,?)
			ON CONFLICT(id) DO UPDATE SET name=excluded.name,handle=excluded.handle`, user, answer.User.Name, answer.User.Username, now); err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO predictions(poll_id,bettor_id,choice,outcome,created) VALUES(?,?,?,'pending',?)
			ON CONFLICT(poll_id,bettor_id) DO UPDATE SET choice=excluded.choice WHERE predictions.outcome='pending'`, answer.Poll, user, answer.Options[0], now)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

type civOption struct {
	Name, Tier, Flag string
	Cost             int
}

func readCivCart(values url.Values, civs []civOption) (map[string]int, int, int, error) {
	picks := make(map[string]int)
	cost, count := 0, 0
	known := make(map[string]civOption, len(civs))
	for _, c := range civs {
		if c.Cost > 0 {
			known["civ["+c.Name+"]"] = c
		}
	}
	for key, inputs := range values {
		if !strings.HasPrefix(key, "civ[") {
			continue
		}
		c, priced := known[key]
		if len(inputs) != 1 || !priced {
			return nil, 0, 0, errors.New("a civilization is unavailable or listed twice")
		}
		if inputs[0] == "" {
			continue
		}
		qty, err := strconv.Atoi(inputs[0])
		if err != nil || qty < 0 || qty > 10 {
			return nil, 0, 0, errors.New("civilization quantities must be between 0 and 10")
		}
		if qty > 0 {
			picks[c.Name] = qty
			count += qty
			cost += ((1 << qty) - 1) * c.Cost
		}
	}
	return picks, cost, count, nil
}

func formatPicks(raw string) string {
	var counts map[string]int
	if json.Unmarshal([]byte(raw), &counts) != nil {
		return raw
	}
	var names []string
	for name, qty := range counts {
		names = append(names, fmt.Sprintf("%s ×%d", name, qty))
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}
