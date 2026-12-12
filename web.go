package main

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

type app struct {
	presence              sync.Map
	db                    *sql.DB
	templates             *template.Template
	publicHost, adminHost string
}

type card struct{ Label, Value, Href string }
type navLink struct {
	Label, Href, Icon string
	Current           bool
}
type table struct {
	Title   string
	Columns []string
	Rows    [][]string
}
type event struct {
	ID, Name, Kind, Status, Starts, Ends, Winner, RunnerUp, Notes string
	Lang, GroupURL                                                string
	Matches                                                       int
	Featured, FixturesPublished, SignupOpen                       bool
	BudgetDraft                                                   bool
	RosterCount, LineupCount                                      int
}
type shownMatch struct {
	matchState
	DisplayStatus, Scores, OpponentContact, ResultRevision, DraftLabel string
	CanReport, CanReview, CanReset, CanEditDetails                     bool
	BudgetDraft, DraftReady, HasFormScore                              bool
	ResultMax                                                          int
	ResultForm                                                         resultReport
	Reports                                                            []shownReport
	ResultMaps                                                         []string
	FinishedActive                                                     bool
	CanEditFixture                                                     bool
	BudgetCivs                                                         [2][]draftCard
}
type shownReport struct {
	Player, Score string
	resultReport
}
type stageView struct {
	Name, Lang string
	Rows       []shownMatch
}

type page struct {
	Lang, Direction, LocaleURL, LocaleLabel                           string
	TelegramStatus                                                    string
	Title, View, Prefix, PublicURL, AdminURL, Message, Problem, Query string
	Admin, RegistrationOpen, BotReady                                 bool
	Account                                                           account
	Cards                                                             []card
	Events                                                            []event
	Event                                                             event
	Matches                                                           []shownMatch
	Stages                                                            []stageView
	PlayedStages                                                      []stageView
	Standings                                                         []standing
	Tables                                                            []table
	Players                                                           []entry
	Registration                                                      []registrationRow
	RegistrationFilter                                                string
	CanReopenSignup, CanReopenLegacy                                  bool
	Signup                                                            signupFields
	SignupScope                                                       string
	SignupRoster                                                      []string
	SignupStatus                                                      string
	SignupFixedWorld, SignupFixedTelegram                             bool
	Civs                                                              []civOption
	Maps                                                              []string
	Members                                                           []teamMember
	Results                                                           []worldProfile
	Average, Spread                                                   int
	IDs                                                               [3]string
	EventName, EventKind, GroupFormat, PlayoffFormat, GroupSize       string
	FinalFormat                                                       string
	Selected                                                          map[int64]bool
	Preview                                                           []plannedMatch
	PreviewLimit                                                      int
	Password, LoginName                                               string
	Nav                                                               []navLink
	Section, MatchFilter, DraftSeed                                   string
	Draft                                                             map[string]int
	DraftBudgets                                                      []draftBudget
	DraftEligible, DraftPaused                                        bool
	DraftScope                                                        string
	SignupCandidates                                                  map[int64]bool
	StatMatches                                                       int
	CivStatistics, MapStatistics                                      []tournamentStat
	StageFilter                                                       string
	StageNames                                                        []string
	HubView, StatSort, PlayerSort, Predictor                          string
	HomeNews                                                          []hubNews
	PlayerRanks                                                       []rankedPlayer
	PlayerRecord                                                      playerRecord
	Predictors                                                        []predictionParticipant
	PredictionTable                                                   table
	MatchDraft                                                        matchDraftView
	PlayerLineup                                                      pendingLineup
	ArchiveMatches, ActiveMatches, ArchivePage, ArchivePages          int
	ArchivePrevious, ArchiveNext                                      int
	ShowArchive                                                       bool
	DraftReturn, ResultFocus                                          string
	ManagedEvent                                                      tournamentControl
	SelectedMaps                                                      map[string]bool
	MapCatalog                                                        []mapRecord
	RegistrationScope, LineupQuery, MatchEvent                        string
	PrevURL, NextURL, ListQuery                                       string
	MatchCount, MatchPage, MatchPages                                 int
	RoundFilter                                                       string
	Rounds                                                            []int
	LineupHistory                                                     bool
	Dashboard                                                         playerDashboard
	Dorham                                                            dorhamProfile
}

