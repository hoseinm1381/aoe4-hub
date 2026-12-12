package main

import (
	"context"
	"database/sql"
	"errors"

	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var privateChatID = regexp.MustCompile(`^[1-9][0-9]{0,15}$`)

func (a *app) online(player int64) bool {
	seen, ok := a.presence.Load(player)
	return ok && time.Since(seen.(time.Time)) < 30*time.Second
}

func (a *app) queueDraftDM(tx *sql.Tx, m matchState, room draftRoom, requester int64, readyInvite bool) error {
	opponent := m.First
	if opponent == requester {
		opponent = m.Second
	}
	if !readyInvite && a.online(opponent) {
		return nil
	}
	_, err := tx.Exec(`INSERT INTO draft_notifications(room_id,recipient,requester,chat,next_attempt,created)
 SELECT ?,p.id,?,p.telegram_chat_id,unixepoch(),unixepoch() FROM players p WHERE p.id=? AND (p.telegram_chat_id<>'' OR (NOT ? AND p.telegram_handle<>'')) AND
 NOT EXISTS(SELECT 1 FROM players other WHERE other.id<>p.id AND p.telegram_chat_id<>'' AND other.telegram_chat_id=p.telegram_chat_id)`, room.ID, requester, opponent, readyInvite)
	return err
}

func (a *app) deliverDraftDM(ctx context.Context, relay telegramRelay) error {
	var room, match, chat, handle string
	var player int64
	var readyInvite bool
	// Reserve before network I/O. An ambiguous timeout must not duplicate a private message.
	err := a.db.QueryRowContext(ctx, `UPDATE draft_notifications SET next_attempt=0 WHERE room_id=(
 SELECT n.room_id FROM draft_notifications n JOIN draft_rooms r ON r.id=n.room_id
 JOIN matches m ON m.id=r.match_id JOIN tournaments t ON t.id=m.tournament_id
 JOIN players p ON p.id=n.recipient AND p.telegram_chat_id=n.chat
 LEFT JOIN settings s ON s.key='draft_reset:'||m.id AND s.value=CAST(n.requester AS TEXT)
 WHERE n.next_attempt BETWEEN 1 AND unixepoch() AND n.created>unixepoch()-86400 AND t.status='active'
 AND m.status IN ('pending','active','in_progress')
 AND (s.key IS NOT NULL OR EXISTS(SELECT 1 FROM draft_wait w WHERE w.room_id=r.id AND w.expires>unixepoch())) ORDER BY n.created LIMIT 1)
 RETURNING room_id,recipient,chat,(SELECT match_id FROM draft_rooms WHERE id=room_id),(SELECT telegram_handle FROM players WHERE id=recipient),
 (SELECT COUNT(*) FROM draft_readiness WHERE draft_readiness.room_id=draft_notifications.room_id)=1`).Scan(&room, &player, &chat, &match, &handle, &readyInvite)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !readyInvite && a.online(player) {
		return nil
	}
	payload := map[string]string{"match": match}
	if privateChatID.MatchString(chat) {
		payload["chat"] = chat
	}
	action := "draftResetDM"
	if readyInvite {
		action = "draftReadyDM"
	} else if username, ok := signupTelegram(handle); ok && username != "" {
		payload["handle"] = strings.TrimPrefix(username, "@")
	}
	if len(payload) == 1 {
		return nil
	}
	reply, err := relay.call(ctx, relayClient, action, payload)
	if err != nil {
		if reply.Code == "invalid_request" || reply.Code == "relay_busy" || reply.Code == "bot_not_configured" || reply.Code == "group_not_configured" {
			_, _ = a.db.ExecContext(ctx, "UPDATE draft_notifications SET next_attempt=unixepoch()+300 WHERE room_id=? AND next_attempt=0", room)
		}
		return err
	}
	return nil
}

func (a *app) runDraftNotifications(ctx context.Context) {
	relay, err := configuredRelay()
	if err != nil || relay.endpoint == "" {
		return
	}
	ticker := time.NewTicker(4 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := a.deliverDraftDM(ctx, relay); err != nil && ctx.Err() == nil {
				log.Printf("draft notification: %v", err)
			}
		}
	}
}

func (a *app) telegramContact(w http.ResponseWriter, r *http.Request) {
	who := a.account(r, false)
	if who.Player == 0 || who.MustChange {
		http.Error(w, "Sign in required", http.StatusForbidden)
		return
	}
	const dest = "/player?view=profile"
	key := "telegram_verify:" + strconv.FormatInt(who.Player, 10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", 400)
		return
	}
	if !a.loginAllowed(key) {
		redirect(w, r, dest, "Try again later.")
		return
	}
	if r.Form.Get("action") == "confirm" {
		tx, err := a.db.Begin()
		if err != nil {
			a.fail(w, r, false, err)
			return
		}
		defer tx.Rollback()
		var chat string
		err = tx.QueryRow(`SELECT json_extract(value,'$.chat') FROM settings WHERE key=? AND json_extract(value,'$.code')=?
  AND json_extract(value,'$.expires')>unixepoch()`, key, r.Form.Get("code")).Scan(&chat)
		if errors.Is(err, sql.ErrNoRows) {
			redirect(w, r, dest, "Invalid or expired code.")
			return
		}
		if err == nil {
			var res sql.Result
			res, err = tx.Exec("UPDATE players SET telegram_chat_id=? WHERE id=? AND NOT EXISTS(SELECT 1 FROM players WHERE telegram_chat_id=? AND id<>?)", chat, who.Player, chat, who.Player)
			if err == nil {
				n, _ := res.RowsAffected()
				if n != 1 {
					redirect(w, r, dest, "This Telegram chat is already linked.")
					return
				}
			}
		}
		if err == nil {
			_, err = tx.Exec("DELETE FROM settings WHERE key=?", key)
		}
		if err == nil {
			err = tx.Commit()
		}
		if err != nil {
			a.fail(w, r, false, err)
			return
		}
		redirect(w, r, dest, "Telegram connected.")
		return
	}
	chat := strings.TrimSpace(r.Form.Get("chat"))
	if !privateChatID.MatchString(chat) {
		redirect(w, r, dest, "Enter your numeric private chat ID.")
		return
	}
	var handle string
	if err := a.db.QueryRow("SELECT telegram_handle FROM players WHERE id=?", who.Player).Scan(&handle); err != nil {
		a.fail(w, r, false, err)
		return
	}
	handle, ok := signupTelegram(handle)
	if !ok || handle == "" {
		redirect(w, r, dest, "Add your Telegram username with the tournament admin first.")
		return
	}
	relay, err := configuredRelay()
	if err != nil || relay.endpoint == "" {
		redirect(w, r, dest, "Telegram connection is unavailable.")
		return
	}
	code := newToken(6)
	_, err = a.db.Exec(`INSERT INTO settings(key,value) VALUES(?,json_object('chat',?,'code',?,'expires',unixepoch()+600))
 ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, chat, code)
	if err != nil {
		a.fail(w, r, false, err)
		return
	}
	_, err = relay.call(r.Context(), relayClient, "verifyPrivateChat", map[string]string{"chat": chat, "handle": strings.TrimPrefix(handle, "@"), "code": code})
	if err != nil {
		_, _ = a.db.Exec("DELETE FROM settings WHERE key=? AND json_extract(value,'$.code')=?", key, code)
		log.Printf("Telegram verification: %v", err)
		redirect(w, r, dest, "Check the chat ID, start the bot and try again.")
		return
	}
	redirect(w, r, dest, "Enter the code sent by the tournament bot.")
}
