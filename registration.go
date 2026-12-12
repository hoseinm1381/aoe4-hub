package main

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type signupTarget struct {
	event
	Window string
}

func (s signupTarget) key() string {
	if s.ID != "" {
		return "event:" + s.ID
	}
	if s.Window != "" {
		return "window:" + s.Window
	}
	return ""
}

type signupFields struct {
	Name, World, Telegram string
}

func currentSignup(q interface{ QueryRow(string, ...any) *sql.Row }) (signupTarget, error) {
	var t signupTarget
	err := q.QueryRow(`SELECT t.id,t.name,'' FROM tournaments t JOIN settings s ON s.key='registration_event' AND s.value=t.id
		WHERE t.status IN ('registration','active')
		UNION ALL SELECT '',COALESCE(NULLIF((SELECT value FROM settings WHERE key='registration_window_name'),''),'Upcoming tournament'),value
		FROM settings WHERE key='registration_window' AND value<>''
		ORDER BY 1 DESC LIMIT 1`).Scan(&t.ID, &t.Name, &t.Window)
	return t, err
}

func (a *app) openRegistration() (bool, event) {
	t, err := currentSignup(a.db)
	return err == nil, t.event
}

func requireClosedSignup(tx *sql.Tx, sameWindow string) error {
	current, err := currentSignup(tx)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && sameWindow != "" && current.Window == sameWindow) {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.New("registration is already open for another roster")
}

