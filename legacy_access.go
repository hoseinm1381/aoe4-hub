package main

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
)

type legacyAccess struct {
	Name    string `json:"name"`
	WorldID string `json:"world_id,omitempty"`
	Hash    string `json:"hash"`
}

type accessRestoreReport struct {
	Restored      int `json:"restored"`
	Existing      int `json:"existing"`
	Unmatched     int `json:"unmatched"`
	Blocked       int `json:"blocked"`
	UsernameInUse int `json:"username_in_use"`
}

// The input workbook stays local. Only salted password verifiers are exported.
func prepareLegacyAccess(workbook string, out io.Writer) error {
	sheets, _, err := workbookData(workbook)
	if err != nil {
		return err
	}
	for _, sheet := range sheets {
		if strings.EqualFold(sheet.Name, "players") {
			return writeLegacyAccess(sheet.records("player_name"), out)
		}
	}
	return errors.New("the export has no players sheet")
}

func writeLegacyAccess(players []sourceRecord, out io.Writer) error {
	var records []legacyAccess
	seen := map[string]bool{}
	for _, row := range players {
		name, pin, world := row["player_name"], strings.TrimSpace(row["web_pin"]), row["aoe4_world_id"]
		if pin == "" || pin == "[removed]" {
			continue
		}
		if len(pin) < 4 || len(pin) > 128 || strings.ContainsFunc(pin, unicode.IsControl) {
			return errors.New("the export contains an invalid player PIN")
		}
		key := nameKey(name)
		if key == "" || len(name) > 100 || seen[key] {
			return errors.New("the export contains duplicate or invalid player names")
		}
		seen[key] = true
		records = append(records, legacyAccess{Name: name, WorldID: world, Hash: saltedPassword(pin, newToken(18))})
	}
	if len(records) == 0 {
		return errors.New("no player PINs were present in the export")
	}
	return json.NewEncoder(out).Encode(records)
}

func restoreLegacyAccess(db *sql.DB, source io.Reader) (accessRestoreReport, error) {
	var report accessRestoreReport
	var records []legacyAccess
	decoder := json.NewDecoder(io.LimitReader(source, 2<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&records); err != nil || len(records) == 0 || len(records) > 10000 {
		return report, errors.New("invalid legacy access export")
	}
	var rest any
	if decoder.Decode(&rest) != io.EOF {
		return report, errors.New("unexpected data after legacy access export")
	}
	tx, err := db.Begin()
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	seen := make(map[string]bool, len(records))
	for i, record := range records {
		key := nameKey(record.Name)
		if key == "" || len(record.Name) > 100 || seen[key] || !validLegacyHash(record.Hash) {
			return report, fmt.Errorf("invalid legacy access record %d", i+1)
		}
		seen[key] = true
		var id int64
		var displayName, status string
		var hasAccount bool
		err = tx.QueryRow(`SELECT p.id,p.name,p.status,EXISTS(SELECT 1 FROM accounts WHERE player_id=p.id)
			FROM players p WHERE p.name_key=? AND (?='' OR p.world_id=? OR p.world_id IS NULL)`, key, record.WorldID, record.WorldID).
			Scan(&id, &displayName, &status, &hasAccount)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			report.Unmatched++
			continue
		case err != nil:
			return report, err
		case hasAccount:
			report.Existing++
			continue
		case strings.EqualFold(status, "banned") || strings.EqualFold(status, "inactive"):
			report.Blocked++
			continue
		}
		result, err := tx.Exec(`INSERT INTO accounts(username,password_hash,role,player_id,must_change,legacy_pin)
			VALUES(?,?,'player',?,1,1) ON CONFLICT(username) DO NOTHING`, displayName, record.Hash, id)
		if err != nil {
			return report, err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return report, err
		}
		report.Restored += int(count)
		report.UsernameInUse += 1 - int(count)
	}
	if report.Restored != 0 {
		if err := audit(tx, "migration", "restore_legacy_access", "players", fmt.Sprintf("%d accounts", report.Restored)); err != nil {
			return report, err
		}
	}
	return report, tx.Commit()
}

func validLegacyHash(hash string) bool {
	salt, digest, ok := strings.Cut(hash, "$")
	if !ok {
		return false
	}
	decode := base64.RawURLEncoding.DecodeString
	saltBytes, saltErr := decode(salt)
	digestBytes, digestErr := decode(digest)
	return saltErr == nil && digestErr == nil && len(saltBytes) == 18 && len(digestBytes) == 32
}
