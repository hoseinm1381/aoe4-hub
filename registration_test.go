package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestLegacyPINRestoresPlayerAndRequiresPasswordChange(t *testing.T) {
	db := testDatabase(t)
	if _, err := db.Exec(`INSERT INTO players(id,world_id,name,name_key,status)
		VALUES(1,'42','Réturning Player','réturningplayer','Zzz'),(2,'43','Existing Player','existingplayer','Active')`); err != nil {
		t.Fatal(err)
	}
	if err := setAccount(db, "Other Username", "existing-password-123", "43", false); err != nil {
		t.Fatal(err)
	}
	const pin = "1478"
	sheet := sourceSheet{
		Name: "Players",
		Rows: []sourceRow{
			{Cells: []string{"player_name", "aoe4_world_id", "web_pin"}},
			{Cells: []string{"Réturning Player", "42", pin + ".00"}, NumericCells: map[int]bool{2: true}},
			{Cells: []string{"Existing Player", "43", "0042.0"}},
		},
	}
	rows := sheet.records("player_name")
	if rows[0]["web_pin"] != pin || rows[1]["web_pin"] != "0042.0" {
		t.Fatal("numeric PINs should match Apps Script while text PINs retain their original format")
	}
	var payload bytes.Buffer
	if err := writeLegacyAccess(rows, &payload); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(payload.String(), pin) {
		t.Fatal("export exposed the original PIN")
	}
	restore := func(wantRestored, wantExisting int) {
		t.Helper()
		report, err := restoreLegacyAccess(db, bytes.NewReader(payload.Bytes()))
		if err != nil || report.Restored != wantRestored || report.Existing != wantExisting {
			t.Fatalf("restore = %+v, %v", report, err)
		}
	}
	restore(1, 1)
	restore(0, 2)
	app, err := newApp(db, "", "")
	if err != nil {
		t.Fatal(err)
	}
	handler := app.routes()
	form := url.Values{"user": {" RÉTURNING PLAYER "}, "password": {" " + pin + " "}}
	login := requestForm(handler, "/login", form, nil)
	if login.Code != http.StatusSeeOther || login.Header().Get("Location") != "/password" {
		t.Fatalf("PIN login: %d, %s", login.Code, login.Header().Get("Location"))
	}
	cookie := login.Result().Cookies()[0]
	req := httptest.NewRequest(http.MethodGet, "/player", nil)
	req.AddCookie(cookie)
	player := httptest.NewRecorder()
	handler.ServeHTTP(player, req)
	if player.Header().Get("Location") != "/password" {
		t.Fatal("player accessed dashboard before changing PIN")
	}
	const password = "my-new-password-6789"
	rotated := requestForm(handler, "/password", url.Values{
		"old_password": {pin}, "new_password": {password}, "confirm_password": {password},
	}, cookie)
	if rotated.Code != http.StatusSeeOther {
		t.Fatalf("PIN change: %d", rotated.Code)
	}
	if _, err := db.Exec(`INSERT INTO settings(key,value) VALUES ('registration_window','test-roster');
		INSERT INTO registrations(player_id,player_name,world_id,telegram,kind,created,decision,signup_window)
		VALUES(1,'Réturning Player','42','','Returning','','approved','test-roster');`); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodGet, "/register", nil)
	req.AddCookie(rotated.Result().Cookies()[0])
	signup := httptest.NewRecorder()
	handler.ServeHTTP(signup, req)
	if signup.Code != http.StatusOK || !strings.Contains(signup.Body.String(), "already registered and approved") ||
		strings.Contains(signup.Body.String(), `action="/register"`) {
		t.Fatal("the approved player should see their status without a duplicate signup form")
	}
	if failed := requestForm(handler, "/login", form, nil); failed.Code != http.StatusUnauthorized {
		t.Fatalf("old PIN still accepted: %d", failed.Code)
	}
	form.Set("password", password)
	if fresh := requestForm(handler, "/login", form, nil); fresh.Header().Get("Location") != "/player" {
		t.Fatalf("new password did not unlock dashboard: %d", fresh.Code)
	}
	assertInt(t, db, 0, "SELECT count(*) FROM accounts WHERE legacy_pin=1")
}