func setGeneralWindow(tx *sql.Tx, id, name string, resetName bool) error {
	if id == "" || len(name) > 160 {
		return errors.New("enter a valid registration title")
	}
	if _, err := tx.Exec(`INSERT INTO settings VALUES('registration_window',?),('last_registration_window',?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, id, id); err != nil {
		return err
	}
	if name != "" || resetName {
		_, err := tx.Exec(`INSERT INTO settings VALUES('registration_window_name',?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value`, name)
		return err
	}
	return nil
}

func reopenLegacyRegistration(db *sql.DB, who account) (int, error) {
	const window = "legacy-registration"
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if err := requireClosedSignup(tx, window); err != nil {
		return 0, err
	}
	// The workbook's Registration sheet was a global roster without tournament IDs.
	// Copy its last entry for each linked player so the imported rows stay intact.
	result, err := tx.Exec(`INSERT INTO registrations(player_id,player_name,world_id,telegram,kind,created,decision,signup_window)
		SELECT p.id,p.name,COALESCE(p.world_id,''),r.telegram,r.kind,r.created,'approved',?
		FROM registrations r JOIN players p ON p.id=r.player_id
		WHERE r.id IN (SELECT max(id) FROM registrations WHERE decision='imported' AND player_id IS NOT NULL GROUP BY player_id)
		AND lower(p.status) NOT IN ('inactive','zzz','banned')
		AND NOT EXISTS (SELECT 1 FROM registrations x WHERE x.signup_window=? AND x.player_id=p.id)`, window, window)
	if err != nil {
		return 0, err
	}
	var count int
	if err := tx.QueryRow("SELECT count(*) FROM registrations WHERE signup_window=? AND decision='approved'", window).Scan(&count); err != nil {
		return 0, err
	}
	if count == 0 {
		return 0, errors.New("no linked legacy registrants were found")
	}
	var previous string
	_ = tx.QueryRow("SELECT value FROM settings WHERE key='last_registration_window'").Scan(&previous)
	if err := setGeneralWindow(tx, window, "", previous != window); err != nil {
		return 0, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if n != 0 || previous != window {
		if err := audit(tx, who.Name, "reopen_legacy_registration", window, "Preserved legacy registrations"); err != nil {
			return 0, err
		}
	}
	return count, tx.Commit()
}

func generalRosterCandidates(db *sql.DB) (map[int64]bool, error) {
	rows, err := db.Query(`SELECT DISTINCT p.id FROM registrations r JOIN players p ON p.id=r.player_id
		WHERE r.signup_window=(SELECT value FROM settings WHERE key='last_registration_window')
		AND r.decision='approved' AND lower(p.status)<>'banned'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make(map[int64]bool)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids[id] = true
	}
	return ids, rows.Err()
}

func (a *app) registerPage(w http.ResponseWriter, r *http.Request) {
	a.registrationPage(w, r, false)
}

func (a *app) register(w http.ResponseWriter, r *http.Request) {
	a.registrationPage(w, r, true)
}

func (a *app) registrationPage(w http.ResponseWriter, r *http.Request, submit bool) {
	p := a.base(r, "Tournament registration", "register", false)
	if p.Account.MustChange {
		http.Redirect(w, r, "/password", http.StatusSeeOther)
		return
	}
	target, err := currentSignup(a.db)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, false, err)
		return
	}
	p.RegistrationOpen, p.Event, p.SignupScope = target.key() != "", target.event, target.key()
	if p.RegistrationOpen {
		p.SignupRoster, err = signupRoster(a.db, target)
		if err != nil {
			a.fail(w, r, false, err)
			return
		}
	}
	respond := func(status int, problem string) {
		p.Problem = problem
		a.render(w, p, status)
	}
	var stored signupFields
	if p.Account.Player != 0 && p.RegistrationOpen {
		err := a.db.QueryRow(`SELECT decision FROM registrations
			WHERE player_id=? AND tournament_id IS ? AND signup_window=? AND decision IN ('approved','pending')
			ORDER BY decision LIMIT 1`, p.Account.Player, blank(target.ID), target.Window).Scan(&p.SignupStatus)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			a.fail(w, r, false, err)
			return
		}
		if p.SignupStatus != "" {
			status := http.StatusOK
			if submit {
				status = http.StatusConflict
			}
			respond(status, "")
			return
		}
		err = a.db.QueryRow(`SELECT name,world_digits(COALESCE(world_id,'')),telegram_handle FROM players WHERE id=?`, p.Account.Player).
			Scan(&stored.Name, &stored.World, &stored.Telegram)
		if err != nil {
			a.fail(w, r, false, err)
			return
		}
		p.Signup = stored
		p.SignupFixedWorld, p.SignupFixedTelegram = stored.World != "", stored.Telegram != ""
	}
	if !submit {
		respond(http.StatusOK, "")
		return
	}
	if !p.RegistrationOpen {
		respond(http.StatusConflict, "Registration is closed.")
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}
	if r.Form.Get("signup_scope") != target.key() {
		respond(http.StatusConflict, "Registration changed. Please review this form and submit again.")
		return
	}
	p.Signup = signupFields{
		Name: strings.TrimSpace(r.Form.Get("name")), World: strings.TrimSpace(r.Form.Get("world")),
		Telegram: strings.TrimSpace(r.Form.Get("telegram")),
	}
	if stored.Name != "" {
		p.Signup.Name = stored.Name
		if stored.World != "" {
			p.Signup.World = stored.World
		}
		if stored.Telegram != "" {
			p.Signup.Telegram = stored.Telegram
		}
	}
	world := signupWorldID(p.Signup.World)
	if len(p.Signup.Name) < 2 || len(p.Signup.Name) > 80 || nameKey(p.Signup.Name) == "" || (p.Signup.World != "" && world == "") {
		respond(http.StatusBadRequest, "Enter your player name. If you include an AoE4 World profile, use its ID or link.")
		return
	}
	telegram, ok := signupTelegram(p.Signup.Telegram)
	if !ok && p.SignupFixedTelegram {
		telegram, ok = stored.Telegram, true
	}
	if !ok || telegram == "" {
		respond(http.StatusBadRequest, "Enter a Telegram username or a t.me profile link.")
		return
	}
	if !a.loginAllowed("signup:" + a.clientAddress(r)) {
		respond(http.StatusTooManyRequests, "Too many registration submissions. Try again in ten minutes.")
		return
	}
	password := r.Form.Get("new_password")
	if p.Account.Player == 0 && (len(password) < 12 || len(password) > 256 || password != r.Form.Get("confirm_password")) {
		respond(http.StatusBadRequest, "Choose a password of at least 12 characters and enter it twice.")
		return
	}
	if err := submitSignup(a.db, target, p.Account.Player, p.Signup.Name, world, telegram, password); err != nil {
		if errors.Is(err, errSignupConflict) {
			respond(http.StatusConflict, strings.TrimPrefix(err.Error(), errSignupConflict.Error()+": "))
			return
		}
		a.fail(w, r, false, err)
		return
	}
	redirect(w, r, "/register", "Registration submitted for review. New player accounts can sign in once an admin approves them.")
}

