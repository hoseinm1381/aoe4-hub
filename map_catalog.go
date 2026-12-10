package main

import (
	"database/sql"
	"errors"
	"net/url"
	"slices"
	"strings"
)

type mapRecord struct {
	ID, Name, Category, Status string
}

func (m mapRecord) Available() bool {
	status := strings.TrimSpace(m.Status)
	// Imported maps without a status were selectable before the catalog editor.
	return status == "" || strings.EqualFold(status, "active")
}

type mapChoice struct {
	Name     string
	Selected bool
}

func listMapCatalog(q draftDB) ([]mapRecord, error) {
	rows, err := q.Query("SELECT id,name,kind,status FROM maps ORDER BY name,id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var maps []mapRecord
	for rows.Next() {
		var m mapRecord
		if err := rows.Scan(&m.ID, &m.Name, &m.Category, &m.Status); err != nil {
			return nil, err
		}
		maps = append(maps, m)
	}
	return maps, rows.Err()
}

func selectedMapNames(names []string) map[string]bool {
	selected := make(map[string]bool, len(names))
	for _, name := range names {
		selected[name] = true
	}
	return selected
}

func mapChoices(catalog []mapRecord, current []string) []mapChoice {
	choices := make(map[string]bool)
	for _, m := range catalog {
		if m.Available() {
			choices[m.Name] = false
		}
	}
	for _, name := range current {
		choices[name] = true
	}
	var result []mapChoice
	for name, selected := range choices {
		result = append(result, mapChoice{name, selected})
	}
	slices.SortFunc(result, func(a, b mapChoice) int { return strings.Compare(a.Name, b.Name) })
	return result
}

func validateMapNames(catalog []mapRecord, selected map[string]bool, current []string) ([]string, error) {
	var names []string
	for _, m := range mapChoices(catalog, current) {
		if selected[m.Name] {
			names = append(names, m.Name)
		}
	}
	if len(names) != len(selected) {
		return nil, errors.New("Choose maps from the tournament map list.")
	}
	return names, nil
}

func changeTournamentMaps(db *sql.DB, who account, id string, selected map[string]bool) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, options, err := editableRoster(tx, id)
	if err != nil {
		return err
	}
	catalog, err := listMapCatalog(tx)
	if err != nil {
		return err
	}
	maps, err := validateMapNames(catalog, selected, options.Maps)
	if err != nil {
		return err
	}
	options.Maps = maps
	if _, err := tx.Exec("UPDATE tournaments SET metadata=? WHERE id=?", jsonText(options), id); err != nil {
		return err
	}
	if err := audit(tx, who.Name, "save_maps", id, jsonText(maps)); err != nil {
		return err
	}
	return tx.Commit()
}

func saveMapRecord(tx *sql.Tx, fields url.Values, name, action string) error {
	original, id := strings.TrimSpace(fields.Get("original_id")), strings.TrimSpace(fields.Get("id"))
	category, status := strings.TrimSpace(fields.Get("category")), strings.TrimSpace(fields.Get("status"))
	if id == "" || len(id) > 40 || category == "" || len(category) > 40 ||
		(!strings.EqualFold(status, "active") && !strings.EqualFold(status, "inactive")) {
		return errors.New("Enter a map ID and category, and select Active or Inactive.")
	}
	if action == "map" {
		_, err := tx.Exec("INSERT INTO maps(id,name,kind,status) VALUES(?,?,?,?)", id, name, category, strings.ToLower(status))
		return err
	}
	result, err := tx.Exec("UPDATE maps SET id=?,name=?,kind=?,status=? WHERE id=?", id, name, category, strings.ToLower(status), original)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		if err != nil {
			return err
		}
		return sql.ErrNoRows
	}
	return nil
}