func newApp(db *sql.DB, publicHost, adminHost string) (*app, error) {
	t, err := template.New("views").Funcs(template.FuncMap{
		"label": statusLabel, "picks": formatPicks,
		"metricIcon": metricIcon, "tr": translate,
		"mapImage": mapImage, "civilizationFlag": civilizationFlag, "coinFace": coinFace,
		"dorhamURL": func() string { return dorhamURL },
		"draftCopy": func(lang, label, address, action string) struct{ Lang, Label, URL, Action string } {
			return struct{ Lang, Label, URL, Action string }{lang, label, address, action}
		},
		"joinURL": func(base, suffix string) string { return strings.TrimRight(base, "/") + suffix },
		"matchURL": func(admin bool, prefix, id string) string {
			if !admin {
				prefix = "/player"
			}
			return prefix + "/match/" + url.PathEscape(id)
		},
		"percent":     func(value float64) string { return fmt.Sprintf("%.1f%%", value) },
		"displayName": displayName, "matchDraftPath": matchDraftPath,
	}).ParseFS(assets, "views/*.html")
	if err != nil {
		return nil, err
	}
	return &app{db: db, templates: t, publicHost: publicHost, adminHost: adminHost}, nil
}

func (a *app) base(r *http.Request, title, view string, admin bool) page {
	p := page{Title: title, View: view, Admin: admin, Account: a.account(r, admin), PublicURL: "/", AdminURL: "/admin",
		Message: r.URL.Query().Get("message")}
	if admin && a.adminHost == "" {
		p.Prefix = "/admin"
	}
	p.Lang, p.Direction, p.LocaleLabel = locale(r), "ltr", "فارسی"
	target := "fa"
	if p.Lang == "fa" {
		p.Direction = "rtl"
		p.LocaleLabel, target = "English", "en"
	}
	p.LocaleURL = localeLink(r, p.Prefix, target)
	if a.publicHost != "" {
		p.PublicURL = "https://" + a.publicHost
	}
	if a.adminHost != "" {
		p.AdminURL = "https://" + a.adminHost
	}
	p.Nav = navigation(r.URL.Path, p.Prefix, admin)
	for _, link := range p.Nav {
		if link.Current {
			p.Section = link.Label
			break
		}
	}
	return p
}

func navigation(path, prefix string, admin bool) []navLink {
	items := []navLink{
		{Label: "Tournaments", Href: "/tournaments", Icon: "trophy"},
		{Label: "Player records", Href: "/leaderboard", Icon: "users"},
		{Label: "Predictions", Href: "/predictions", Icon: "list-checks"},
		{Label: "Formats & tools", Href: "/formats", Icon: "settings"},
	}
	if admin {
		items = []navLink{
			{Label: "Overview", Href: "/", Icon: "gamepad-2"}, {Label: "Matches", Href: "/matches", Icon: "swords"},
			{Label: "Tournaments", Href: "/tournaments", Icon: "trophy"},
			{Label: "Players", Href: "/players", Icon: "users"}, {Label: "Catalogs", Href: "/settings", Icon: "settings"},
			{Label: "Audit log", Href: "/audit", Icon: "book-open"},
		}
	}
	for i := range items {
		item := &items[i]
		item.Current = path == item.Href || (!admin && (item.Href == "/tournaments" && (strings.HasPrefix(path, "/tournament/") || path == "/register") ||
			item.Href == "/leaderboard" && strings.HasPrefix(path, "/players/") ||
			item.Href == "/formats" && (path == "/civ-shop" || path == "/team-elo")))
		if !admin && item.Href == "/formats" && (path == "/draft" || strings.HasPrefix(path, "/draft/")) {
			item.Current = true
		}
		item.Href = prefix + item.Href
	}
	return items
}

