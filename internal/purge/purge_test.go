package purge

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/huponx/calendar/internal/store"
	"github.com/huponx/gocommon/identityclient"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRunForgetsDeletedUsers(t *testing.T) {
	url := os.Getenv("CALENDAR_TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("CALENDAR_TEST_POSTGRES_URL is not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	const country = "ZY"
	clean := func() { _, _ = pool.Exec(ctx, `DELETE FROM calendar_countries WHERE country = $1`, country) }
	clean()
	t.Cleanup(clean)
	if _, err := pool.Exec(ctx, `INSERT INTO calendar_countries (country, name, weekend_days) VALUES ($1,'Test',65)`, country); err != nil {
		t.Fatal(err)
	}
	gone, kept := uuid.NewString(), uuid.NewString()
	for i, u := range []string{gone, gone, kept} {
		if _, err := pool.Exec(ctx, `INSERT INTO calendar_days (country, day, kind, name, created_by) VALUES ($1, $2, 'holiday', 'x', $3)`,
			country, time.Date(2030, 1, 1+i, 0, 0, 0, 0, time.UTC), u); err != nil {
			t.Fatal(err)
		}
	}
	p := identityclient.NewFakePurger()
	p.Delete(gone, time.Now())
	for i := 0; i < 2; i++ {
		if err := Run(ctx, p, store.NewFromPool(pool)); err != nil {
			t.Fatal(err)
		}
	}
	count := func(u string) (n int) {
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM calendar_days WHERE country = $1 AND created_by = $2`, country, u).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(gone); n != 0 {
		t.Errorf("days still written by the deleted user: %d", n)
	}
	if n := count(kept); n != 1 {
		t.Errorf("days of a live user: %d, want 1", n)
	}
	var all int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM calendar_days WHERE country = $1`, country).Scan(&all)
	if all != 3 {
		t.Errorf("days: %d, want 3 (the rows stay)", all)
	}
	if !p.Marked(Service, gone) {
		t.Error("not marked purged")
	}
}
