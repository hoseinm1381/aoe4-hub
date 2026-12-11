package main

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestPredictionPollPublishesOnce(t *testing.T) {
	db := testDatabase(t)
	if _, err := db.Exec(`INSERT INTO players(id,name,name_key) VALUES(1,'One','one'),(2,'Two','two');
		INSERT INTO tournaments(id,name,kind,status) VALUES('event','Test tournament','league','active');
		INSERT INTO matches(id,tournament_id,stage,format,player1,player2,player1_id,player2_id)
		VALUES('match','event','League A','BO1','One','Two',1,2);`); err != nil {
		t.Fatal(err)
	}
	calls := 0
	send := func(_ context.Context, poll botPoll) (string, error) {
		calls++
		if len(poll.Options) != 2 || poll.Options[0].Text != "One" || poll.Question != "Who will win One vs Two?" {
			t.Fatalf("Unexpected poll payload: %#v", poll)
		}
		return "telegram-test-poll", nil
	}
	admin := account{Name: "Owner", Role: "admin"}
	if err := publishPrediction(context.Background(), db, admin, "match", send); err != nil {
		t.Fatal(err)
	}
	if err := publishPrediction(context.Background(), db, admin, "match", send); err == nil || calls != 1 {
		t.Fatal("the same match published a second poll")
	}
	assertInt(t, db, 1, "SELECT count(*) FROM prediction_polls WHERE status='open'")
}