func (a *app) render(w http.ResponseWriter, p page, status int) {
	if !p.Admin && p.Account.Player > 0 && !p.Account.MustChange {
		a.presence.Store(p.Account.Player, time.Now())
	}
	for i := range p.Events {
		p.Events[i].Lang = p.Lang
	}
	var out bytes.Buffer
	if err := a.templates.ExecuteTemplate(&out, "layout", p); err != nil {
		log.Printf("render %s: %v", p.View, err)
		http.Error(w, "The page could not be rendered", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Language", p.Lang)
	w.Header().Add("Vary", "Cookie")
	if p.Admin || p.Account.ID > 0 || p.View == "login" || p.View == "register" {
		w.Header().Set("Cache-Control", "no-store")
	}
	w.WriteHeader(status)
	_, _ = w.Write(out.Bytes())
}

func (a *app) fail(w http.ResponseWriter, r *http.Request, admin bool, err error) {
	log.Printf("request %s: %v", r.URL.Path, err)
	p := a.base(r, "Something went wrong", "error", admin)
	p.Problem = "The request could not be completed. Please try again."
	a.render(w, p, http.StatusInternalServerError)
}

func (a *app) routes() http.Handler {
	static, _ := fs.Sub(assets, "static")
	public := http.NewServeMux()
	admin := http.NewServeMux()
	for _, mux := range []*http.ServeMux{public, admin} {
		mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
		mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
			if err := a.db.PingContext(r.Context()); err != nil {
				http.Error(w, "Unavailable", 503)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte("ok\n"))
		})
	}
	public.HandleFunc("GET /{$}", a.home)
	public.HandleFunc("GET /tournaments", a.tournaments)
	public.HandleFunc("GET /tournament/{id}", a.tournament)
	public.HandleFunc("GET /leaderboard", a.leaderboard)
	public.HandleFunc("GET /players/{id}", a.publicPlayer)
	public.HandleFunc("GET /formats", a.formats)
	public.HandleFunc("GET /draft", a.practiceDraft)
	public.HandleFunc("POST /draft", a.practiceDraft)
	public.HandleFunc("GET /draft/{id}", a.practiceRoom)
	public.HandleFunc("POST /draft/{id}", a.practiceRoom)
	public.HandleFunc("GET /predictions", a.predictions)
	public.HandleFunc("GET /stats", a.stats)
	public.HandleFunc("GET /register", a.registerPage)
	public.HandleFunc("POST /register", a.register)
	public.HandleFunc("GET /team-elo", a.teamElo)
	public.HandleFunc("GET /civ-shop", a.civShop)
	public.HandleFunc("POST /civ-shop", a.saveCivShop)
	public.HandleFunc("GET /player", a.playerPage)
	public.HandleFunc("GET /player/match/{id}/draft", a.legacyMatchDraft)
	public.HandleFunc("POST /player/match/{id}/draft", a.matchDraft)
	public.HandleFunc("GET /match/{id}/draft", a.matchDraft)
	public.HandleFunc("POST /match/{id}/draft", a.matchDraft)
	public.HandleFunc("POST /player/match/{id}", a.playerMatch)
	public.HandleFunc("POST /player/telegram", a.telegramContact)
	public.HandleFunc("POST /player/profile", a.saveDorhamProfile)
	public.HandleFunc("POST /telegram", a.telegram)
	admin.HandleFunc("GET /{$}", a.requireAdmin(a.adminHome))
	admin.HandleFunc("GET /matches", a.requireAdmin(a.adminMatches))
	admin.HandleFunc("POST /match/{id}", a.requireAdmin(a.adminMatch))
	admin.HandleFunc("POST /match/{id}/poll", a.requireAdmin(a.adminTelegramPoll))
	admin.HandleFunc("POST /match/{id}/draft/reset", a.requireAdmin(a.resetMatchDraft))
	admin.HandleFunc("GET /tournaments", a.requireAdmin(a.adminTournaments))
	admin.HandleFunc("POST /tournaments", a.requireAdmin(a.createTournament))
	admin.HandleFunc("POST /tournament/{id}", a.requireAdmin(a.tournamentAction))
	admin.HandleFunc("GET /registrations", a.requireAdmin(a.adminRegistrations))
	admin.HandleFunc("POST /registrations", a.requireAdmin(a.setSignup))
	admin.HandleFunc("GET /registrations.csv", a.requireAdmin(a.exportRegistrations))
	admin.HandleFunc("GET /lineups", a.requireAdmin(a.adminLineups))
	admin.HandleFunc("POST /registration/{id}", a.requireAdmin(a.registrationAction))
	admin.HandleFunc("GET /players", a.requireAdmin(a.adminPlayers))
	admin.HandleFunc("POST /player/{id}", a.requireAdmin(a.playerAction))
	admin.HandleFunc("GET /settings", a.requireAdmin(a.adminSettings))
	admin.HandleFunc("POST /settings", a.requireAdmin(a.updateSettings))
	admin.HandleFunc("GET /audit", a.requireAdmin(a.adminAudit))

	for _, surface := range []struct {
		mux   *http.ServeMux
		admin bool
	}{{public, false}, {admin, true}} {
		isAdmin := surface.admin
		surface.mux.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) { a.loginPage(w, r, isAdmin, "") })
		surface.mux.HandleFunc("POST /login", func(w http.ResponseWriter, r *http.Request) { a.login(w, r, isAdmin) })
		surface.mux.HandleFunc("POST /logout", func(w http.ResponseWriter, r *http.Request) { a.logout(w, r, isAdmin) })
		surface.mux.HandleFunc("GET /password", func(w http.ResponseWriter, r *http.Request) { a.password(w, r, isAdmin) })
		surface.mux.HandleFunc("POST /password", func(w http.ResponseWriter, r *http.Request) { a.password(w, r, isAdmin) })
	}
	protection := http.NewCrossOriginProtection()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		if lang := r.URL.Query().Get("lang"); r.Method == http.MethodGet && (lang == "fa" || lang == "en") {
			http.SetCookie(w, &http.Cookie{Name: "aoe4_language", Value: lang, Path: "/", MaxAge: 86400 * 365,
				HttpOnly: true, Secure: r.TLS != nil || a.publicHost != "" || a.adminHost != "", SameSite: http.SameSiteLaxMode})
		}
		if r.Method == http.MethodPost && r.URL.Path != "/telegram" {
			if err := protection.Check(r); err != nil {
				http.Error(w, "Cross-origin submission blocked", 403)
				return
			}
			if origin := r.Header.Get("Origin"); origin != "" {
				u, err := url.Parse(origin)
				if err != nil || !strings.EqualFold(u.Host, r.Host) {
					http.Error(w, "Cross-origin submission blocked", 403)
					return
				}
			}
			r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
		}
		if a.adminHost == "" && (r.URL.Path == "/admin" || strings.HasPrefix(r.URL.Path, "/admin/")) {
			if r.URL.Path == "/admin" {
				http.Redirect(w, r, "/admin/", http.StatusSeeOther)
				return
			}
			http.StripPrefix("/admin", admin).ServeHTTP(w, r)
			return
		}
		host := r.Host
		if plain, _, err := net.SplitHostPort(host); err == nil {
			host = plain
		}
		if a.adminHost != "" && strings.EqualFold(host, a.adminHost) {
			admin.ServeHTTP(w, r)
			return
		}
		if a.publicHost != "" && !strings.EqualFold(host, a.publicHost) && r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		public.ServeHTTP(w, r)
	})
	return handler
}

