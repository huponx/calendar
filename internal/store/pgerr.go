package store

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

// isFKViolation reports a foreign key violation (SQLSTATE 23503): here, a day of a country that has no calendar.
func isFKViolation(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23503"
}
