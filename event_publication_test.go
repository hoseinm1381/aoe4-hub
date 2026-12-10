package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHomepageFollowsAdministratorEventState(t *testing.T) {
	db := testDatabase(t)
	if _, err := db.Exec(`INSERT INTO players(id,name,name_key) VALUES (1,'One','one'),(2,'Two','two');
		INSERT INTO tournaments(id,name,kind,status,ends,winner,runner_up) VALUES
		('next','Next cup','league','draft','','',''),
		('history','Previous cup','league','archived','2026-10-10','Champion Name','Runner-up Name');
		INSERT INTO matches(id,tournament_id,stage,format,player1,player2,player1_id,player2_id)
		VALUES('next-match','next','League','BO1','One','Two',1,2);`); err != nil {
		t.Fatal(err)
	}
	app, err := newApp(db, "", "")
	if err != nil {
		t.Fatal(err)
	}
	handler := app.routes()
	admin := account{Name: "Owner", Role: "admin"}
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	check := func(action, want string) {
		t.Helper()
		if err := changeTournament(db, admin, "next", action); err != nil {
			t.Fatal(err)
		}
		rec := get("/")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("%s: homepage response %d lacks %q", action, rec.Code, want)
		}
	}
	if rec := get("/tournament/next"); rec.Code != http.StatusNotFound {
		t.Fatalf("private draft exposed: %d", rec.Code)
	}
	if err := saveEventGroup(db, admin, "next", "https://t.me/test_event"); err != nil {
		t.Fatal(err)
	}
	check("open_registration", "Register for the next event")
	if err := changeTournament(db, admin, "next", "publish_bracket"); err == nil {
		t.Fatal("published fixtures while registration was still open")
	}
	check("close_registration", "Open event group")
	if rec := get("/tournament/next"); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "<strong>One</strong>") {
		t.Fatal("fixtures exposed before publication")
	}
	check("publish_bracket", "View bracket")
	if rec := get("/tournament/next"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<strong>One</strong>") ||
		!strings.Contains(rec.Body.String(), `value="history"`) {
		t.Fatal("published bracket or persistent tournament selector missing")
	}
	check("unpublish_bracket", "Open event group")
	check("unfeature", "View tournament history")
	archive := get("/").Body.String()
	if !strings.Contains(archive, "Champion Name") || !strings.Contains(archive, "Runner-up Name") || strings.Contains(archive, `href="/register"`) {
		t.Fatal("archive feed should show final placements without a registration action")
	}
	if err := changeSignupNamed(db, admin, "open_general", "General Test Cup"); err != nil {
		t.Fatal(err)
	}
	if err := changeSignup(db, admin, "close"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(get("/").Body.String(), "Waiting for the draw.") {
		t.Fatal("closing a general registration should announce the wait for fixtures")
	}
	if _, err := db.Exec("INSERT INTO tournaments(id,name,kind,status) VALUES('group','Test group event','league','draft')"); err != nil {
		t.Fatal(err)
	}
	if err := saveEventGroup(db, admin, "group", "https://t.me/test_event"); err != nil {
		t.Fatal(err)
	}
	if err := changeTournament(db, admin, "group", "start_group_event"); err != nil {
		t.Fatal(err)
	}
	if err := finishGroupEvent(db, admin, "group", "One", "Two"); err != nil {
		t.Fatal(err)
	}
	assertInt(t, db, 0, "SELECT count(*) FROM matches WHERE tournament_id='group'")
	assertInt(t, db, 1, "SELECT tournaments_won FROM players WHERE id=1")
	if !strings.Contains(get("/").Body.String(), "Test group event") {
		t.Fatal("group event placements did not reach the homepage")
	}
}

func TestPlayerRecordsAndPredictionHistoryStayScoped(t *testing.T) {
	db := testDatabase(t)
	if _, err := db.Exec(`INSERT INTO players(id,name,name_key,world_id,elo,tournaments_won) VALUES
		(1,'First','first','501',1100,0),(2,'Second','second','502',1000,3);
		INSERT INTO tournaments(id,name,kind,status) VALUES
		('public','Public event','league','archived'),('private','Private event','league','draft');
		INSERT INTO matches(id,tournament_id,stage,format,player1,player2,player1_id,player2_id,winner,civ1,civ2,map_name)
		VALUES('known','public','League','BO1','First','Second',1,2,'502','English','French','Dry Arabia'),
		('pending','public','League','BO1','First','Second',1,2,'Unplayed','Mongols','Chinese','Hidden Valley'),
		('secret','private','League','BO1','First','Second',1,2,'First','Delhi','Japanese','Private map');
		INSERT INTO bettors VALUES ('some-telegram-id','Person One','secret-handle',980,'today');
		INSERT INTO prediction_polls VALUES ('old','known','First','Second',0.5,0.5,'closed'),
		('live','pending','Hidden choice','Second',0.5,0.5,'open');
		INSERT INTO predictions VALUES ('old','some-telegram-id',1,100,'won','today'),
		('live','some-telegram-id',0,0,'pending','today');`); err != nil {
		t.Fatal(err)
	}
	app, err := newApp(db, "", "")
	if err != nil {
		t.Fatal(err)
	}
	handler := app.routes()
	get := func(path string) string {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s returned %d", path, rec.Code)
		}
		return rec.Body.String()
	}
	ranks := get("/leaderboard?sort=titles")
	second, first := strings.Index(ranks, `href="/players/2"`), strings.Index(ranks, `href="/players/1"`)
	if second < 0 || first < second {
		t.Fatal("title-based player order or links are incorrect")
	}
	profile := get("/players/2")
	if !strings.Contains(profile, "100.0%") || !strings.Contains(profile, "Dry Arabia") ||
		strings.Contains(profile, "Hidden Valley") || strings.Contains(profile, "Private map") {
		t.Fatal("player results should include only attributable public records")
	}
	stats := get("/tournaments?view=stats&event=public&sort=winrate")
	if strings.Index(stats, "French</bdi>") == -1 || strings.Index(stats, "French</bdi>") > strings.Index(stats, "English</bdi>") ||
		strings.Contains(stats, "Private map") {
		t.Fatal("civilization win rate ordering or event scope is incorrect")
	}
	history := get("/predictions?person=1")
	if !strings.Contains(history, "First vs Second") || strings.Contains(history, "Hidden choice") ||
		strings.Contains(history, "some-telegram-id") || strings.Contains(history, "secret-handle") {
		t.Fatal("prediction history exposed an open vote or a Telegram identifier")
	}
}

func TestBotConfigUsesOnlyTheAppsScriptRelay(t *testing.T) {
	t.Setenv("AOE4_TELEGRAM_BOT_TOKEN", "123456789:mock-token-from-old-config")
	t.Setenv("AOE4_TELEGRAM_CHAT_ID", "123456")
	t.Setenv("AOE4_TELEGRAM_RELAY_URL", "")
	t.Setenv("AOE4_TELEGRAM_RELAY_SECRET", "")
	t.Setenv("AOE4_TELEGRAM_WEBHOOK_SECRET", "mock-webhook-secret")
	if _, err := botConfig(); err == nil {
		t.Fatal("the legacy direct configuration must never enable publishing")
	}
	t.Setenv("AOE4_TELEGRAM_RELAY_URL", "https://script.google.com/macros/s/test-relay-abcdef12345/exec")
	t.Setenv("AOE4_TELEGRAM_RELAY_SECRET", strings.Repeat("X", 43))
	if _, err := botConfig(); err != nil {
		t.Fatal(err)
	}
}
