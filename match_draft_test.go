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
		readyOfficialDraft(t, a, match, 1, guest)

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
	if other.Picks[0].Name != "" || !other.PickLocked[0] {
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
	if _, err := db.Exec("INSERT INTO civs(name) VALUES('English'),('French')"); err != nil {
		t.Fatal(err)
	}
	admin := account{Name: "Admin", Role: "admin"}
	if err := saveResult(db, admin, "first", "report", resultReport{
		Score2: 1, Civ1: "French", Civ2: "English", Map: complete.Map,
	}); err != nil {
		t.Fatal(err)
	}
	cards, err := lineupCards(db, "budget", 1)
	if err != nil || len(cards) != 2 || cards[0].Name != "English" || cards[0].Remaining != 1 ||
		cards[1].Name != "French" || cards[1].Remaining != 8 {
		t.Fatalf("admin correction did not transfer the used copy: %#v %v", cards, err)
	}
	if err := move("second", 1, "pick", "English"); err != nil {
		t.Fatal("the released copy could not be drafted", err)
	}
	if err := saveResult(db, admin, "first", "reset", resultReport{}); err == nil {
		t.Fatal("reopening restored a draft reservation for a copy already used in another match")
	}
	if err := saveResult(db, admin, "first", "reset_match", resultReport{}); err != nil {
		t.Fatal("administrator could not clear the result and its draft together", err)
	}
	assertInt(t, db, 1, "SELECT count(*) FROM matches WHERE id='first' AND status='pending' AND winner='' AND civ1='' AND civ2=''")
	assertInt(t, db, 0, "SELECT count(*) FROM draft_rooms WHERE match_id='first'")
	assertInt(t, db, 1, "SELECT count(*) FROM draft_moves WHERE phase='civ' AND choice='English'")
	assertInt(t, db, 0, "SELECT sum(matches_played) FROM players")
}

func roomHasBan(r draftRoom, name string) bool {
	for _, banned := range r.Bans {
		if banned == name {
			return true
		}
	}
	return false
}

