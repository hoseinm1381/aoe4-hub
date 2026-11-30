package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestReopenLegacyRosterAndSaveLineupHistory(t *testing.T) {
	db := testDatabase(t)
	if _, err := db.Exec(`INSERT INTO players(id,world_id,name,name_key) VALUES
		(1,'101','Returning One','returningone'),(2,'102','Returning Two','returningtwo'),(3,'103','Other','other');
		INSERT INTO registrations(player_id,player_name,world_id,telegram,kind,created,decision) VALUES
		(1,'Returning One','101','@returningone','Returning','2026-10-01','imported'),
		(1,'Returning One','101','@returningone','Returning','2026-10-02','imported'),
		(2,'Returning Two','102','@returningtwo','Returning','2026-10-02','imported');
		INSERT INTO tournaments(id,name,kind,status) VALUES('archive','Finished tournament','league','archived');
		INSERT INTO civs(name,cost,tier) VALUES('Mongols',1,'D'),('English',2,'C'),('Japanese',2,'C'),
		('French',2,'C'),('Delhi Sultanate',2,'C'),('Vikings',5,'S');`); err != nil {
		t.Fatal(err)
	}
	admin := account{Name: "owner", Role: "admin"}
	for range 2 {
		if count, err := reopenLegacyRegistration(db, admin); err != nil || count != 2 {
			t.Fatalf("reopened roster = %d, %v", count, err)
		}
	}
	assertInt(t, db, 3, "SELECT count(*) FROM registrations WHERE decision='imported'")
	assertInt(t, db, 1, "SELECT count(*) FROM tournaments WHERE status='archived'")
	target, err := currentSignup(db)
	if err != nil || target.ID != "" {
		t.Fatalf("unexpected scope: %+v, %v", target, err)
	}
	values := url.Values{
		"seed": {"Seed A"}, "draft_scope": {target.key()}, "civ[Mongols]": {"1"},
		"civ[English]": {"1"}, "civ[Japanese]": {"1"}, "civ[French]": {"1"}, "civ[Delhi Sultanate]": {"1"},
	}
	for range 2 {
		if err := saveOfficialDraft(db, 1, values); err != nil {
			t.Fatal(err)
		}
	}
	assertInt(t, db, 1, "SELECT count(*) FROM civ_picks WHERE signup_window='legacy-registration' AND spent=9")
	values.Set("civ[Delhi Sultanate]", "0")
	values.Set("civ[Vikings]", "1")
	mustFail := func(player int64, status int) {
		t.Helper()
		var failure draftError
		if err := saveOfficialDraft(db, player, values); !errors.As(err, &failure) || failure.status != status {
			t.Fatalf("expected status %d, got %v", status, err)
		}
	}
	mustFail(1, http.StatusBadRequest)
	mustFail(3, http.StatusForbidden)
	if err := updateDraftConfig(db, admin, url.Values{"Seed A": {"12"}, "Seed B": {"15"}, "Seed C": {"20"}}); err != nil {
		t.Fatal(err)
	}
	if err := saveOfficialDraft(db, 1, values); err != nil {
		t.Fatal(err)
	}
	assertInt(t, db, 1, "SELECT count(*) FROM civ_picks WHERE spent=12")
	assertInt(t, db, 2, "SELECT count(*) FROM civ_picks")
	values.Add("civ[Mongols]", "1")
	mustFail(1, http.StatusBadRequest)
	values.Set("civ[Mongols]", "1")
	values.Set("civ[Unknown]", "1")
	mustFail(1, http.StatusBadRequest)
	if err := changeSignup(db, admin, "close"); err != nil {
		t.Fatal(err)
	}
	mustFail(1, http.StatusConflict)
	if err := changeSignup(db, admin, "reopen_general"); err != nil {
		t.Fatal(err)
	}
	reopened, err := currentSignup(db)
	if err != nil || reopened.key() != target.key() {
		t.Fatalf("previous window not preserved: %+v, %v", reopened, err)
	}
}

func TestPersianSelectionPersistsAndStatisticsUseTournamentMatches(t *testing.T) {
	db := testDatabase(t)
	if _, err := db.Exec(`INSERT INTO tournaments(id,name,kind,status,winner) VALUES
		('first','First event','league','archived','One'),('second','Second event','league','archived','Two');
		INSERT INTO matches(id,tournament_id,stage,format,player1,player2,winner,map_name,civ1,civ2)
		VALUES('m1','first','Final','BO1','One','Two','One','Dry Arabia','Mongols','English'),
		('m2','second','Final','BO1','One','Two','Two','Lipany','French','Japanese'),
		('m3','first','Final','BO1','One','Two','Unplayed','Hidden Valley','Vikings','Chinese');`); err != nil {
		t.Fatal(err)
	}
	app, err := newApp(db, "", "")
	if err != nil {
		t.Fatal(err)
	}
	handler := app.routes()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/stats?lang=fa&event=first", nil))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `lang="fa" dir="rtl"`) ||
		!strings.Contains(body, "آمار مسابقات") || !strings.Contains(body, "Dry Arabia") ||
		strings.Contains(body, "Lipany") || strings.Contains(body, "Hidden Valley") {
		t.Fatal("Persian markup or tournament filter failed")
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != "aoe4_language" {
		t.Fatal("language preference was not set")
	}
	req := httptest.NewRequest(http.MethodGet, "/leaderboard", nil)
	req.AddCookie(cookies[0])
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "رتبه‌بندی مسابقات کاستوم") {
		t.Fatal("language preference did not persist")
	}
}
