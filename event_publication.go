package main

import (
	"database/sql"
	"errors"
	"net/url"
	"strings"
)

type hubNews struct {
	Status, Title, Detail, Action, URL, StoryURL string
	Winner, RunnerUp                             string
	Registration                                 bool
}

func (e event) BracketVisible() bool {
	return e.FixturesPublished || e.Status == "active" || e.finished()
}

func (e event) finished() bool {
	return e.Status == "archived" || e.Status == "completed"
}

func homeNews(events []event, signup signupTarget, closedSignup string) []hubNews {
	var news []hubNews
	if signup.key() != "" {
		news = append(news, hubNews{Status: "Registration open", Title: signup.Name,
			Detail: "Join the tournament roster.", Action: "Register for the next event",
			URL: "/register", StoryURL: "/register", Registration: true})
	}
	var finished event
	for _, e := range events {
		if e.finished() {
			// Prefer a featured final result or the most recently finished event.
			if finished.ID == "" || !finished.Featured && (e.Featured || e.Ends > finished.Ends) {
				finished = e
			}
			continue
		}
		if e.ID == signup.ID {
			continue
		}
		link := "/tournament/" + url.PathEscape(e.ID)
		n := hubNews{Title: e.Name, StoryURL: link}
		switch {
		case e.BracketVisible() && e.Matches > 0:
			n.Status, n.Detail, n.Action, n.URL = "Bracket published", "Fixtures and standings are available.", "View bracket", link
			if e.Status == "active" {
				n.Status = "Active tournament"
			}
		case e.GroupURL != "":
			n.Status, n.Detail, n.Action, n.URL = "Event update", "Follow the event in its group.", "Open event group", e.GroupURL
			if e.Status == "active" {
				n.Status = "Active tournament"
			}
		case e.Kind == "custom" && e.Status == "active":
			n.Status, n.Action, n.URL = "Active tournament", "View tournament", link
		case e.Kind == "custom":
			n.Status, n.Action, n.URL = "Registration closed", "View tournament", link
		default:
			n.Status, n.Detail, n.Action, n.URL = "Registration closed", "Waiting for the draw.", "View tournament", link
		}
		news = append(news, n)
	}
	if len(news) == 0 && closedSignup != "" {
		news = append(news, hubNews{Status: "Registration closed", Title: closedSignup, Detail: "Waiting for the draw.",
			Action: "View tournaments", URL: "/tournaments", StoryURL: "/tournaments"})
	}
	if finished.ID != "" {
		news = append(news, hubNews{Status: "Tournament completed", Title: finished.Name,
			Action: "View tournament history", URL: "/tournaments", StoryURL: "/tournament/" + url.PathEscape(finished.ID),
			Winner: finished.Winner, RunnerUp: finished.RunnerUp})
	}
	if len(news) == 0 {
		news = append(news, hubNews{Status: "Between tournaments", Title: "Tournament archive",
			Detail: "Browse brackets and results.", Action: "View tournament history", URL: "/tournaments", StoryURL: "/tournaments"})
	}
	return news
}

func eventGroupURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 400 || u.Scheme != "https" || u.User != nil || u.Host == "" ||
		u.Port() != "" || strings.ContainsAny(raw, "\r\n\t") || strings.Trim(u.Path, "/") == "" {
		return "", errors.New("Enter a valid HTTPS event group link.")
	}
	switch strings.ToLower(u.Host) {
	case "t.me", "telegram.me", "discord.gg":
	case "discord.com":
		if !strings.HasPrefix(u.Path, "/invite/") || len(u.Path) <= len("/invite/") {
			return "", errors.New("Enter a Telegram or Discord invite link.")
		}
	default:
		return "", errors.New("Enter a Telegram or Discord invite link.")
	}
	return u.String(), nil
}

func setEventSetting(tx *sql.Tx, key, value string) error {
	if value == "" {
		_, err := tx.Exec("DELETE FROM settings WHERE key=?", key)
		return err
	}
	_, err := tx.Exec(`INSERT INTO settings(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

func featureEvent(tx *sql.Tx, id string) error {
	if err := setEventSetting(tx, "closed_registration_name", ""); err != nil {
		return err
	}
	return setEventSetting(tx, "featured_tournament", id)
}

func saveEventGroup(db *sql.DB, who account, id, raw string) error {
	link, err := eventGroupURL(raw)
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var existing string
	if err := tx.QueryRow("SELECT id FROM tournaments WHERE id=?", id).Scan(&existing); err != nil {
		return err
	}
	if err := setEventSetting(tx, "event_group:"+existing, link); err != nil {
		return err
	}
	if err := audit(tx, who.Name, "save_group", existing, ""); err != nil {
		return err
	}
	return tx.Commit()
}

func finishGroupEvent(db *sql.DB, who account, id, winner, runnerUp string) error {
	winner, runnerUp = strings.TrimSpace(winner), strings.TrimSpace(runnerUp)
	if len(winner) > 160 || len(runnerUp) > 160 || (runnerUp != "" && (winner == "" || nameKey(winner) == nameKey(runnerUp))) {
		return errors.New("Enter the champion and an optional, different runner-up.")
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	update, err := tx.Exec(`UPDATE tournaments SET status='archived',ends=date('now'),winner=?,runner_up=?
		WHERE id=? AND status='active' AND NOT EXISTS(SELECT 1 FROM matches WHERE tournament_id=?)
		AND (kind='custom' OR (?<>'' AND EXISTS(SELECT 1 FROM settings WHERE key='event_group:'||? AND value<>'')))`, winner, runnerUp, id, id, winner, id)
	if err != nil {
		return err
	}
	n, err := update.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("Only an active group event without fixtures can use manual placements.")
	}
	if _, err := tx.Exec("UPDATE players SET tournaments_won=tournaments_won+1 WHERE name_key=?", nameKey(winner)); err != nil {
		return err
	}
	if err := audit(tx, who.Name, "finish_group_event", id, ""); err != nil {
		return err
	}
	return tx.Commit()
}