func TestOfficialDraftResetRequiresTheOtherCaptain(t *testing.T) {
	db := testDatabase(t)
	if _, err := db.Exec(`INSERT INTO players(id,name,name_key) VALUES (1,'One','one'),(2,'Two','two'),(3,'Three','three');
		INSERT INTO tournaments(id,name,kind,status) VALUES('budget','Budget Tournament','league','active');
		INSERT INTO settings VALUES('budget_draft:budget','hekyr');
		INSERT INTO matches(id,tournament_id,stage,format,player1,player2,player1_id,player2_id)
		VALUES('first','budget','League A','BO1','One','Two',1,2);`); err != nil {
		t.Fatal(err)
	}
	a, err := newApp(db, "", "")
	if err != nil {
		t.Fatal(err)
	}
	move := func(actor int64, action, choice, revision string) error {
		return a.updateDraftRoom("first", "", actor, nil, action, choice, revision, "")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	readyOfficialDraft(t, a, "first", 1, 2)
	before, err := loadDraftRoom(db, "first", "")
	must(err)
	must(move(1, "ban", "Dry Arabia", before.revision()))
	one, err := loadDraftRoom(db, "first", "")
	must(err)
	must(move(1, "request_reset", "", one.revision()))
	for _, player := range []int64{1, 2, 3} {
		p := page{Account: account{Player: player}}
		must(a.loadDraftResetNotices(httptest.NewRequest(http.MethodGet, "/player", nil), &p))
		if player == 2 {
			if len(p.Dashboard.DraftResets) != 1 || p.Dashboard.DraftResets[0] != (draftResetNotice{
				URL: "/match/first/draft#draft-reset", Opponent: "One", Tournament: "Budget Tournament",
			}) {
				t.Fatalf("recipient should get the match link: %+v", p.Dashboard.DraftResets)
			}
		} else if len(p.Dashboard.DraftResets) != 0 {
			t.Fatalf("player %d saw a notice for someone else", player)
		}
	}
	assertInt(t, db, 1, "SELECT count(*) FROM draft_moves WHERE phase='ban'")
	if move(1, "approve_reset", "", one.revision()) == nil || move(3, "approve_reset", "", one.revision()) == nil {
		t.Fatal("a requester or outsider approved their own reset")
	}
	must(move(2, "ban", "Gorge", one.revision()))
	if move(2, "approve_reset", "", one.revision()) == nil {
		t.Fatal("a vote issued before the board changed reset it")
	}
	two, err := loadDraftRoom(db, "first", "")
	must(err)
	if two.ResetBy != 0 {
		t.Fatal("the latest draft move did not cancel the old vote")
	}
	must(move(1, "request_reset", "", two.revision()))
	must(move(2, "approve_reset", "", two.revision()))
	assertInt(t, db, 0, "SELECT count(*) FROM draft_rooms")
	assertInt(t, db, 0, "SELECT count(*) FROM draft_moves")
	assertInt(t, db, 1, "SELECT count(*) FROM matches WHERE id='first' AND status='pending'")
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
	read := func() draftRoom {
		t.Helper()
		room, err := loadDraftRoom(db, "", path[strings.LastIndex(path, "/")+1:])
		if err != nil {
			t.Fatal(err)
		}
		return room
	}
	room := read()
	if room.Deadline != 0 || room.started() {
		t.Fatal("joining started the draft", room)
	}
	hostReady := requestForm(h, path, url.Values{"action": {"ready"}, "room": {room.ID}}, create.Result().Cookies()[0])
	if hostReady.Code != http.StatusSeeOther || read().Deadline != 0 {
		t.Fatal("one Ready started the clock", hostReady.Code)
	}
	guestReady := requestForm(h, path, url.Values{"action": {"ready"}, "room": {room.ID}}, join.Result().Cookies()[0])
	if guestReady.Code != http.StatusSeeOther || read().Deadline == 0 {
		t.Fatal("two Ready actions did not start the clock", guestReady.Code)
	}
}

func TestOfficialDraftSharesOneLinkAndHidesPrivatePicks(t *testing.T) {
	db := testDatabase(t)
	if _, err := db.Exec(`INSERT INTO players(id,name,name_key) VALUES (1,'First Captain','firstcaptain'),(2,'Second Captain','secondcaptain'),(3,'Observer','observer');
		INSERT INTO tournaments(id,name,kind,status) VALUES('budget','Budget Tournament','league','active');
		INSERT INTO settings VALUES('budget_draft:budget','hekyr');
		INSERT INTO matches(id,tournament_id,stage,format,player1,player2,player1_id,player2_id) VALUES
		('first','budget','League A','BO1','First Captain','Second Captain',1,2);
		INSERT INTO draft_rooms(id,match_id,selected_map,created_at) VALUES('room','first','Gorge',0);
		INSERT INTO draft_moves VALUES('room','civ',1,1,1,'English');
        INSERT INTO civ_picks(player_id,player_name,seed,budget,spent,minimum,count,selection,created,tournament_id)
        VALUES(2,'Second Captain','Seed A',10,10,1,1,'{"French":1}','','budget');`); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Observer", "First Captain", "Second Captain"} {
		if err := setAccount(db, name, "synthetic-password", name, false); err != nil {
			t.Fatal(err)
		}
	}
	a, err := newApp(db, "", "")
	if err != nil {
		t.Fatal(err)
	}
	h := a.routes()
	const watch = "/match/first/draft"
	unauth := httptest.NewRecorder()
	h.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, watch, nil))
	if unauth.Code != http.StatusOK || !strings.Contains(unauth.Body.String(), "Observer · read only") ||
		!strings.Contains(unauth.Body.String(), "/login?next=%2Fmatch%2Ffirst%2Fdraft") || strings.Contains(unauth.Body.String(), "English") {
		t.Fatal("an anonymous observer should see the board and sign-in link without seeing the private pick")
	}
	legacy := httptest.NewRecorder()
	h.ServeHTTP(legacy, httptest.NewRequest(http.MethodGet, "/player/match/first/draft?lang=fa", nil))
	if legacy.Code != http.StatusSeeOther || legacy.Header().Get("Location") != watch+"?lang=fa" {
		t.Fatal("the legacy player link should redirect to the shared link")
	}
	signin := requestForm(h, "/login", url.Values{"user": {"Observer"}, "password": {"synthetic-password"}, "next": {watch}}, nil)
	if signin.Code != http.StatusSeeOther || signin.Header().Get("Location") != watch {
		t.Fatal("observer did not return to the draft after sign-in")
	}
	cookie := signin.Result().Cookies()[0]
	fragment := func(etag string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, watch+"?live=1", nil)
		req.AddCookie(cookie)
		req.Header.Set("If-None-Match", etag)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	first := fragment("")
	body := first.Body.String()
	if first.Code != http.StatusOK || !strings.Contains(body, "First Captain") || !strings.Contains(body, "Second Captain") ||
		!strings.Contains(body, "Observer · read only") || !strings.Contains(body, "Locked in") ||
		strings.Contains(body, "English") || strings.Contains(body, "method=\"post\"") {
		t.Fatal("the read-only live fragment exposed private state or hid the participants")
	}
	etag := first.Header().Get("ETag")
	if etag == "" || fragment(etag).Code != http.StatusNotModified {
		t.Fatal("unchanged fragments should not replace the board")
	}
	somePick := url.Values{"action": {"pick"}, "room": {"room"}, "choice": {"French"}}
	for _, viewer := range []*http.Cookie{nil, cookie} {
		if response := requestForm(h, watch, somePick, viewer); response.Code != http.StatusForbidden {
			t.Fatal("a viewer submitted a captain action")
		}
	}
	captainCookie := func(name string) *http.Cookie {
		t.Helper()
		signed := requestForm(h, "/login", url.Values{"user": {name}, "password": {"synthetic-password"}, "next": {watch}}, nil)
		if signed.Code != http.StatusSeeOther || signed.Header().Get("Location") != watch {
			t.Fatalf("%s could not return to the shared link after signing in", name)
		}
		return signed.Result().Cookies()[0]
	}
	for _, captain := range []string{"First Captain", "Second Captain"} {
		req := httptest.NewRequest(http.MethodGet, watch+"?live=1", nil)
		req.AddCookie(captainCookie(captain))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `action="`+watch+`"`) ||
			strings.Contains(rec.Body.String(), "Observer · read only") {
			t.Fatalf("%s should be able to act from the shared URL", captain)
		}
		if captain == "Second Captain" && strings.Contains(rec.Body.String(), "English") {
			t.Fatal("the other captain's pick was visible before reveal")
		}
	}
	secondPick := requestForm(h, watch, somePick, captainCookie("Second Captain"))
	if secondPick.Code != http.StatusSeeOther || secondPick.Header().Get("Location") != watch {
		t.Fatal("the second captain could not submit their pick using the shared link")
	}
	last := fragment(etag)
	if last.Code != http.StatusOK || !strings.Contains(last.Body.String(), "English") || !strings.Contains(last.Body.String(), "French") {
		t.Fatal("the observer did not receive the reveal")
	}
}

