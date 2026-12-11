package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestPlayerDashboardSectionsArePersonal(t *testing.T) {
	db := testDatabase(t)
	if _, err := db.Exec(`INSERT INTO players(id,name,name_key) VALUES (1,'One','one'),(2,'Two','two'),(3,'Three','three');
		INSERT INTO tournaments(id,name,kind,status) VALUES ('current','Current League','league','active'),('past','Past League','league','archived');
		INSERT INTO matches(id,tournament_id,stage,format,player1,player2,player1_id,player2_id,status,score1,winner,civ1,map_name) VALUES
		('next','current','League A','BO1','One','Two',1,2,'pending',0,'','',''),
		('played','current','League A','BO1','One','Two',1,2,'settled',1,'One','English','Dry Arabia'),
		('other','current','League A','BO1','Two','Three',2,3,'pending',0,'','',''),
		('old','past','League A','BO1','One','Three',1,3,'archived',1,'One','English','Gorge');
		INSERT INTO civ_picks(player_id,player_name,seed,budget,spent,minimum,count,selection,created,tournament_id) VALUES
		(1,'One','Seed A',20,8,1,1,'{"English":1}','','current'),(2,'Two','Unaffiliated seed',20,8,1,1,'{"French":1}','','current');`); err != nil {
		t.Fatal(err)
	}
	if err := setAccount(db, "One", "synthetic-password", "One", false); err != nil {
		t.Fatal(err)
	}
	a, err := newApp(db, "", "")
	if err != nil {
		t.Fatal(err)
	}
	h := a.routes()
	signin := requestForm(h, "/login", url.Values{"user": {"One"}, "password": {"synthetic-password"}}, nil)
	if signin.Code != http.StatusSeeOther || len(signin.Result().Cookies()) == 0 {
		t.Fatal("player could not sign in")
	}
	cookie := signin.Result().Cookies()[0]
	fetch := func(path string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s returned %d or allowed shared caching", path, rec.Code)
		}
		return rec.Body.String()
	}
	for _, check := range []struct{ path, want, omit string }{
		{"/player", "Upcoming matches", "match-other"},
		{"/player?view=matches", `id="match-played"`, `id="match-other"`},
		{"/player?result=next", `class="match-result-editor" open`, `id="match-old"`},
		{"/player?view=archive", `id="match-old"`, `id="match-played"`},
		{"/player?view=stats", "Dry Arabia", "Unaffiliated seed"},
		{"/player?view=lineups", "Seed A", "Unaffiliated seed"},
	} {
		body := fetch(check.path)
		if !strings.Contains(body, check.want) || strings.Contains(body, check.omit) {
			t.Errorf("%s expects %q and excludes %q", check.path, check.want, check.omit)
		}
	}
	if !strings.Contains(fetch("/player"), "Skip for now") {
		t.Fatal("account was not offered the optional identifier")
	}
	skip := requestForm(h, "/player/profile", url.Values{"action": {"skip"}, "prompt": {"1"}}, cookie)
	if skip.Code != http.StatusSeeOther || strings.Contains(fetch("/player"), "Skip for now") {
		t.Fatal("skipping did not dismiss the prompt")
	}
	save := requestForm(h, "/player/profile", url.Values{"action": {"save"}, "dorham_id": {"@Test_One"}}, cookie)
	if save.Code != http.StatusSeeOther || !strings.Contains(fetch("/player?view=profile"), `value="test_one"`) {
		t.Fatal("the optional identifier was not saved to the player's profile")
	}
	requestForm(h, "/player/profile", url.Values{"action": {"skip"}, "prompt": {"1"}}, cookie)
	if !strings.Contains(fetch("/player?view=profile"), `value="test_one"`) {
		t.Fatal("an old skip form erased a saved profile")
	}
}
