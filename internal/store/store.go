// Package store is the PostgreSQL access of the calendar service. The schema lives in the db-migration repository
// (calendar_* tables). Dates are time.Time at midnight UTC: the database column is a date, no zone is involved.
package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/huponx/gocommon/businessday"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound: no such country or day.
var ErrNotFound = errors.New("store: not found")

// Kinds of a day.
const (
	KindHoliday = "holiday"
	KindWorkday = "workday"
)

// Country is a row of calendar_countries.
type Country struct {
	Country     string
	Name        string
	WeekendDays int
}

// Day is a row of calendar_days.
type Day struct {
	Country string
	Day     time.Time
	Kind    string
	Name    string
}

// Store wraps the pool.
type Store struct {
	pool *pgxpool.Pool
}

// New connects and pings.
func New(ctx context.Context, url string) (*Store, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("postgres: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres: %w", err)
	}
	return &Store{pool: pool}, nil
}

// NewFromPool wraps an existing pool (tests).
func NewFromPool(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// Ping is the readiness check.
func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

// Close releases the pool.
func (s *Store) Close() { s.pool.Close() }

// ListCountries lists every country, by code.
func (s *Store) ListCountries(ctx context.Context) ([]Country, error) {
	rows, err := s.pool.Query(ctx, `SELECT country, name, weekend_days FROM calendar_countries ORDER BY country`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Country
	for rows.Next() {
		var c Country
		if err := rows.Scan(&c.Country, &c.Name, &c.WeekendDays); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// GetCountry returns one country, ErrNotFound when it has no calendar.
func (s *Store) GetCountry(ctx context.Context, code string) (Country, error) {
	var c Country
	err := s.pool.QueryRow(ctx, `SELECT country, name, weekend_days FROM calendar_countries WHERE country = $1`, code).Scan(&c.Country, &c.Name, &c.WeekendDays)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

// PutCountry adds a country or changes its name and weekly days off.
func (s *Store) PutCountry(ctx context.Context, c Country) (Country, error) {
	err := s.pool.QueryRow(ctx, `INSERT INTO calendar_countries (country, name, weekend_days) VALUES ($1, $2, $3)
		ON CONFLICT (country) DO UPDATE SET name = EXCLUDED.name, weekend_days = EXCLUDED.weekend_days, updated_at = now()
		RETURNING country, name, weekend_days`, c.Country, c.Name, c.WeekendDays).Scan(&c.Country, &c.Name, &c.WeekendDays)
	return c, err
}

// ListDays lists the entries of a country from from to to, both included.
func (s *Store) ListDays(ctx context.Context, country string, from, to time.Time) ([]Day, error) {
	rows, err := s.pool.Query(ctx, `SELECT country, day, kind, name FROM calendar_days
		WHERE country = $1 AND day BETWEEN $2 AND $3 ORDER BY day`, country, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Day
	for rows.Next() {
		var d Day
		if err := rows.Scan(&d.Country, &d.Day, &d.Kind, &d.Name); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// PutDay creates or replaces the entry of the date. The country must exist (ErrNotFound otherwise).
func (s *Store) PutDay(ctx context.Context, d Day, by string) error {
	_, err := s.pool.Exec(ctx, putDaySQL, d.Country, d.Day, d.Kind, d.Name, nullable(by))
	if isFKViolation(err) {
		return ErrNotFound
	}
	return err
}

const putDaySQL = `INSERT INTO calendar_days (country, day, kind, name, created_by) VALUES ($1, $2, $3, $4, $5)
	ON CONFLICT (country, day) DO UPDATE SET kind = EXCLUDED.kind, name = EXCLUDED.name, updated_at = now()`

// DeleteDay removes the entry of the date, ErrNotFound when there is none.
func (s *Store) DeleteDay(ctx context.Context, country string, day time.Time) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM calendar_days WHERE country = $1 AND day = $2`, country, day)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ImportDays writes every entry in one transaction: all or nothing.
func (s *Store) ImportDays(ctx context.Context, country string, days []Day, by string) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, d := range days {
			if _, err := tx.Exec(ctx, putDaySQL, country, d.Day, d.Kind, d.Name, nullable(by)); err != nil {
				return err
			}
		}
		return nil
	})
	if isFKViolation(err) {
		return ErrNotFound
	}
	return err
}

// CopyYear copies the entries of fromYear to toYear (same month and day) and keeps the dates that already have an
// entry in toYear. A 29 February that has no counterpart is skipped. It returns how many entries were added.
func (s *Store) CopyYear(ctx context.Context, country string, fromYear, toYear int, by string) (int, error) {
	if _, err := s.GetCountry(ctx, country); err != nil {
		return 0, err
	}
	from := time.Date(fromYear, 1, 1, 0, 0, 0, 0, time.UTC)
	days, err := s.ListDays(ctx, country, from, time.Date(fromYear, 12, 31, 0, 0, 0, 0, time.UTC))
	if err != nil {
		return 0, err
	}
	n := 0
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, d := range days {
			if d.Day.Month() == time.February && d.Day.Day() == 29 && !leap(toYear) {
				continue
			}
			to := time.Date(toYear, d.Day.Month(), d.Day.Day(), 0, 0, 0, 0, time.UTC)
			tag, err := tx.Exec(ctx, `INSERT INTO calendar_days (country, day, kind, name, created_by) VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (country, day) DO NOTHING`, country, to, d.Kind, d.Name, nullable(by))
			if err != nil {
				return err
			}
			n += int(tag.RowsAffected())
		}
		return nil
	})
	return n, err
}

// Years lists the years that have at least one entry, ascending.
func (s *Store) Years(ctx context.Context, country string) ([]int, error) {
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT extract(year FROM day)::int AS y FROM calendar_days WHERE country = $1 ORDER BY y`, country)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int
	for rows.Next() {
		var y int
		if err := rows.Scan(&y); err != nil {
			return nil, err
		}
		out = append(out, y)
	}
	return out, rows.Err()
}

// Calendar builds the businessday.Calendar of a country for the entries from from to to, and says whether every
// year of that range has at least one entry (complete): without it the answer only knows the weekly days off.
func (s *Store) Calendar(ctx context.Context, country string, from, to time.Time) (businessday.Calendar, bool, error) {
	c, err := s.GetCountry(ctx, country)
	if err != nil {
		return businessday.Calendar{}, false, err
	}
	days, err := s.ListDays(ctx, country, from, to)
	if err != nil {
		return businessday.Calendar{}, false, err
	}
	years, err := s.Years(ctx, country)
	if err != nil {
		return businessday.Calendar{}, false, err
	}
	have := map[int]bool{}
	for _, y := range years {
		have[y] = true
	}
	complete := true
	for y := from.Year(); y <= to.Year(); y++ {
		if !have[y] {
			complete = false
		}
	}
	cal := businessday.Calendar{WeekendDays: uint8(c.WeekendDays), Holidays: map[businessday.Day]struct{}{}, Workdays: map[businessday.Day]struct{}{}}
	for _, d := range days {
		if d.Kind == KindWorkday {
			cal.Workdays[businessday.DayOf(d.Day)] = struct{}{}
		} else {
			cal.Holidays[businessday.DayOf(d.Day)] = struct{}{}
		}
	}
	return cal, complete, nil
}

func leap(y int) bool { return y%4 == 0 && (y%100 != 0 || y%400 == 0) }

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// ForgetUser clears the author of at most batch days written by a deleted account and returns how many it changed.
// calendar_days.created_by is the only column of the service that names a user: the day itself is shared data (a holiday
// of a country), so the row stays and only loses its author (NULL).
func (s *Store) ForgetUser(ctx context.Context, userID string, batch int) (int64, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE calendar_days SET created_by = NULL WHERE ctid = ANY (ARRAY(
		SELECT ctid FROM calendar_days WHERE created_by = $1::uuid LIMIT $2))`, userID, batch)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
