package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"math/rand/v2"
	"slices"
	"time"
)

const draftTurnSeconds = 30

func setDraftClock(tx *sql.Tx, id string) error {
	_, err := tx.Exec("INSERT INTO draft_clocks(room_id,deadline) VALUES(?,?) ON CONFLICT(room_id) DO UPDATE SET deadline=excluded.deadline", id, time.Now().Unix()+draftTurnSeconds)
	return err
}

func (a *app) runDraftClocks(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		rows, err := a.db.QueryContext(ctx, "SELECT room_id FROM draft_clocks WHERE deadline<=? ORDER BY deadline LIMIT 100", time.Now().Unix())
		if err != nil {
			if ctx.Err() == nil {
				log.Print("draft clock: ", err)
			}
			continue
		}
		var ids []string
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				break
			}
			ids = append(ids, id)
		}
		rows.Close()
		for _, id := range ids {
			if ctx.Err() != nil {
				return
			}
			if err := expireDraftTurn(a.db, id); err != nil {
				log.Print("draft clock: ", err)
			}
		}
	}
}

// Re-read the clock and inventory under the same SQLite write lock as manual moves.
func expireDraftTurn(db *sql.DB, id string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var match string
	err = tx.QueryRow("SELECT coalesce(r.match_id,'') FROM draft_clocks c JOIN draft_rooms r ON r.id=c.room_id WHERE c.room_id=? AND c.deadline<=?", id, time.Now().Unix()).Scan(&match)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	room, err := loadDraftRoom(tx, match, id)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM draft_clocks WHERE room_id=?", id); err != nil {
		return err
	}
	if !room.started() || room.complete() {
		return tx.Commit()
	}
	var m matchState
	if match != "" {
		if err = m.scan(tx.QueryRow(matchQuery+" WHERE m.id=?", match)); err != nil {
			return err
		}
		enabled, err := budgetDraftEnabled(tx, m)
		if err != nil {
			return err
		}
		if !enabled || !draftMoveOpen(m) || m.First == 0 || m.Second == 0 {
			return tx.Commit()
		}
	} else if !room.Solo && len(room.Guest) == 0 {
		return tx.Commit()
	}
	players := [2]int64{m.First, m.Second}
	again := false
	if room.Map == "" {
		remaining := slices.DeleteFunc(slices.Clone(budgetMaps), func(n string) bool { return slices.Contains(room.Bans, n) })
		side := budgetMapTurns[len(room.Bans)]
		if err = room.banMap(tx, side, players[side-1], remaining[rand.IntN(len(remaining))], room.revision()); err != nil {
			return err
		}
		again = true
	} else {
		for i, player := range players {
			if room.Civ[i] != "" {
				continue
			}
			legal := budgetCivs
			if match != "" {
				cards, err := lineupCards(tx, m.Event, player)
				if err != nil {
					return err
				}
				legal = nil
				for _, c := range cards {
					if c.Remaining > 0 && budgetCivilization(c.Name) {
						legal = append(legal, c.Name)
					}
				}
			}
			if len(legal) == 0 {
				continue
			}
			pick := legal[rand.IntN(len(legal))]
			if err = room.civilizationMove(tx, m.Event, i+1, player, "pick", pick); err != nil {
				return err
			}
			room.Civ[i] = pick
			if room.Solo && !room.complete() {
				again = true
				break
			}
		}
	}
	if _, err = tx.Exec("UPDATE draft_rooms SET selected_map=?,version=version+1 WHERE id=?", room.Map, id); err != nil {
		return err
	}
	if again {
		if err = setDraftClock(tx, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
