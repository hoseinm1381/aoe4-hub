package main

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"
)

type account struct {
	ID, Player int64
	Name, Role string
	MustChange bool
}

func newToken(bytes int) string {
	entropy := make([]byte, bytes)
	rand.Read(entropy)
	return base64.RawURLEncoding.EncodeToString(entropy)
}

func saltedPassword(secret, salt string) string {
	hash, err := pbkdf2.Key(sha256.New, secret, []byte(salt), 600000, 32)
	if err != nil {
		panic(err)
	}
	return salt + "$" + base64.RawURLEncoding.EncodeToString(hash)
}

func validPassword(hash, secret string) bool {
	salt, _, ok := strings.Cut(hash, "$")
	if !ok {
		salt = "login-verification"
	}
	password := saltedPassword(secret, salt)
	return ok && subtle.ConstantTimeCompare([]byte(hash), []byte(password)) == 1
}

func setAccount(db *sql.DB, username, password, player string, force bool) error {
	username = strings.TrimSpace(username)
	if len(username) < 2 || len(username) > 100 || len(password) < 4 || len(password) > 256 {
		return errors.New("usernames require 2–100 bytes and passwords require 4–256 bytes")
	}
	role := "admin"
	var playerID any
	if player != "" {
		var id int64
		if err := db.QueryRow("SELECT id FROM players WHERE world_id=? OR name_key=?", player, nameKey(player)).Scan(&id); err != nil {
			return err
		}
		role, playerID = "player", id
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`INSERT INTO accounts(username,password_hash,role,player_id,must_change) VALUES(?,?,?,?,?)
		ON CONFLICT(username) DO UPDATE SET password_hash=excluded.password_hash,must_change=excluded.must_change,legacy_pin=0
		WHERE accounts.role=excluded.role AND accounts.player_id IS excluded.player_id`,
		username, saltedPassword(password, newToken(18)), role, playerID, force)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return errors.New("username already belongs to another account")
	}
	if _, err := tx.Exec("DELETE FROM sessions WHERE account_id=(SELECT id FROM accounts WHERE username=?)", username); err != nil {
		return err
	}
	return tx.Commit()
}

func issuePlayerPIN(db *sql.DB, who account, playerID, requestedUsername string) (string, string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(10000))
	if err != nil {
		return "", "", err
	}
	pin := fmt.Sprintf("%04d", n.Int64())
	hash := saltedPassword(pin, newToken(18))
	tx, err := db.Begin()
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback()
	var username string
	err = tx.QueryRow("SELECT username FROM accounts WHERE player_id=? AND role='player'", playerID).Scan(&username)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		var suggested string
		if err := tx.QueryRow("SELECT coalesce(nullif(world_id,''),name) FROM players WHERE id=?", playerID).Scan(&suggested); err != nil {
			return "", "", err
		}
		username = strings.TrimSpace(requestedUsername)
		if username == "" {
			username = suggested
		}
		if len(username) < 2 || len(username) > 100 {
			return "", "", errors.New("Choose a username between 2 and 100 characters.")
		}
		_, err = tx.Exec(`INSERT INTO accounts(username,password_hash,role,player_id,must_change,legacy_pin)
			VALUES(?,?,'player',?,1,1)`, username, hash, playerID)
	case err == nil:
		_, err = tx.Exec(`UPDATE accounts SET password_hash=?,must_change=1,legacy_pin=1 WHERE player_id=? AND role='player'`,
			hash, playerID)
	}
	if err != nil {
		return "", "", err
	}
	if _, err := tx.Exec("DELETE FROM sessions WHERE account_id=(SELECT id FROM accounts WHERE player_id=?)", playerID); err != nil {
		return "", "", err
	}
	if err := audit(tx, who.Name, "player_pin_issued", playerID, ""); err != nil {
		return "", "", err
	}
	if err := tx.Commit(); err != nil {
		return "", "", err
	}
	return username, pin, nil
}

func tokenHash(token string) []byte {
	hash := sha256.Sum256([]byte(token))
	return hash[:]
}

func displayName(name string) string {
	name = strings.TrimSpace(name)
	if len(name) > len("player:") && strings.EqualFold(name[:len("player:")], "player:") {
		if rest := strings.TrimSpace(name[len("player:"):]); rest != "" {
			return rest
		}
	}
	return name
}

func cookieName(admin bool) string {
	if admin {
		return "aoe4_admin"
	}
	return "aoe4_player"
}

func (a *app) account(r *http.Request, admin bool) account {
	cookie, err := r.Cookie(cookieName(admin))
	if err != nil {
		return account{}
	}
	var person account
	err = a.db.QueryRowContext(r.Context(), `SELECT a.id,a.username,a.role,COALESCE(a.player_id,0),a.must_change
		FROM accounts a JOIN sessions s ON a.id=s.account_id WHERE s.token_hash=? AND s.expires_at>?`,
		tokenHash(cookie.Value), time.Now().Unix()).Scan(&person.ID, &person.Name, &person.Role, &person.Player, &person.MustChange)
	if err != nil || (person.Role == "admin") != admin {
		return account{}
	}
	return person
}

func (a *app) session(w http.ResponseWriter, accountID int64, admin bool) error {
	token := newToken(32)
	expires := time.Now().Add(12 * time.Hour)
	if _, err := a.db.Exec("INSERT INTO sessions(token_hash,account_id,expires_at) VALUES(?,?,?)", tokenHash(token), accountID, expires.Unix()); err != nil {
		return err
	}
	_, _ = a.db.Exec("DELETE FROM sessions WHERE expires_at<?", time.Now().Unix())
	http.SetCookie(w, &http.Cookie{Name: cookieName(admin), Value: token, Path: "/", Expires: expires,
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: a.adminHost != ""})
	return nil
}

func (a *app) loginAllowed(key string) bool {
	now := time.Now().Unix()
	var attempts int
	err := a.db.QueryRow(`INSERT INTO login_limits(lookup,attempts,expires_at) VALUES(?,1,?)
		ON CONFLICT(lookup) DO UPDATE SET attempts=CASE WHEN expires_at<=? THEN 1 ELSE min(attempts+1,100) END,
		expires_at=CASE WHEN expires_at<=? THEN excluded.expires_at ELSE expires_at END RETURNING attempts`,
		key, now+600, now, now).Scan(&attempts)
	if err == nil {
		_, _ = a.db.Exec("DELETE FROM login_limits WHERE expires_at<?", now)
	}
	return err == nil && attempts <= 8
}