func signupRoster(db *sql.DB, target signupTarget) ([]string, error) {
	rows, err := db.Query(`SELECT player_name FROM registrations
		WHERE tournament_id IS ? AND signup_window=? AND decision='approved' ORDER BY id LIMIT 200`, blank(target.ID), target.Window)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

var errSignupConflict = errors.New("registration conflict")

type signupConflict string

func (e signupConflict) Error() string { return errSignupConflict.Error() + ": " + string(e) }
func (e signupConflict) Unwrap() error { return errSignupConflict }

func submitSignup(db *sql.DB, target signupTarget, player int64, name, world, telegram, password string) error {
	// Do the expensive password work before taking the SQLite write lock.
	var hash string
	if player == 0 {
		hash = saltedPassword(password, newToken(18))
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	active, err := currentSignup(tx)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && active.key() != target.key()) {
		return signupConflict("Registration changed. Please reload and submit again.")
	}
	if err != nil {
		return err
	}
	var taken bool
	err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM players
		WHERE id<>? AND ((?<>'' AND world_digits(world_id)=?) OR name_key=? OR (?<>'' AND lower(replace(replace(replace(trim(telegram_handle),
			'https://t.me/',''),'http://t.me/',''),'@',''))=lower(?))))`,
		player, world, world, nameKey(name), telegram, strings.TrimPrefix(telegram, "@")).Scan(&taken)
	if err != nil {
		return err
	}
	if taken {
		return signupConflict("These details match an existing player. Sign in with your player name and password or legacy PIN, or contact an admin.")
	}
	if player == 0 {
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM accounts WHERE username=?)", name).Scan(&taken); err != nil {
			return err
		}
		if taken {
			return signupConflict("That sign-in name is in use. Choose a different player name or contact an admin.")
		}
	}
	var playerID any
	kind := "New Account"
	if player != 0 {
		playerID, kind = player, "Returning"
	}
	rows, err := tx.Query(`SELECT player_name,world_digits(world_id),telegram,COALESCE(player_id,0) FROM registrations
		WHERE tournament_id IS ? AND signup_window=? AND decision<>'rejected'`, blank(target.ID), target.Window)
	if err != nil {
		return err
	}
	for rows.Next() {
		var registeredName, registeredWorld, registeredTelegram string
		var registeredPlayer int64
		if err := rows.Scan(&registeredName, &registeredWorld, &registeredTelegram, &registeredPlayer); err != nil {
			rows.Close()
			return err
		}
		if (player != 0 && player == registeredPlayer) || (world != "" && world == registeredWorld) ||
			nameKey(name) == nameKey(registeredName) || strings.EqualFold(telegram, registeredTelegram) {
			taken = true
			break
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if taken {
		return signupConflict("A registration already exists for this player.")
	}
	_, err = tx.Exec(`INSERT INTO registrations(player_id,player_name,world_id,telegram,kind,created,decision,tournament_id,signup_window,initial_hash)
		VALUES(?,?,?,?,?,?,'pending',?,?,?)`, playerID, name, world, telegram, kind, time.Now().UTC().Format(time.RFC3339), blank(target.ID), target.Window, hash)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func signupWorldID(raw string) string {
	raw = strings.TrimSpace(raw)
	if u, err := url.Parse(raw); err == nil && (u.Scheme == "https" || u.Scheme == "http") &&
		(strings.EqualFold(u.Host, "aoe4world.com") || strings.EqualFold(u.Host, "www.aoe4world.com")) && u.User == nil {
		profile, ok := strings.CutPrefix(strings.TrimSuffix(u.Path, "/"), "/players/")
		if !ok || strings.Contains(profile, "/") {
			return ""
		}
		raw, _, _ = strings.Cut(profile, "-")
	}
	if !validWorldID(raw) {
		return ""
	}
	return raw
}

func signupTelegram(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", true
	}
	if strings.HasPrefix(strings.ToLower(raw), "t.me/") {
		raw = "https://" + raw
	}
	if u, err := url.Parse(raw); err == nil && (u.Scheme == "https" || u.Scheme == "http") &&
		(strings.EqualFold(u.Host, "t.me") || strings.EqualFold(u.Host, "www.t.me")) && u.User == nil {
		raw = strings.Trim(u.Path, "/")
	}
	raw = strings.TrimPrefix(raw, "@")
	if len(raw) < 5 || len(raw) > 32 || strings.IndexFunc(strings.ToLower(raw), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_')
	}) >= 0 {
		return "", false
	}
	return "@" + raw, true
}
