package main

import (
	"bufio"
	"context"
	"database/sql"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql views/*.html static/*
var assets embed.FS

func main() {
	if err := run(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

func run(args []string) error {
	action := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action, args = args[0], args[1:]
	}
	flags := flag.NewFlagSet(action, flag.ContinueOnError)
	dbPath := flags.String("db", env("AOE4_DB", "aoe4.sqlite"), "SQLite database")
	listen := flags.String("listen", env("AOE4_LISTEN", "127.0.0.1:8784"), "HTTP listen address")
	webHost := flags.String("public-host", os.Getenv("AOE4_PUBLIC_HOST"), "Public hostname")
	adminHost := flags.String("admin-host", os.Getenv("AOE4_ADMIN_HOST"), "Admin hostname")
	workbook := flags.String("workbook", "", "Excel export to import")
	username := flags.String("user", "", "Account username")
	player := flags.String("player", "", "Player AoE4 World ID or name for account")
	change := flags.Bool("must-change", false, "Require changing the initial password")
	checkBot := flags.Bool("bot", false, "Check the configured Telegram bot without sending a message")
	eventID := flags.String("event", "", "Tournament ID")
	withdrawn := flags.String("withdrawn", "", "Confirmed withdrawn player")
	apply := flags.Bool("apply", false, "Commit a staged legacy league")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if action == "telegram-check" {
		return checkTelegramRelay(*checkBot)
	}
	if action == "prepare-legacy-access" {
		if *workbook == "" {
			return errors.New("supply -workbook with a Google Sheets Excel export")
		}
		return prepareLegacyAccess(*workbook, os.Stdout)
	}
	if action == "prepare-budget-league" {
		return prepareBudgetLeague(*workbook, *eventID, *withdrawn, os.Stdout)
	}
	db, err := openDB(*dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	switch action {
	case "start-tournament":
		if *eventID == "" {
			return errors.New("supply the tournament ID with -event")
		}
		if err := changeTournament(db, account{Name: "operator", Role: "admin"}, *eventID, "activate"); err != nil {
			return err
		}
		fmt.Printf("Started and published tournament %s.\n", *eventID)
		return nil
	case "stage-budget-league":
		report, err := stageBudgetLeague(db, os.Stdin, *apply)
		if err == nil {
			fmt.Println(jsonText(report))
		}
		return err
	case "reopen-legacy-registration":
		n, err := reopenLegacyRegistration(db, account{Name: "migration", Role: "admin"})
		if err == nil {
			fmt.Printf("Legacy registration reopened with %d approved players.\n", n)
		}
		return err
	case "restore-legacy-access":
		report, err := restoreLegacyAccess(db, os.Stdin)
		if err == nil {
			fmt.Println(jsonText(report))
		}
		return err
	case "import":
		if *workbook == "" {
			return errors.New("supply -workbook with a Google Sheets Excel export")
		}
		report, err := importWorkbook(db, *workbook)
		if err == nil {
			fmt.Println(report)
		}
		return err
	case "account":
		if *username == "" {
			return errors.New("supply an account username with -user")
		}
		secret, err := bufio.NewReader(io.LimitReader(os.Stdin, 1026)).ReadString('\n')
		if err != nil && err != io.EOF {
			return err
		}
		return setAccount(db, *username, strings.TrimRight(secret, "\r\n"), *player, *change)
	case "sync":
		return syncWorld(db)
	case "civ-sync":
		return syncCivs(db, *player)
	case "serve":
		return serve(db, *listen, *webHost, *adminHost)
	default:
		return fmt.Errorf("unknown command %q", action)
	}
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func openDB(filename string) (*sql.DB, error) {
	abs, err := filepath.Abs(filename)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}
	if !strings.HasPrefix(u.Path, "/") {
		u.Path = "/" + u.Path
	}
	values := url.Values{"_pragma": {"foreign_keys(1)", "busy_timeout(5000)", "journal_mode(WAL)"}, "_txlock": {"immediate"}}
	u.RawQuery = values.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(4)
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func migrate(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > 4 {
		return fmt.Errorf("unsupported database version %d", version)
	}
	if version == 0 {
		schema, err := assets.ReadFile("schema.sql")
		if err != nil {
			return err
		}
		if _, err := tx.Exec(string(schema)); err != nil {
			return err
		}
	}
	if version < 2 {
		if _, err := tx.Exec(`
			ALTER TABLE accounts ADD COLUMN legacy_pin INTEGER NOT NULL DEFAULT 0 CHECK(legacy_pin IN (0,1));
			ALTER TABLE registrations ADD COLUMN signup_window TEXT NOT NULL DEFAULT '';
			ALTER TABLE registrations ADD COLUMN initial_hash TEXT NOT NULL DEFAULT '';
			DROP INDEX one_registration_per_event;
			CREATE UNIQUE INDEX one_registration_per_event ON registrations(tournament_id,player_id)
				WHERE tournament_id IS NOT NULL AND decision<>'rejected';
			CREATE UNIQUE INDEX one_registration_per_window ON registrations(signup_window,world_id)
				WHERE signup_window<>'' AND world_id<>'' AND decision<>'rejected';
			PRAGMA user_version=2;
		`); err != nil {
			return err
		}
	}
	if version < 3 {
		if _, err := tx.Exec(`
			ALTER TABLE civ_picks ADD COLUMN signup_window TEXT NOT NULL DEFAULT '';
			DROP INDEX one_civ_pick_per_event;
			CREATE INDEX civ_pick_event_history ON civ_picks(tournament_id,player_id,id DESC);
			CREATE INDEX civ_pick_window_history ON civ_picks(signup_window,player_id,id DESC);
			PRAGMA user_version=3;
		`); err != nil {
			return err
		}
	}
	if version < 4 {
		if _, err := tx.Exec(`
			CREATE TABLE IF NOT EXISTS draft_rooms (
				id TEXT PRIMARY KEY, match_id TEXT UNIQUE REFERENCES matches(id) ON DELETE CASCADE,
				host_key BLOB, guest_key BLOB, solo INTEGER NOT NULL DEFAULT 0 CHECK(solo IN (0,1)),
				version INTEGER NOT NULL DEFAULT 0, selected_map TEXT NOT NULL DEFAULT '',
				created_at INTEGER NOT NULL,
				CHECK((match_id IS NULL AND host_key IS NOT NULL) OR (match_id IS NOT NULL AND host_key IS NULL AND guest_key IS NULL AND solo=0))
			);
			CREATE TABLE IF NOT EXISTS draft_moves (
				room_id TEXT NOT NULL REFERENCES draft_rooms(id) ON DELETE CASCADE,
				phase TEXT NOT NULL CHECK(phase IN ('ban','civ')),
				turn INTEGER NOT NULL CHECK(turn BETWEEN 1 AND 4),
				side INTEGER NOT NULL CHECK(side IN (1,2)),
				player_id INTEGER REFERENCES players(id),
				choice TEXT NOT NULL,
				PRIMARY KEY(room_id,phase,turn)
			);
			CREATE INDEX IF NOT EXISTS draft_player_civ_use ON draft_moves(player_id,room_id,choice) WHERE phase='civ';
			CREATE INDEX IF NOT EXISTS draft_practice_expiry ON draft_rooms(created_at) WHERE match_id IS NULL;
			PRAGMA user_version=4;
		`); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS draft_clocks(room_id TEXT PRIMARY KEY REFERENCES draft_rooms(id) ON DELETE CASCADE, deadline INTEGER NOT NULL); CREATE INDEX IF NOT EXISTS draft_clock_due ON draft_clocks(deadline)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS draft_notifications(room_id TEXT PRIMARY KEY REFERENCES draft_rooms(id) ON DELETE CASCADE, recipient INTEGER NOT NULL,requester INTEGER NOT NULL,chat TEXT NOT NULL,next_attempt INTEGER NOT NULL,created INTEGER NOT NULL)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS draft_readiness(
    room_id TEXT NOT NULL REFERENCES draft_rooms(id) ON DELETE CASCADE,
    side INTEGER NOT NULL CHECK(side IN (1,2)), PRIMARY KEY(room_id,side))`); err != nil {
		return err
	}
	// A single Ready is leased. A started room keeps both rows permanently.
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS draft_wait(
      room_id TEXT PRIMARY KEY REFERENCES draft_rooms(id) ON DELETE CASCADE,
      side INTEGER NOT NULL CHECK(side IN (1,2)), expires INTEGER NOT NULL);
      CREATE TABLE IF NOT EXISTS draft_invite_limit(room_id TEXT NOT NULL REFERENCES draft_rooms(id) ON DELETE CASCADE, side INTEGER NOT NULL, sent INTEGER NOT NULL,PRIMARY KEY(room_id,side));
      DELETE FROM draft_notifications WHERE room_id IN (SELECT room_id FROM draft_readiness GROUP BY room_id HAVING count(*)=1) AND room_id NOT IN (SELECT room_id FROM draft_wait);
      DELETE FROM draft_readiness WHERE room_id IN (SELECT room_id FROM draft_readiness GROUP BY room_id HAVING count(*)=1) AND room_id NOT IN (SELECT room_id FROM draft_wait)`); err != nil {
		return err
	}
	return tx.Commit()
}

func serve(db *sql.DB, listen, publicHost, adminHost string) error {
	app, err := newApp(db, publicHost, adminHost)
	if err != nil {
		return err
	}
	server := http.Server{
		Addr: listen, Handler: app.routes(), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, WriteTimeout: 25 * time.Second, IdleTimeout: 60 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go app.runDraftNotifications(ctx)
	go app.runDraftClocks(ctx)
	go func() {
		<-ctx.Done()
		timeout, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(timeout)
	}()
	log.Printf("AoE4 Hub listening on %s", listen)
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