func testDatabase(t *testing.T) *sql.DB {
	t.Helper()
	db, err := openDB(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestAdminTemporaryPlayerPIN(t *testing.T) {
	db := testDatabase(t)
	if _, err := db.Exec("INSERT INTO players(id,name,name_key) VALUES (1,'One','one')"); err != nil {
		t.Fatal(err)
	}
	if err := setAccount(db, "existing-login", "synthetic-password", "One", false); err != nil {
		t.Fatal(err)
	}
	a, err := newApp(db, "", "")
	if err != nil {
		t.Fatal(err)
	}
	h := a.routes()
	signin := func(secret string) *httptest.ResponseRecorder {
		return requestForm(h, "/login", url.Values{"user": {"existing-login"}, "password": {secret}}, nil)
	}
	old := signin("synthetic-password")
	if old.Code != http.StatusSeeOther || len(old.Result().Cookies()) == 0 {
		t.Fatal("player could not sign in before reset")
	}
	username, pin, err := issuePlayerPIN(db, account{Name: "Admin", Role: "admin"}, "1", "different-name")
	if err != nil || username != "existing-login" || len(pin) != 4 || strings.Trim(pin, "0123456789") != "" {
		t.Fatal("admin did not receive a four-digit PIN for the same account")
	}
	assertInt(t, db, 0, "SELECT count(*) FROM sessions")
	if signin("synthetic-password").Code != http.StatusUnauthorized {
		t.Fatal("the old password still works")
	}
	temporary := signin(pin)
	if temporary.Header().Get("Location") != "/password" {
		t.Fatal("temporary PIN did not require a password change")
	}
	const newPass = "updated-synthetic-password"
	update := requestForm(h, "/password", url.Values{"old_password": {pin}, "new_password": {newPass}, "confirm_password": {newPass}},
		temporary.Result().Cookies()[0])
	if update.Code != http.StatusSeeOther || signin(pin).Code != http.StatusUnauthorized || signin(newPass).Header().Get("Location") != "/player" {
		t.Fatal("a player could not replace the one-time PIN with their own password")
	}
}

func TestMatchConfirmationSettlesExactlyOnce(t *testing.T) {
	db := testDatabase(t)
	if _, err := db.Exec(`INSERT INTO players(id,name,name_key) VALUES(1,'One','one'),(2,'Two','two'),(3,'Three','three');
		INSERT INTO tournaments(id,name,kind,status) VALUES('event','Test tournament','knockout','active');
		INSERT INTO matches(id,tournament_id,stage,format,player1,player2,player1_id,player2_id)
		VALUES('match','event','Playoffs','BO3','One','Two',1,2);
		INSERT INTO prediction_polls VALUES('poll','match','One','Two',0.5,0.5,'open');
		INSERT INTO bettors VALUES('voter','Voter','',1000,'today');
		INSERT INTO predictions VALUES('poll','voter',0,0,'pending','today');`); err != nil {
		t.Fatal(err)
	}
	first := account{Name: "One", Role: "player", Player: 1}
	second := account{Name: "Two", Role: "player", Player: 2}
	outsider := account{Name: "Three", Role: "player", Player: 3}
	admin := account{Name: "Admin", Role: "admin"}
	result := resultReport{Score1: 2, Score2: 1}
	if err := saveResult(db, outsider, "match", "report", result); err == nil {
		t.Fatal("outsider reported a match")
	}
	if err := saveResult(db, first, "match", "report", result); err != nil {
		t.Fatal(err)
	}
	if err := saveResult(db, first, "match", "confirm", result); err == nil {
		t.Fatal("reporter confirmed their own score")
	}
	if err := saveResult(db, second, "match", "confirm", result); err != nil {
		t.Fatal(err)
	}
	if err := saveResult(db, second, "match", "confirm", result); err == nil {
		t.Fatal("duplicate confirmation succeeded")
	}
	assertInt(t, db, 1016, "SELECT elo FROM players WHERE id=1")
	assertInt(t, db, 1050, "SELECT points FROM bettors WHERE id='voter'")
	if err := saveResult(db, admin, "match", "reset", result); err != nil {
		t.Fatal(err)
	}
	assertInt(t, db, 1000, "SELECT elo FROM players WHERE id=1")
	assertInt(t, db, 1000, "SELECT points FROM bettors WHERE id='voter'")
}

func TestCounterReportsAndAdminResultCorrection(t *testing.T) {
	db := testDatabase(t)
	if _, err := db.Exec(`INSERT INTO players(id,name,name_key) VALUES(1,'One','one'),(2,'Two','two');
		INSERT INTO tournaments(id,name,kind,status) VALUES('event','Test tournament','league','active'),('budget','Budget test','league','active');
		INSERT INTO matches(id,tournament_id,stage,format,player1,player2,player1_id,player2_id)
		VALUES('match','event','League','BO1','One','Two',1,2),('manual','budget','League','BO1','One','Two',1,2);
		INSERT INTO civ_picks(player_id,player_name,seed,budget,spent,minimum,count,selection,created,tournament_id)
		VALUES (1,'One','Seed A',40,20,1,1,'{"English":1}','','budget'),(2,'Two','Seed A',40,20,1,1,'{"French":1}','','budget');
		INSERT INTO civs(name) VALUES('English'),('French');
		INSERT INTO maps VALUES('map','Dry Arabia','','');
		INSERT INTO prediction_polls VALUES('poll','match','One','Two',0.5,0.5,'open');
		INSERT INTO bettors VALUES('voter','Voter','',1000,'today');
		INSERT INTO predictions VALUES('poll','voter',0,0,'pending','today');`); err != nil {
		t.Fatal(err)
	}
	first := account{Name: "One", Role: "player", Player: 1}
	second := account{Name: "Two", Role: "player", Player: 2}
	admin := account{Name: "Admin", Role: "admin"}
	alice := resultReport{Score1: 1, Civ1: "English"}
	bob := resultReport{Score2: 1, Civ2: "French"}
	save := func(who account, id, action string, report resultReport) {
		t.Helper()
		if err := saveResult(db, who, id, action, report); err != nil {
			t.Fatal(err)
		}
	}
	match := func() matchState {
		t.Helper()
		var m matchState
		if err := m.scan(db.QueryRow(matchQuery + " WHERE m.id='match'")); err != nil {
			t.Fatal(err)
		}
		return m
	}
	save(first, "match", "report", alice)
	stale := resultRevision(match().Proposal)
	alice.Map = "Dry Arabia"
	save(first, "match", "report", alice)
	if err := saveResult(db, second, "match", "confirm", resultReport{Revision: stale}); err == nil {
		t.Fatal("confirmation accepted an older report")
	}
	save(second, "match", "report", bob)
	view := presentMatch(match(), admin)
	if view.Status != "disputed" || len(view.Reports) != 2 || view.Reports[0].Player != "One" || view.Reports[1].Score != "0–1" {
		t.Fatalf("admin did not receive both reports: %#v", view.Reports)
	}
	assertInt(t, db, 0, "SELECT sum(matches_played) FROM players")
	bob.Score1, bob.Score2 = 1, 0
	save(second, "match", "report", bob)
	if m := match(); m.Status != "settled" || m.Civ1 != "English" || m.Civ2 != "French" || m.Map != "Dry Arabia" {
		t.Fatalf("matching reports did not settle with merged details: %#v", m)
	}
	assertInt(t, db, 1050, "SELECT points FROM bettors WHERE id='voter'")

	before := match()
	save(admin, "match", "report", resultReport{Score1: 1, Civ1: "French", Civ2: "French", Map: "Dry Arabia"})
	if m := match(); m.Civ1 != "French" || m.Shift1 != before.Shift1 {
		t.Fatal("metadata correction changed the stored rating adjustment")
	}
	save(admin, "match", "report", resultReport{Score2: 1, Civ1: "French", Civ2: "English", Map: "Dry Arabia"})
	assertInt(t, db, 984, "SELECT elo FROM players WHERE id=1")
	assertInt(t, db, 1, "SELECT matches_played FROM players WHERE id=1")
	assertInt(t, db, 950, "SELECT points FROM bettors WHERE id='voter'")

	if _, err := db.Exec("INSERT INTO settings VALUES('budget_draft:budget','hekyr')"); err != nil {
		t.Fatal(err)
	}
	if err := saveResult(db, first, "manual", "report", alice); err == nil {
		t.Fatal("a player reported a budget match without its draft")
	}
	save(admin, "manual", "report", resultReport{Score1: 1, Civ1: "English", Civ2: "French", Map: "Dry Arabia"})
	assertInt(t, db, 1, "SELECT count(*) FROM matches WHERE id='manual' AND status='settled' AND civ1='English'")

	if _, err := db.Exec("UPDATE tournaments SET status='archived' WHERE id='event'"); err != nil {
		t.Fatal(err)
	}
	save(admin, "match", "details", resultReport{Score1: 1, Civ1: "English", Civ2: "English", Map: "Dry Arabia"})
	if m := match(); m.Score2 != 1 || m.Civ1 != "English" {
		t.Fatal("archive correction did not preserve the score")
	}
}

func assertInt(t *testing.T, db *sql.DB, want int, query string) {
	t.Helper()
	var n int
	if err := db.QueryRow(query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != want {
		t.Fatalf("%s = %d; want %d", query, n, want)
	}
}

func TestHTTPFlows(t *testing.T) {
	db := testDatabase(t)
	if _, err := db.Exec(`INSERT INTO players(id,name,name_key,world_id) VALUES(1,'One','one','1234'),(2,'Two','two','5678')`); err != nil {
		t.Fatal(err)
	}
	const adminPassword = "a-strong-test-password"
	if err := setAccount(db, "owner", adminPassword, "", false); err != nil {
		t.Fatal(err)
	}
	app, err := newApp(db, "", "")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(app.routes())
	defer server.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	for _, page := range []string{"/", "/tournaments", "/leaderboard", "/predictions", "/stats", "/register", "/civ-shop", "/team-elo", "/admin/login", "/static/site.css"} {
		assertPage(t, client, server.URL+page, 200, "")
	}
	assertPage(t, client, server.URL+"/admin/players", 200, "Sign in")
	resp, err := client.PostForm(server.URL+"/admin/login", url.Values{"user": {"owner"}, "password": {adminPassword}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || resp.Request.URL.Path != "/admin/" {
		t.Fatalf("admin sign-in ended at %s with %d", resp.Request.URL.Path, resp.StatusCode)
	}
	for _, page := range []string{"matches", "tournaments", "registrations", "players", "settings", "audit"} {
		assertPage(t, client, server.URL+"/admin/"+page, 200, "Administration")
	}
	form := url.Values{"name": {"Test event"}, "kind": {"knockout"}, "format": {"BO1"}, "playoff": {"BO3"}, "group_size": {"8"}, "players": {"1", "2"}, "action": {"preview"}}
	resp, err = client.PostForm(server.URL+"/admin/tournaments", form)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), "1 fixtures") {
		t.Fatalf("preview failed: HTTP %d", resp.StatusCode)
	}
	assertInt(t, db, 0, "SELECT count(*) FROM tournaments")
	form.Set("action", "create")
	resp, err = client.PostForm(server.URL+"/admin/tournaments", form)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	assertInt(t, db, 1, "SELECT count(*) FROM tournaments")
	assertInt(t, db, 1, "SELECT count(*) FROM matches")
}

func assertPage(t *testing.T, client *http.Client, address string, status int, contains string) {
	t.Helper()
	resp, err := client.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != status || !strings.Contains(string(body), contains) {
		t.Fatalf("GET %s = %d; expected %d and %q", address, resp.StatusCode, status, contains)
	}
}
