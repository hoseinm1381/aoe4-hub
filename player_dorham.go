package main

import (
	"database/sql"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

type dorhamProfile struct {
	ID, Return string
	Prompt     bool
}

var dorhamIdentifier = regexp.MustCompile(`^(?:[a-z0-9_]{3,32}|[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12})$`)

func dorhamProfileKey(player int64) string {
	return "player_dorham:" + strconv.FormatInt(player, 10)
}

func (a *app) loadDorhamProfile(r *http.Request, p *page) error {
	err := a.db.QueryRowContext(r.Context(), "SELECT value FROM settings WHERE key=?", dorhamProfileKey(p.Account.Player)).Scan(&p.Dorham.ID)
	if errors.Is(err, sql.ErrNoRows) {
		p.Dorham.Prompt = true
		return nil
	}
	return err
}

func (a *app) saveDorhamProfile(w http.ResponseWriter, r *http.Request) {
	who := a.account(r, false)
	if who.ID == 0 || who.Player == 0 {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if who.MustChange {
		http.Redirect(w, r, "/password", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}
	destination := "/player?view=profile"
	if r.Form.Get("prompt") == "1" {
		destination = "/player"
		if next := allowedDraftReturn(r.Form.Get("next")); next != "" {
			destination = next
		}
	}
	key := dorhamProfileKey(who.Player)
	var err error
	message := "Dorham ID saved."
	switch r.Form.Get("action") {
	case "skip":
		// Record that this player was asked. A stale Skip form must keep any ID saved elsewhere.
		_, err = a.db.ExecContext(r.Context(), "INSERT OR IGNORE INTO settings(key,value) VALUES(?,'')", key)
		message = ""
	case "save", "clear":
		value := ""
		if r.Form.Get("action") == "save" {
			value = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(r.Form.Get("dorham_id")), "@"))
			if !dorhamIdentifier.MatchString(value) {
				redirect(w, r, "/player?view=profile", "Enter your Dorham username or account ID.")
				return
			}
		} else {
			message = "Dorham ID removed."
		}
		_, err = a.db.ExecContext(r.Context(), `INSERT INTO settings(key,value) VALUES(?,?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	default:
		http.Error(w, "Invalid profile action", http.StatusBadRequest)
		return
	}
	if err != nil {
		a.fail(w, r, false, err)
		return
	}
	redirect(w, r, destination, message)
}
