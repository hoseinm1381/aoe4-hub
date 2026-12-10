package main

import "strconv"

type predictionParticipant struct {
	Key, Name string
}

// Keep the site's participant key independent of the Telegram identifier.
func (a *app) loadPredictionHistory(p *page, selection string) error {
	rows, err := a.db.Query(`SELECT b.rowid,b.name FROM bettors b
		WHERE EXISTS(SELECT 1 FROM predictions p JOIN prediction_polls l ON l.id=p.poll_id
			WHERE p.bettor_id=b.id AND l.status NOT IN ('open','active'))
		ORDER BY b.name COLLATE NOCASE,b.rowid`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var item predictionParticipant
		var id int64
		if err := rows.Scan(&id, &item.Name); err != nil {
			return err
		}
		item.Key = strconv.FormatInt(id, 10)
		if item.Key == selection {
			p.Predictor = selection
		}
		p.Predictors = append(p.Predictors, item)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if p.Predictor == "" {
		return nil
	}
	p.PredictionTable, err = rowsTable(a.db, "Prediction history", []string{"Match", "Choice", "Points paid", "Outcome", "Date"},
		`SELECT l.player1||' vs '||l.player2,CASE p.choice WHEN 0 THEN l.player1 ELSE l.player2 END,
		CASE WHEN p.outcome='pending' THEN '—' ELSE CAST(p.payout AS TEXT) END,p.outcome,p.created
		FROM bettors b JOIN predictions p ON p.bettor_id=b.id JOIN prediction_polls l ON l.id=p.poll_id
		WHERE b.rowid=? AND l.status NOT IN ('open','active') ORDER BY p.created DESC,l.id DESC`, p.Predictor)
	return err
}