func (a *app) adminPrefix() string {
	if a.adminHost == "" {
		return "/admin"
	}
	return ""
}

func (a *app) requireAdmin(next func(http.ResponseWriter, *http.Request, account)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := a.account(r, true)
		if p.ID == 0 {
			http.Redirect(w, r, a.adminPrefix()+"/login", 303)
			return
		}
		if p.MustChange {
			http.Redirect(w, r, a.adminPrefix()+"/password", 303)
			return
		}
		next(w, r, p)
	}
}

func allowedLoginReturn(path string) string {
	if path == "/register" {
		return path
	}
	return allowedDraftReturn(path)
}

func (a *app) loginPage(w http.ResponseWriter, r *http.Request, admin bool, problem string) {
	p := a.base(r, "Sign in", "login", admin)
	if !admin {
		p.DraftReturn = allowedLoginReturn(r.FormValue("next"))
	}
	p.Problem = problem
	status := http.StatusOK
	if problem != "" {
		status = http.StatusUnauthorized
	}
	a.render(w, p, status)
}

func (a *app) login(w http.ResponseWriter, r *http.Request, admin bool) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", 400)
		return
	}
	user, password := strings.TrimSpace(r.Form.Get("user")), r.Form.Get("password")
	role, landing, prefix := "player", "/player", ""
	destination := ""
	if admin {
		role, prefix = "admin", a.adminPrefix()
		landing = prefix + "/"
	} else {
		destination = allowedLoginReturn(r.Form.Get("next"))
		if destination != "" {
			landing = destination
		}
	}
	const failure = "The username or password could not be verified."
	loginAddress := a.clientAddress(r)
	if !a.loginAllowed("address:" + loginAddress) {
		http.Error(w, "Too many sign-in attempts. Try again in ten minutes.", 429)
		return
	}
	if len(user) > 100 || len(password) > 256 || user == "" {
		a.loginPage(w, r, admin, failure)
		return
	}
	identityLimit := role + ":" + nameKey(user)
	if !a.loginAllowed(identityLimit) {
		http.Error(w, "Too many sign-in attempts. Try again in ten minutes.", 429)
		return
	}
	var id int64
	var hash string
	var force, legacy bool
	err := a.db.QueryRow(`SELECT a.id,a.password_hash,a.must_change,a.legacy_pin FROM accounts a LEFT JOIN players p ON a.player_id=p.id
		WHERE a.role=? AND (a.username=? OR ((a.username=p.name OR a.username LIKE 'player:%') AND p.name_key=?))
		AND (p.id IS NULL OR lower(trim(p.status))<>'banned')
		ORDER BY a.username=? DESC LIMIT 1`, role, user, nameKey(user), user).Scan(&id, &hash, &force, &legacy)
	if legacy {
		password = strings.TrimSpace(password)
	}
	if !validPassword(hash, password) || err != nil {
		a.loginPage(w, r, admin, failure)
		return
	}
	_, _ = a.db.Exec("DELETE FROM login_limits WHERE lookup IN (?,?)", "address:"+loginAddress, identityLimit)
	if err := a.session(w, id, admin); err != nil {
		a.fail(w, r, admin, err)
		return
	}
	if force {
		landing = prefix + "/password"
		if destination != "" {
			landing += "?next=" + url.QueryEscape(destination)
		}
	}
	http.Redirect(w, r, landing, 303)
}

