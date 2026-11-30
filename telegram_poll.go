package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

type telegramConfig struct {
	token, chatID string
	relay         telegramRelay
}

var telegramToken = regexp.MustCompile(`^[0-9]{5,20}:[A-Za-z0-9_-]{20,128}$`)

func botConfig() (telegramConfig, error) {
	settings := telegramConfig{token: os.Getenv("AOE4_TELEGRAM_BOT_TOKEN"), chatID: os.Getenv("AOE4_TELEGRAM_CHAT_ID")}
	relay, err := configuredRelay()
	if err != nil {
		return settings, err
	}
	if relay.endpoint != "" {
		settings.relay = relay
		if os.Getenv("AOE4_TELEGRAM_WEBHOOK_SECRET") == "" {
			return settings, errors.New("Telegram publishing is awaiting Go webhook configuration")
		}
		return settings, nil
	}
	if !telegramToken.MatchString(settings.token) || len(settings.chatID) > 80 || settings.chatID == "" ||
		os.Getenv("AOE4_TELEGRAM_WEBHOOK_SECRET") == "" {
		return settings, errors.New("Telegram publishing is awaiting bot and webhook configuration")
	}
	return settings, nil
}

type botPoll struct {
	Question  string          `json:"question"`
	Options   []botPollOption `json:"options"`
	Anonymous bool            `json:"is_anonymous"`
	ChatID    string          `json:"chat_id"`
}

type botPollOption struct {
	Text string `json:"text"`
}

type telegramResponse struct {
	OK     bool `json:"ok"`
	Result struct {
		Poll struct {
			ID string `json:"id"`
		} `json:"poll"`
	} `json:"result"`
}

func sendPredictionPoll(ctx context.Context, client *http.Client, endpoint string, body botPoll) (string, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return "", errors.New("could not prepare Telegram request")
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return "", errors.New("Telegram could not be reached. Check the channel before sending again.")
	}
	defer response.Body.Close()
	var result telegramResponse
	if err := json.NewDecoder(io.LimitReader(response.Body, 32<<10)).Decode(&result); err != nil {
		return "", errors.New("Telegram returned an unreadable response. Verify the channel before sending again.")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 || !result.OK || result.Result.Poll.ID == "" {
		return "", fmt.Errorf("Telegram did not confirm the poll (HTTP %d)", response.StatusCode)
	}
	return result.Result.Poll.ID, nil
}

type predictionPublisher func(context.Context, botPoll) (string, error)

func publishPrediction(ctx context.Context, db *sql.DB, who account, matchID, chat string, send predictionPublisher) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var m matchState
	if err := m.scan(tx.QueryRow(matchQuery+" WHERE m.id=?", matchID)); err != nil {
		return err
	}
	if !m.mutable() || (m.Status != "pending" && m.Status != "active" && m.Status != "in_progress") {
		return errors.New("a prediction requires two players and an open match")
	}
	var existing bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM prediction_polls WHERE match_id=?)", m.ID).Scan(&existing); err != nil {
		return err
	}
	if existing {
		return errors.New("this match already has a prediction poll")
	}
	var rating1, rating2 int
	if err := tx.QueryRow("SELECT elo FROM players WHERE id=?", m.First).Scan(&rating1); err != nil {
		return err
	}
	if err := tx.QueryRow("SELECT elo FROM players WHERE id=?", m.Second).Scan(&rating2); err != nil {
		return err
	}
	// Reserve delivery before calling Telegram. An uncertain response should
	// not cause a second send on retry.
	reservation := "telegram_poll_pending:" + m.ID
	if _, err := tx.Exec("INSERT INTO settings(key,value) VALUES(?,?)", reservation, time.Now().UTC().Format(time.RFC3339)); err != nil {
		if strings.Contains(err.Error(), "constraint failed") {
			return errors.New("a previous send is pending review for this match")
		}
		return err
	}
	if err := audit(tx, who.Name, "telegram_poll_requested", m.ID, ""); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	question := "Who will win " + m.Player1 + " vs " + m.Player2 + "?"
	question = truncateRunes(question, 300)
	poll, err := send(ctx, botPoll{Question: question, Options: []botPollOption{{truncateRunes(m.Player1, 100)}, {truncateRunes(m.Player2, 100)}}, ChatID: chat})
	if err != nil {
		_, _ = db.Exec("INSERT INTO audit(actor,action,target,detail) VALUES(?,'telegram_poll_review',?,?)", who.Name, m.ID, err.Error())
		return err
	}
	tx, err = db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	expect := 1 / (1 + math.Pow(10, float64(rating2-rating1)/400))
	voting := "closed"
	if err := tx.QueryRow(`SELECT CASE WHEN t.status='active' AND m.status IN ('pending','active','in_progress') THEN 'open' ELSE 'closed' END
		FROM matches m JOIN tournaments t ON m.tournament_id=t.id WHERE m.id=?`, m.ID).Scan(&voting); err != nil {
		return err
	}
	if _, err := tx.Exec("INSERT INTO prediction_polls VALUES(?,?,?,?,?,?,?)", poll, m.ID, m.Player1, m.Player2, expect, 1-expect, voting); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM settings WHERE key=?", reservation); err != nil {
		return err
	}
	if err := audit(tx, who.Name, "telegram_poll_published", m.ID, ""); err != nil {
		return err
	}
	return tx.Commit()
}

func truncateRunes(value string, limit int) string {
	chars := []rune(value)
	return string(chars[:min(len(chars), limit)])
}

func (a *app) adminTelegramPoll(w http.ResponseWriter, r *http.Request, who account) {
	config, err := botConfig()
	if err == nil {
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		send := config.relay.sendPoll
		if config.relay.endpoint == "" {
			client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			endpoint := "https://api.telegram.org/bot" + config.token + "/sendPoll"
			send = func(ctx context.Context, body botPoll) (string, error) {
				return sendPredictionPoll(ctx, client, endpoint, body)
			}
		}
		err = publishPrediction(ctx, a.db, who, r.PathValue("id"), config.chatID, send)
	}
	message := "The Telegram prediction poll was published."
	if err != nil {
		message = businessError(err)
	}
	redirect(w, r, a.adminPrefix()+"/matches", message)
}
