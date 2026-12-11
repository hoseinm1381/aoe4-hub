package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestOfflineResetNotification(t *testing.T) {
	db := testDatabase(t)
	_, err := db.Exec(`INSERT INTO players(id,name,name_key,telegram_chat_id) VALUES(1,'One','one','11111'),(2,'Two','two','22222');
 INSERT INTO tournaments(id,name,kind,status) VALUES('budget','Budget','league','active');
 INSERT INTO settings VALUES('budget_draft:budget','hekyr');
 INSERT INTO matches(id,tournament_id,stage,format,player1,player2,player1_id,player2_id) VALUES('fixture','budget','League','BO1','One','Two',1,2)`)
	if err != nil {
		t.Fatal(err)
	}
	a := app{db: db}
	readyOfficialDraft(t, &a, "fixture", 1, 2)
	room, err := loadDraftRoom(db, "fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	move := func(action string) {
		t.Helper()
		if err := a.updateDraftRoom("fixture", "", 1, nil, action, "", room.revision(), ""); err != nil {
			t.Fatal(err)
		}
	}
	a.presence.Store(int64(2), time.Now())
	move("request_reset")
	assertInt(t, db, 0, "SELECT count(*) FROM draft_notifications")
	move("cancel_reset")
	a.presence.Delete(int64(2))
	move("request_reset")
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var e relayEnvelope
		_ = json.NewDecoder(r.Body).Decode(&e)
		raw, _ := base64.RawURLEncoding.DecodeString(e.Payload)
		if e.Action != "draftResetDM" || string(raw) != `{"chat":"22222","match":"fixture"}` {
			t.Errorf("unexpected message %s %s", e.Action, raw)
		}
		calls++
		w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	for i := 0; i < 2; i++ {
		if err := a.deliverDraftDM(context.Background(), telegramRelay{endpoint: server.URL, secret: "test"}); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("expected one delivery; got %d", calls)
	}
	move("cancel_reset")
	assertInt(t, db, 0, "SELECT count(*) FROM draft_notifications")
}

func TestFirstReadyNotifiesOpponentEvenWhenOnline(t *testing.T) {
	db := testDatabase(t)
	if _, err := db.Exec(`INSERT INTO players(id,name,name_key,telegram_chat_id) VALUES(1,'One','one','11111'),(2,'Two','two','22222');
 INSERT INTO tournaments(id,name,kind,status) VALUES('budget','Budget','league','active');
 INSERT INTO settings VALUES('budget_draft:budget','hekyr');
 INSERT INTO matches(id,tournament_id,stage,format,player1,player2,player1_id,player2_id) VALUES('fixture','budget','League','BO1','One','Two',1,2)`); err != nil {
		t.Fatal(err)
	}
	a := app{db: db}
	a.presence.Store(int64(1), time.Now())
	// The guest can be the first player ready.
	for range 2 {
		if err := a.updateDraftRoom("fixture", "", 2, nil, "ready", "", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req relayEnvelope
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		raw, _ := base64.RawURLEncoding.DecodeString(req.Payload)
		if req.Action != "draftReadyDM" || string(raw) != `{"chat":"11111","match":"fixture"}` {
			t.Errorf("unexpected message: %s %s", req.Action, raw)
		}
		calls++
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	for range 2 {
		if err := a.deliverDraftDM(context.Background(), telegramRelay{endpoint: server.URL, secret: "test"}); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("expected one Telegram invite, got %d", calls)
	}
	if err := a.updateDraftRoom("fixture", "", 1, nil, "ready", "", "", ""); err != nil {
		t.Fatal(err)
	}
	assertInt(t, db, 0, "SELECT count(*) FROM draft_notifications")
}