func TestDashboardSeparatesAndPaginatesArchive(t *testing.T) {
	db := testDatabase(t)
	if _, err := db.Exec(`INSERT INTO players(id,name,name_key) VALUES (1,'One','one'),(2,'Two','two');
		INSERT INTO tournaments(id,name,kind,status) VALUES('current','Current League','league','active'),
		('past','Past League','league','archived'),('unpublished','Unpublished','league','draft');
		INSERT INTO matches(id,tournament_id,stage,format,player1,player2,player1_id,player2_id,status) VALUES
		('current','current','League A','BO1','One','Two',1,2,'pending'),
		('complete','current','League A','BO1','One','Two',1,2,'settled'),
		('hidden','unpublished','League A','BO1','One','Two',1,2,'pending');
		UPDATE matches SET score1=1,winner='One' WHERE id='complete';
		WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<22)
		INSERT INTO matches(id,tournament_id,stage,format,player1,player2,player1_id,player2_id,status)
		SELECT 'old-'||n,'past','League A','BO1','One','Two',1,2,'archived' FROM seq;`); err != nil {
		t.Fatal(err)
	}
	a := &app{db: db}
	p := page{Account: account{Player: 1}}
	items, err := a.dashboardMatches(&p, "")
	if err != nil || len(items) != 2 || items[0].ID != "current" || items[1].ID != "complete" || p.ArchiveMatches != 22 ||
		presentMatch(items[1], p.Account).DisplayStatus != "Played" {
		t.Fatalf("unexpected current matches or totals: %v %v", items, err)
	}
	p.ShowArchive = true
	items, err = a.dashboardMatches(&p, "999")
	if err != nil || len(items) != 2 || p.ArchivePage != 2 || p.ArchivePrevious != 1 || p.ArchiveNext != 0 ||
		items[len(items)-1].ID != "old-1" {
		t.Fatalf("unexpected paginated archive: %v %v", items, err)
	}
}

