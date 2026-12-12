package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

type worldGamePlayer struct {
	ID           int64  `json:"profile_id"`
	Result       string `json:"result"`
	Civilization string `json:"civilization"`
}

type worldGame struct {
	Kind        string `json:"kind"`
	Leaderboard string `json:"leaderboard"`
	Teams       [][]struct {
		Player worldGamePlayer `json:"player"`
	} `json:"teams"`
}

type civCount struct{ Games, Wins int }

func balancedCivs(games []worldGame, worldID int64) map[string]civCount {
	solo, team := make([]worldGamePlayer, 0, 100), make([]worldGamePlayer, 0, 100)
	for _, game := range games {
		kind := strings.ToLower(game.Kind)
		if kind == "" {
			kind = strings.ToLower(game.Leaderboard)
		}
		if !strings.HasPrefix(kind, "rm_") && !strings.HasPrefix(kind, "qm_") {
			continue
		}
		for _, group := range game.Teams {
			for _, member := range group {
				p := member.Player
				if p.ID != worldID || p.Civilization == "" || p.Result == "" {
					continue
				}
				if strings.Contains(kind, "1v1") || strings.Contains(kind, "solo") {
					solo = append(solo, p)
				} else {
					team = append(team, p)
				}
			}
		}
	}
	nSolo, nTeam := min(50, len(solo)), min(50, len(team))
	nSolo += min(100-nSolo-nTeam, len(solo)-nSolo)
	nTeam += min(100-nSolo-nTeam, len(team)-nTeam)
	counts := make(map[string]civCount)
	for _, series := range [][]worldGamePlayer{solo[:nSolo], team[:nTeam]} {
		for _, p := range series {
			name := civName(p.Civilization)
			stats := counts[name]
			stats.Games++
			if p.Result == "win" || p.Result == "victory" {
				stats.Wins++
			}
			counts[name] = stats
		}
	}
	return counts
}

func civName(slug string) string {
	known := map[string]string{
		"abbasid_dynasty": "Abbasid Dynasty", "holy_roman_empire": "Holy Roman Empire",
		"jeanne_darc": "Jeanne d'Arc", "jeanne_d_arc": "Jeanne d'Arc",
		"zhu_xis_legacy": "Zhu Xi's Legacy", "zhu_xi_legacy": "Zhu Xi's Legacy",
		"order_of_the_dragon": "Order of the Dragon", "house_of_lancaster": "House of Lancaster",
	}
	key := strings.ReplaceAll(strings.ToLower(slug), "-", "_")
	if s := known[key]; s != "" {
		return s
	}
	words := strings.Fields(strings.NewReplacer("_", " ", "-", " ").Replace(slug))
	for i, word := range words {
		if word != "" && word[0] >= 'a' && word[0] <= 'z' {
			words[i] = strings.ToUpper(word[:1]) + word[1:]
		}
	}
	return strings.Join(words, " ")
}

func syncCivs(db *sql.DB, world string) error {
	if !validWorldID(world) {
		return errors.New("supply one numeric AoE4 World player ID with -player")
	}
	var playerID int64
	if err := db.QueryRow("SELECT id FROM players WHERE world_digits(world_id)=?", world).Scan(&playerID); err != nil {
		return err
	}
	worldID, _ := strconv.ParseInt(world, 10, 64)
	var result struct {
		Games []worldGame `json:"games"`
	}
	if err := worldGet(context.Background(), "/players/"+world+"/games?limit=200", &result); err != nil {
		return err
	}
	counts := balancedCivs(result.Games, worldID)
	if len(counts) == 0 {
		return errors.New("no eligible games were returned; existing statistics are still available")
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("DELETE FROM player_civs WHERE player_id=?", playerID); err != nil {
		return err
	}
	for name, totals := range counts {
		raw := float64(totals.Wins) / float64(totals.Games)
		bayes := (float64(totals.Wins) + 2.5) / (float64(totals.Games) + 5)
		modifier := math.Round(max(-100, min(100, (bayes-.5)*100+float64(min(totals.Games, 20))*75/20)))
		if _, err := tx.Exec("INSERT INTO player_civs VALUES(?,?,?,?,?,?,?)", playerID, name, totals.Games, totals.Wins, raw, bayes, modifier); err != nil {
			return err
		}
	}
	if err := audit(tx, "system", "civ_stats_sync", world, fmt.Sprintf("%d civilizations refreshed", len(counts))); err != nil {
		return err
	}
	return tx.Commit()
}