func (a *app) clientAddress(r *http.Request) string {
	address := r.RemoteAddr
	if a.adminHost != "" {
		// Only Caddy can reach the production backend and it overwrites this header.
		if ip := net.ParseIP(r.Header.Get("X-Aoe4-Client-IP")); ip != nil {
			return ip.String()
		}
	}
	if ip, _, err := net.SplitHostPort(address); err == nil {
		return ip
	}
	return address
}

func (a *app) logout(w http.ResponseWriter, r *http.Request, admin bool) {
	if c, err := r.Cookie(cookieName(admin)); err == nil {
		_, _ = a.db.Exec("DELETE FROM sessions WHERE token_hash=?", tokenHash(c.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName(admin), Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: a.adminHost != ""})
	path := "/"
	if admin {
		path = a.adminPrefix() + "/login"
	}
	http.Redirect(w, r, path, 303)
}

func (a *app) password(w http.ResponseWriter, r *http.Request, admin bool) {
	p := a.base(r, "Change password", "password", admin)
	if !admin {
		p.DraftReturn = allowedLoginReturn(r.URL.Query().Get("next"))
	}
	if p.Account.ID == 0 {
		landing := p.Prefix + "/login"
		if p.DraftReturn != "" {
			landing += "?next=" + url.QueryEscape(p.DraftReturn)
		}
		http.Redirect(w, r, landing, 303)
		return
	}
	if r.Method == http.MethodGet {
		a.render(w, p, 200)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", 400)
		return
	}
	if !admin {
		p.DraftReturn = allowedLoginReturn(r.Form.Get("next"))
	}
	secret := r.Form.Get("new_password")
	var hash string
	var legacy bool
	if err := a.db.QueryRow("SELECT password_hash,legacy_pin FROM accounts WHERE id=?", p.Account.ID).Scan(&hash, &legacy); err != nil {
		a.fail(w, r, admin, err)
		return
	}
	current := r.Form.Get("old_password")
	if legacy {
		current = strings.TrimSpace(current)
	}
	if len(secret) < 12 || len(secret) > 256 || secret != r.Form.Get("confirm_password") || !validPassword(hash, current) || (legacy && strings.TrimSpace(secret) == current) {
		p.Problem = "Enter your current password and two matching new passwords with at least 12 characters."
		a.render(w, p, 400)
		return
	}
	tx, err := a.db.Begin()
	if err != nil {
		a.fail(w, r, admin, err)
		return
	}
	defer tx.Rollback()
	result, err := tx.Exec("UPDATE accounts SET password_hash=?,must_change=0,legacy_pin=0 WHERE id=? AND password_hash=?", saltedPassword(secret, newToken(18)), p.Account.ID, hash)
	if err == nil {
		if count, _ := result.RowsAffected(); count != 1 {
			http.Error(w, "The sign-in password changed. Sign in again.", http.StatusConflict)
			return
		}
		_, err = tx.Exec("DELETE FROM sessions WHERE account_id=?", p.Account.ID)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err == nil {
		err = a.session(w, p.Account.ID, admin)
	}
	if err != nil {
		a.fail(w, r, admin, err)
		return
	}
	back := "/player"
	if admin {
		back = p.Prefix + "/"
	} else if p.DraftReturn != "" {
		back = p.DraftReturn
	}
	redirect(w, r, back, "Password updated")
}

func redirect(w http.ResponseWriter, r *http.Request, path, msg string) {
	if msg != "" {
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		path += sep + "message=" + url.QueryEscape(msg)
	}
	http.Redirect(w, r, path, http.StatusSeeOther)
}

func statusLabel(s string) string {
	switch s {
	case "waiting_confirmation":
		return "Awaiting confirmation"
	case "in_progress":
		return "In progress"
	case "":
		return "—"
	}
	if len(s) > 0 && s[0] >= 'a' && s[0] <= 'z' {
		return strings.ToUpper(s[:1]) + s[1:]
	}
	return s
}

func countText(n int) string { return strconv.Itoa(n) }

func (a *app) getEvents(all bool) ([]event, error) {
	q := `SELECT t.id,t.name,t.kind,t.status,t.starts,t.ends,t.winner,t.runner_up,t.notes,
		(SELECT count(*) FROM matches WHERE tournament_id=t.id),COALESCE(g.value,''),
		COALESCE(f.value=t.id,0),COALESCE(b.value='1',0),COALESCE(d.value='hekyr',0),
		(SELECT count(*) FROM registrations WHERE tournament_id=t.id AND decision='approved'),
		(SELECT count(DISTINCT player_id) FROM civ_picks WHERE tournament_id=t.id),COALESCE(r.value=t.id,0)
		FROM tournaments t
		LEFT JOIN settings g ON g.key='event_group:'||t.id
		LEFT JOIN settings b ON b.key='event_bracket:'||t.id
		LEFT JOIN settings d ON d.key='budget_draft:'||t.id
		LEFT JOIN settings f ON f.key='featured_tournament'
		LEFT JOIN settings r ON r.key='registration_event'`
	if !all {
		q += " WHERE t.status IN ('active','archived','completed') OR f.value=t.id OR r.value=t.id OR b.value='1'"
	}
	q += " ORDER BY COALESCE(f.value=t.id,0) DESC,t.status='active' DESC,t.starts DESC,t.name"
	rows, err := a.db.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []event
	for rows.Next() {
		var e event
		if err := rows.Scan(&e.ID, &e.Name, &e.Kind, &e.Status, &e.Starts, &e.Ends, &e.Winner, &e.RunnerUp, &e.Notes,
			&e.Matches, &e.GroupURL, &e.Featured, &e.FixturesPublished, &e.BudgetDraft, &e.RosterCount, &e.LineupCount, &e.SignupOpen); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, rows.Err()
}

func queryMatches(db interface {
	Query(string, ...any) (*sql.Rows, error)
}, where string, args ...any) ([]matchState, error) {
	rows, err := db.Query(matchQuery+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var matches []matchState
	for rows.Next() {
		var m matchState
		if err := m.scan(rows); err != nil {
			return nil, err
		}
		matches = append(matches, m)
	}
	return matches, rows.Err()
}

func rowsTable(db *sql.DB, title string, columns []string, query string, args ...any) (table, error) {
	table := table{Title: title, Columns: columns}
	rows, err := db.Query(query, args...)
	if err != nil {
		return table, err
	}
	defer rows.Close()
	for rows.Next() {
		items := make([]string, len(columns))
		dest := make([]any, len(columns))
		for i := range items {
			dest[i] = &items[i]
		}
		if err := rows.Scan(dest...); err != nil {
			return table, err
		}
		table.Rows = append(table.Rows, items)
	}
	return table, rows.Err()
}

func (a *app) appendTable(p *page, title string, columns []string, query string, args ...any) error {
	t, err := rowsTable(a.db, title, columns, query, args...)
	if err == nil {
		p.Tables = append(p.Tables, t)
	}
	return err
}

func catalogCivs(q interface {
	Query(string, ...any) (*sql.Rows, error)
}) ([]civOption, error) {
	rows, err := q.Query("SELECT name,tier,cost FROM civs WHERE enabled=1 ORDER BY CASE WHEN cost=0 THEN 1 ELSE 0 END,cost DESC,name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var civs []civOption
	for rows.Next() {
		var option civOption
		if err := rows.Scan(&option.Name, &option.Tier, &option.Cost); err != nil {
			return nil, err
		}
		option.Flag = civilizationFlag(option.Name)
		civs = append(civs, option)
	}
	return civs, rows.Err()
}

func (a *app) catalogs(p *page) error {
	var err error
	p.Civs, err = catalogCivs(a.db)
	if err != nil {
		return err
	}
	rows, err := a.db.Query("SELECT DISTINCT name FROM maps WHERE lower(trim(status)) IN ('','active') ORDER BY name")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		p.Maps = append(p.Maps, name)
	}
	return rows.Err()
}

func businessError(err error) string {
	if errors.Is(err, sql.ErrNoRows) {
		return "That item could not be found."
	}
	if strings.Contains(err.Error(), "constraint failed") {
		return "The change conflicts with an existing record."
	}
	return err.Error()
}