func TestGeneralRegistrationApprovesNewPlayerWithoutTournamentOrWorldID(t *testing.T) {
	db := testDatabase(t)
	admin := account{Name: "owner", Role: "admin"}
	if err := setAccount(db, "owner", "admin-test-password", "", false); err != nil {
		t.Fatal(err)
	}
	app, err := newApp(db, "", "")
	if err != nil {
		t.Fatal(err)
	}
	handler := app.routes()
	form := url.Values{
		"name": {"First Player"}, "telegram": {"https://t.me/firstplayer"}, "new_password": {"a-new-player-password"},
		"confirm_password": {"a-new-player-password"},
	}
	if closed := requestForm(handler, "/register", form, nil); closed.Code != http.StatusConflict {
		t.Fatalf("closed signup returned %d", closed.Code)
	}
	openAction := url.Values{"action": {"open_general"}}
	if anonymous := requestForm(handler, "/admin/registrations", openAction, nil); anonymous.Header().Get("Location") != "/admin/login" {
		t.Fatal("anonymous client could reach the registration switch")
	}
	adminLogin := requestForm(handler, "/admin/login", url.Values{"user": {"owner"}, "password": {"admin-test-password"}}, nil)
	if adminLogin.Code != http.StatusSeeOther || len(adminLogin.Result().Cookies()) == 0 {
		t.Fatal("test admin could not sign in")
	}
	adminCookie := adminLogin.Result().Cookies()[0]
	if opened := requestForm(handler, "/admin/registrations", openAction, adminCookie); opened.Code != http.StatusSeeOther {
		t.Fatalf("admin registration switch: %d", opened.Code)
	}
	target, err := currentSignup(db)
	if err != nil || target.ID != "" || target.Window == "" {
		t.Fatalf("general signup target: %+v, %v", target, err)
	}
	registrationPage := httptest.NewRecorder()
	handler.ServeHTTP(registrationPage, httptest.NewRequest(http.MethodGet, "/register", nil))
	if registrationPage.Code != http.StatusOK || !strings.Contains(registrationPage.Body.String(), target.key()) ||
		!strings.Contains(registrationPage.Body.String(), "Choose a password") {
		t.Fatal("public registration form did not render for the open window")
	}
	form.Set("signup_scope", target.key())
	if accepted := requestForm(handler, "/register", form, nil); accepted.Code != http.StatusSeeOther {
		t.Fatalf("registration: %d", accepted.Code)
	}
	if duplicate := requestForm(handler, "/register", form, nil); duplicate.Code != http.StatusConflict {
		t.Fatalf("duplicate signup: %d", duplicate.Code)
	}
	form.Set("name", "Second Player")
	form.Set("telegram", "@secondplayer")
	if second := requestForm(handler, "/register", form, nil); second.Code != http.StatusSeeOther {
		t.Fatalf("distinct signup without ID: %d", second.Code)
	}
	assertInt(t, db, 2, "SELECT count(*) FROM registrations WHERE tournament_id IS NULL AND decision='pending'")
	assertInt(t, db, 0, "SELECT count(*) FROM accounts WHERE role='player'")
	if err := changeSignup(db, admin, "close"); err != nil {
		t.Fatal(err)
	}
	if err := changeRegistration(db, admin, "1", "approved", ""); err != nil {
		t.Fatal(err)
	}
	if err := changeRegistration(db, admin, "2", "rejected", ""); err != nil {
		t.Fatal(err)
	}
	assertInt(t, db, 1, "SELECT count(*) FROM players WHERE world_id IS NULL AND status='Active'")
	assertInt(t, db, 0, "SELECT count(*) FROM registrations WHERE initial_hash<>''")
	login := requestForm(handler, "/login", url.Values{"user": {"First Player"}, "password": {"a-new-player-password"}}, nil)
	if login.Header().Get("Location") != "/player" {
		t.Fatalf("approved credentials failed: %d", login.Code)
	}
	roster, err := signupRoster(db, target)
	if err != nil || len(roster) != 1 || roster[0] != "First Player" {
		t.Fatalf("roster = %#v, %v", roster, err)
	}
	if err := changeSignup(db, admin, "open_general"); err != nil {
		t.Fatal(err)
	}
	if stale := requestForm(handler, "/register", form, nil); stale.Code != http.StatusConflict {
		t.Fatalf("stale form submitted to the new signup window: %d", stale.Code)
	}
}

func requestForm(handler http.Handler, path string, form url.Values, cookie *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	return recorder
}
