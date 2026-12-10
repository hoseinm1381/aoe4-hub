package main

import (
	"net/url"
	"testing"
)

func TestTournamentRosterEditsAndGuards(t *testing.T) {
	db := testDatabase(t)
	if _, err := db.Exec(`INSERT INTO players(id,name,name_key,status) VALUES
		(1,'One','one','Active'),(2,'Two','two','Active'),(3,'Three','three','Zzz');
		INSERT INTO maps VALUES('arabia','Dry Arabia','Land','Active'),('gorge','Gorge','Land','active');
		INSERT INTO civs(name) VALUES('English');`); err != nil {
		t.Fatal(err)
	}
	a := &app{db: db}
	who := account{Name: "Admin", Role: "admin"}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	options := eventOptions{Group: "BO1", Playoff: "BO3", Size: 8}
	players := []entry{{1, "One", 1000}, {2, "Two", 1000}}
	plan, err := planMatches("league", options.Group, options.Playoff, options.Size, players)
	check(err)
	check(a.storeTournament("league", who, "Draft League", "league", options, plan, players))
	assertInt(t, db, 2, "SELECT count(*) FROM registrations WHERE tournament_id='league' AND decision='approved'")
	check(changeTournamentMaps(db, who, "league", selectedMapNames([]string{"Dry Arabia"})))
	var id string
	check(db.QueryRow("SELECT id FROM matches WHERE tournament_id='league'").Scan(&id))
	_, err = changeFixtureFormat(db, who, id, "BO3")
	check(err)
	check(changeRoster(db, who, "league", "add_player", url.Values{"player": {"3"}}))
	assertInt(t, db, 3, "SELECT count(*) FROM matches WHERE tournament_id='league'")
	assertInt(t, db, 1, "SELECT count(*) FROM matches WHERE tournament_id='league' AND format='BO3'")
	check(db.QueryRow("SELECT id FROM registrations WHERE tournament_id='league' AND player_id=3").Scan(&id))
	if err := changeRegistration(db, who, id, "removed", "wrong"); err == nil {
		t.Fatal("removal accepted a different confirmation name")
	}
	check(changeRegistration(db, who, id, "removed", "Three"))
	assertInt(t, db, 1, "SELECT count(*) FROM matches WHERE tournament_id='league'")
	assertInt(t, db, 1, "SELECT count(*) FROM players WHERE id=3 AND status='Zzz'")
	check(changeTournament(db, who, "league", "publish_bracket"))
	if err := changeRoster(db, who, "league", "add_player", url.Values{"player": {"3"}}); err == nil {
		t.Fatal("a published bracket accepted roster changes")
	}
	if err := changeTournament(db, who, "league", "delete_draft"); err == nil {
		t.Fatal("a published bracket could be deleted")
	}
	check(changeTournament(db, who, "league", "activate"))
	check(db.QueryRow("SELECT id FROM matches WHERE tournament_id='league'").Scan(&id))
	if err := saveResult(db, who, id, "report", resultReport{Score1: 2, Map: "Gorge"}); err == nil {
		t.Fatal("a result accepted a map outside the event pool")
	}
	check(saveResult(db, who, id, "report", resultReport{Score1: 2, Map: "Dry Arabia"}))

	check(a.storeTournament("custom", who, "One-time event", "custom", options, nil, players))
	check(changeTournament(db, who, "custom", "open_registration"))
	check(changeRoster(db, who, "custom", "create_player", url.Values{"player_name": {"Four"}, "world": {"1234"}}))
	check(changeTournament(db, who, "custom", "activate"))
	assertInt(t, db, 3, "SELECT count(*) FROM registrations WHERE tournament_id='custom' AND decision='approved'")
	assertInt(t, db, 0, "SELECT count(*) FROM matches WHERE tournament_id='custom'")
	if err := changeRoster(db, who, "custom", "add_player", url.Values{"player": {"3"}}); err == nil {
		t.Fatal("an active custom event accepted roster changes")
	}
	check(finishGroupEvent(db, who, "custom", "One", "Two"))
	check(a.storeTournament("mistake", who, "Delete me", "league", options, plan, players))
	check(changeTournament(db, who, "mistake", "delete_draft"))
	assertInt(t, db, 0, "SELECT count(*) FROM tournaments WHERE id='mistake'")
	assertInt(t, db, 4, "SELECT count(*) FROM players")
}
