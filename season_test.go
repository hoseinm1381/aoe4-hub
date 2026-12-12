package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestWaitingCaptainLeaseCancelAndExpiry(t *testing.T) {
	db := testDatabase(t)
	if _, err := db.Exec(`INSERT INTO players(id,name,name_key,telegram_chat_id) VALUES(1,'One','one','11111'),(2,'Two','two','22222');
 INSERT INTO tournaments(id,name,kind,status) VALUES('budget','Budget','league','active');
 INSERT INTO settings VALUES('budget_draft:budget','hekyr');
 INSERT INTO matches(id,tournament_id,stage,format,player1,player2,player1_id,player2_id) VALUES('fixture','budget','League','BO1','One','Two',1,2)`); err != nil {
		t.Fatal(err)
	}
	a := app{db: db}
	move := func(side int64, action, id string) {
		t.Helper()
		if err := a.updateDraftRoom("fixture", "", side, nil, action, "", "", id); err != nil {
			t.Fatal(err)
		}
	}
	move(1, "ready", "")
	room, err := loadDraftRoom(db, "fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	move(2, "unready", room.ID)
	assertInt(t, db, 1, "SELECT count(*) FROM draft_wait WHERE side=1")
	move(1, "unready", room.ID)
	assertInt(t, db, 0, "SELECT count(*) FROM draft_readiness")
	assertInt(t, db, 0, "SELECT count(*) FROM draft_notifications")
	move(1, "ready", room.ID)
	assertInt(t, db, 0, "SELECT count(*) FROM draft_notifications")
	if _, err := db.Exec("UPDATE draft_wait SET expires=unixepoch()-1"); err != nil {
		t.Fatal(err)
	}
	move(2, "ready", room.ID)
	assertInt(t, db, 0, "SELECT count(*) FROM draft_clocks")
	assertInt(t, db, 1, "SELECT count(*) FROM draft_readiness WHERE side=2")
	move(1, "ready", room.ID)
	assertInt(t, db, 1, "SELECT count(*) FROM draft_clocks")
	assertInt(t, db, 0, "SELECT count(*) FROM draft_wait")
	if err := a.updateDraftRoom("fixture", "", 1, nil, "unready", "", "", room.ID); err == nil {
		t.Fatal("cancelled a running clock")
	}
}

func TestWorldDigitsAndReturn(t *testing.T) {
	for raw, want := range map[string]string{"2.5736481E7": "25736481", "1.23e+02": "123", "0.1E0": "0.1E0", "999999999999999999E8": "999999999999999999E8", "12345": "12345", "": "", "3e999999999": "3e999999999"} {
		if worldDigits(raw) != want {
			t.Errorf("%s became %s", raw, worldDigits(raw))
		}
	}
	for _, bad := range []string{"//example.com", "/register?next=//other", "/admin/", "/register/../player"} {
		if allowedLoginReturn(bad) != "" {
			t.Error(bad)
		}
	}
	if allowedLoginReturn("/register") != "/register" {
		t.Fatal("lost registration")
	}
}

func TestManagerSearchAndPages(t *testing.T) {
	db := testDatabase(t)
	if _, err := db.Exec(`INSERT INTO players(id,name,name_key,world_id,telegram_handle) VALUES(1,'One','one','2.5736481E7','@handle_test');
 INSERT INTO tournaments(id,name,kind,status) VALUES('a','Cup','league','active');
 WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM seq WHERE i<207)
 INSERT INTO matches(id,tournament_id,stage,format,player1,player2) SELECT 'm'||i,'a','League','BO1','One','Two' FROM seq`); err != nil {
		t.Fatal(err)
	}
	if err := setAccount(db, "owner", "synthetic-testing-secret", "", false); err != nil {
		t.Fatal(err)
	}
	a, err := newApp(db, "", "")
	if err != nil {
		t.Fatal(err)
	}
	h := a.routes()
	resp := requestForm(h, "/admin/login", url.Values{"user": {"owner"}, "password": {"synthetic-testing-secret"}}, nil)
	cookie := resp.Result().Cookies()[0]
	fetch := func(path string) string {
		req := httptest.NewRequest(http.MethodGet, "/admin/"+path, nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatal(path, rec.Code)
		}
		return rec.Body.String()
	}
	for _, q := range []string{"handle_test", "25736481"} {
		if !strings.Contains(fetch("players?q="+q), "25736481") {
			t.Fatal("cannot find player", q)
		}
	}
	first := fetch("matches")
	if strings.Count(first, "data-result-state=") != 25 || !strings.Contains(first, "page=2") {
		t.Fatal("manager page size")
	}
	last := fetch("matches?filter=active&page=9")
	if !strings.Contains(last, `id="match-m1"`) || strings.Count(last, "data-result-state=") != 7 {
		t.Fatal("truncated archive")
	}
}
