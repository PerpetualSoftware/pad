package store

import (
	"database/sql/driver"
	"fmt"
	"math"
	"strconv"
	"strings"

	"modernc.org/sqlite"
)

func init() {
	if err := sqlite.RegisterDeterministicScalarFunction("pad_lower", 1, padLowerScalar); err != nil {
		panic(fmt.Sprintf("store: register sqlite pad_lower function: %v", err))
	}
}

// padLowerScalar implements the SQLite deterministic scalar function
// pad_lower(x). SQLite's built-in LOWER() folds ASCII only; pad_lower folds
// Unicode via strings.ToLower so comparisons against Go-lowered arguments agree
// on SQLite and PostgreSQL. NULL returns NULL, and non-text values convert to
// text before folding.
func padLowerScalar(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
	if len(args) != 1 || args[0] == nil {
		return nil, nil
	}
	switch v := args[0].(type) {
	case string:
		return strings.ToLower(v), nil
	case []byte:
		return strings.ToLower(string(v)), nil
	case int64:
		return strconv.FormatInt(v, 10), nil
	case float64:
		s := strconv.FormatFloat(v, 'g', 15, 64)
		if !strings.ContainsAny(s, ".eE") && !math.IsNaN(v) && !math.IsInf(v, 0) {
			s += ".0"
		}
		return strings.ToLower(s), nil
	default:
		return strings.ToLower(fmt.Sprint(v)), nil
	}
}