func TestTimedOfficialDraft(t *testing.T) {
	db := testDatabase(t)
	if _, err := db.Exec(`INSERT INTO players(id,name,name_key) VALUES(1,'One','one'),(2,'Two','two');
 INSERT INTO tournaments(id,name,kind,status) VALUES('budget','Budget','league','active');
 INSERT INTO settings VALUES('budget_draft:budget','hekyr');
 INSERT INTO matches(id,tournament_id,stage,format,player1,player2,player1_id,player2_id) VALUES('first','budget','League','BO1','One','Two',1,2);
 INSERT INTO civ_picks(player_id,player_name,seed,budget,spent,minimum,count,selection,created,tournament_id) VALUES
 (1,'One','Seed A',10,10,1,1,'{"English":1}','','budget'),(2,'Two','Seed A',10,10,1,1,'{"French":1}','','budget');`); err != nil {
		t.Fatal(err)
	}
	a := app{db: db}
	if err := a.updateDraftRoom("first", "", 1, nil, "ready", "", "", ""); err != nil {
		t.Fatal(err)
	}
	waiting, err := loadDraftRoom(db, "first", "")
	if err != nil || waiting.started() || waiting.Deadline != 0 || waiting.LobbyReady != [2]bool{true, false} {
		t.Fatal(waiting, err)
	}
	if err := a.updateDraftRoom("first", "", 1, nil, "ban", budgetMaps[0], waiting.revision(), waiting.ID); err == nil {
		t.Fatal("one captain bypassed the lobby")
	}
	if err := a.updateDraftRoom("first", "", 2, nil, "ready", "", "", waiting.ID); err != nil {
		t.Fatal(err)
	}
	room, err := loadDraftRoom(db, "first", "")
	if err != nil || room.Deadline == 0 {
		t.Fatal(room, err)
	}
	for range 4 {
		if _, err = db.Exec("UPDATE draft_clocks SET deadline=1 WHERE room_id=?", room.ID); err != nil {
			t.Fatal(err)
		}
		if err = expireDraftTurn(db, room.ID); err != nil {
			t.Fatal(err)
		}
		if err = expireDraftTurn(db, room.ID); err != nil {
			t.Fatal(err)
		}
	}
	room, err = loadDraftRoom(db, "first", "")
	if err != nil || room.Map == "" || len(room.Bans) != 4 {
		t.Fatal(room, err)
	}
	seen := map[string]bool{room.Map: true}
	for _, n := range room.Bans {
		if seen[n] {
			t.Fatal("repeated map", n)
		}
		seen[n] = true
	}
	if err = a.updateDraftRoom("first", "", 1, nil, "pick", "English", room.revision(), room.ID); err != nil {
		t.Fatal(err)
	}
	pending, err := loadDraftRoom(db, "first", "")
	if err != nil || pending.Deadline != room.Deadline || pending.Civ[1] != "" {
		t.Fatal(pending, err)
	}
	if _, err = db.Exec("UPDATE draft_clocks SET deadline=1 WHERE room_id=?", room.ID); err != nil {
		t.Fatal(err)
	}
	if err = a.updateDraftRoom("first", "", 2, nil, "pick", "French", pending.revision(), room.ID); err == nil {
		t.Fatal("accepted late pick")
	}
	if err = expireDraftTurn(db, room.ID); err != nil {
		t.Fatal(err)
	}
	room, err = loadDraftRoom(db, "first", "")
	if err != nil || room.Civ != [2]string{"English", "French"} || room.Deadline != 0 {
		t.Fatal(room, err)
	}
}

func readyOfficialDraft(t *testing.T, a *app, match string, first, second int64) {
	t.Helper()
	for _, player := range []int64{first, second} {
		if err := a.updateDraftRoom(match, "", player, nil, "ready", "", "", ""); err != nil {
			t.Fatal(err)
		}
	}
}
