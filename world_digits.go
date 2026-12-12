package main

import (
	"database/sql/driver"
	"math/big"
	"regexp"

	"modernc.org/sqlite"
)

// Keep the original workbook text intact. Expand only exact, positive integer IDs.
var sheetNumber = regexp.MustCompile(`^[0-9]{1,19}(?:\.[0-9]{1,19})?[eE]\+?[0-9]{1,2}$`)

func worldDigits(raw string) string {
	if !sheetNumber.MatchString(raw) {
		return raw
	}
	n, ok := new(big.Rat).SetString(raw)
	if !ok || !n.IsInt() || !n.Num().IsInt64() || n.Sign() <= 0 {
		return raw
	}
	return n.Num().String()
}

func init() {
	sqlite.MustRegisterDeterministicScalarFunction("world_digits", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		if raw, ok := args[0].(string); ok {
			return worldDigits(raw), nil
		}
		return args[0], nil
	})
}
