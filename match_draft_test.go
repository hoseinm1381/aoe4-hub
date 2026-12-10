package main

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestBudgetDraftTracksInventoryAcrossMatches(t *testing.T) {
	db := testDatabase(t)
	if _, err := db.Exec(`INSERT INTO players(id,name,name_key) VALUES (1,'One','one'),(2,'Two','two'),(3,'Three','three');
		INSERT INTO tournaments(id,name,kind,status) VALUES('budget','Budget Tournament','league','active');
		INSERT INTO settings VALUES('budget_draft:budget','hekyr');
		INSERT INTO matches(id,tournament_id,stage,format,player1,player2,player1_id,player2_id) VALUES
		('first','budget','League A','BO1','One','Two',1,2),('second','budget','League A','BO1','One','Three',1,3);
		INSERT INTO civ_picks(player_id,player_name,seed,budget,spent,minimum,count,selection,created,tournament_id) VALUES
		(1,'One','Seed A',40,20,10,10,'{"English":1,"French":9}','','budget'),
		(2,'Two','Seed A',40,20,10,10,'{"English":10}','','budget'),
		(3,'Three','Seed A',40,20,10,10,'{"French":10}','','budget');`); err != nil {
		t.Fatal(err)
	}
	a, err := newApp(db, "", "")
	if err != nil {
		t.Fatal(err)
	}
	room := func(match string) draftRoom {
		t.Helper()
		r, err := loadDraftRoom(db, match, "")
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	move := func(match string, who int64, action, choice string) error {
		t.Helper()
		r, err := loadDraftRoom(db, match, "")
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		return a.updateDraftRoom(match, "", who, nil, action, choice, r.revision(), r.ID)
	}
	if err := move("first", 2, "ban", "Dry Arabia"); err == nil {
		t.Fatal("guest made the first ban")
	}
	if err := move("first", 1, "ban", "unknown map"); err == nil {
		t.Fatal("unlisted map was accepted")
	}
	draftMaps := func(match string, guest int64) {
		t.Helper()
		for i, who := range []int64{1, guest, guest, 1} {
			if err := move(match, who, "ban", budgetMaps[i]); err != nil {
				t.Fatal(err)
			}
		}
		r := room(match)
		if len(r.Bans) != 4 || r.Map == "" || roomHasBan(r, r.Map) {
			t.Fatalf("invalid map draft %#v", r)
		}
	}
	draftMaps("first", 2)
	draftMaps("second", 3)
	if err := move("first", 1, "pick", "English"); err != nil {
		t.Fatal(err)
	}
	other := makeMatchDraftView(room("first"), 2, true, matchState{ID: "first", Player1: "One", Player2: "Two"}, nil)
	if other.Picks[0].Name != "" || !other.Ready[0] {
		t.Fatal("an unrevealed opponent selection leaked")
	}
	if err := move("second", 1, "pick", "English"); err == nil {
		t.Fatal("the last copy was double-spent in a parallel match")
	}
	if err := move("first", 1, "undo", ""); err != nil {
		t.Fatal(err)
	}
	if err := move("first", 1, "pick", "English"); err != nil {
		t.Fatal(err)
	}
	if err := move("first", 2, "pick", "English"); err != nil {
		t.Fatal("independent copies must allow a mirror", err)
	}
	complete := room("first")
	if !complete.complete() {
		t.Fatal("both blind picks did not reveal")
	}
	if err := saveResult(db, account{Name: "One", Role: "player", Player: 1}, "first", "report",
		resultReport{Score1: 1, Civ1: "French", Map: "Not drawn"}); err != nil {
		t.Fatal(err)
	}
	if err := saveResult(db, account{Name: "Two", Role: "player", Player: 2}, "first", "confirm", resultReport{}); err != nil {
		t.Fatal(err)
	}
	var civ1, civ2, mapName string
	if err := db.QueryRow("SELECT civ1,civ2,map_name FROM matches WHERE id='first'").Scan(&civ1, &civ2, &mapName); err != nil {
		t.Fatal(err)
	}
	if civ1 != "English" || civ2 != "English" || mapName != complete.Map {
		t.Fatal("the score report did not use the draft outcome")
	}
	if err := resetMatchDraft(db, "first", "admin"); err == nil {
		t.Fatal("a settled match draft could release used copies")
	}
}

func roomHasBan(r draftRoom, name string) bool {
	for _, banned := range r.Bans {
		if banned == name {
			return true
		}
	}
	return false
}

func TestPracticeRoomUsesSeparateCaptainSeats(t *testing.T) {
	db := testDatabase(t)
	a, err := newApp(db, "", "")
	if err != nil {
		t.Fatal(err)
	}
	h := a.routes()
	create := requestForm(h, "/draft", url.Values{"mode": {"shared"}}, nil)
	if create.Code != http.StatusSeeOther || len(create.Result().Cookies()) != 1 {
		t.Fatal("practice room could not be created")
	}
	path := create.Header().Get("Location")
	viewer := httptest.NewRecorder()
	h.ServeHTTP(viewer, httptest.NewRequest(http.MethodGet, path, nil))
	if viewer.Code != http.StatusOK || !strings.Contains(viewer.Body.String(), "Join as guest") ||
		len(viewer.Result().Cookies()) != 0 {
		t.Fatal("anonymous visitors should be offered the empty guest seat")
	}
	join := requestForm(h, path, url.Values{"action": {"join"}}, nil)
	if join.Code != http.StatusSeeOther || len(join.Result().Cookies()) != 1 {
		t.Fatal("guest could not join")
	}
	spectator := requestForm(h, path, url.Values{"action": {"join"}}, nil)
	if spectator.Code != http.StatusForbidden {
		t.Fatal("a third person joined a full practice room")
	}
}
