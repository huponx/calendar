package service

import (
	"context"
	"os"
	"testing"

	"github.com/huponx/calendar/internal/store"
	"github.com/huponx/gocommon/authn"
	calendarv1 "github.com/huponx/protogen/go/calendar/v1"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// These tests need a database migrated to V68 or later: CALENDAR_TEST_POSTGRES_URL. They use a country that no seed
// has (KH is unseeded) and delete everything they made.

const testCountry = "KH"

type env struct {
	t    *testing.T
	pool *pgxpool.Pool
	svc  *Service
	ctx  context.Context
}

func newEnv(t *testing.T) *env {
	t.Helper()
	url := os.Getenv("CALENDAR_TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("CALENDAR_TEST_POSTGRES_URL is not set")
	}
	pool, err := pgxpool.New(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	clean := func() { _, _ = pool.Exec(context.Background(), `DELETE FROM calendar_countries WHERE country = $1`, testCountry) }
	clean()
	t.Cleanup(clean)
	var uid string
	if err := pool.QueryRow(context.Background(), `SELECT id::text FROM identity_users LIMIT 1`).Scan(&uid); err != nil {
		t.Skip("no identity user to be the author of a day")
	}
	ctx := authn.WithPrincipal(context.Background(), &authn.Principal{Subject: uid})
	return &env{t: t, pool: pool, svc: New(store.NewFromPool(pool)), ctx: ctx}
}

func (e *env) country(weekend int32) {
	e.t.Helper()
	if _, err := e.svc.PutCountry(e.ctx, &calendarv1.PutCountryRequest{Country: testCountry, WeekendDays: weekend}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) day(day string, kind calendarv1.DayKind, name string) {
	e.t.Helper()
	if _, err := e.svc.PutDay(e.ctx, &calendarv1.PutDayRequest{Country: testCountry, Day: day, Kind: kind, Name: name}); err != nil {
		e.t.Fatal(err)
	}
}

func code(err error) codes.Code { return status.Code(err) }

func TestPutCountryValidates(t *testing.T) {
	e := newEnv(t)
	for _, c := range []*calendarv1.PutCountryRequest{
		{Country: "ZZ", WeekendDays: 65}, {Country: testCountry, WeekendDays: 0}, {Country: testCountry, WeekendDays: 128},
	} {
		if _, err := e.svc.PutCountry(e.ctx, c); code(err) != codes.InvalidArgument {
			t.Errorf("%+v: %v, want InvalidArgument", c, err)
		}
	}
	e.country(65)
	res, err := e.svc.PutCountry(e.ctx, &calendarv1.PutCountryRequest{Country: "kh", Name: "Kingdom", WeekendDays: 96})
	if err != nil || res.Country.Country != "KH" || res.Country.Name != "Kingdom" || res.Country.WeekendDays != 96 {
		t.Fatalf("update: %+v %v", res, err)
	}
}

func TestDaysCrud(t *testing.T) {
	e := newEnv(t)
	if _, err := e.svc.PutDay(e.ctx, &calendarv1.PutDayRequest{Country: testCountry, Day: "2026-05-01", Kind: calendarv1.DayKind_DAY_KIND_HOLIDAY}); code(err) != codes.NotFound {
		t.Fatalf("a day of a country without a calendar: %v", err)
	}
	e.country(65)
	e.day("2026-05-01", calendarv1.DayKind_DAY_KIND_HOLIDAY, "Labour Day")
	e.day("2026-05-01", calendarv1.DayKind_DAY_KIND_HOLIDAY, "Labour Day (renamed)") // one entry per date: replaced
	e.day("2026-05-09", calendarv1.DayKind_DAY_KIND_WORKDAY, "make-up")
	list, err := e.svc.ListDays(e.ctx, &calendarv1.ListDaysRequest{Country: testCountry, From: "2026-01-01", To: "2026-12-31"})
	if err != nil || len(list.Days) != 2 || list.Days[0].Name != "Labour Day (renamed)" || list.Days[1].Kind != calendarv1.DayKind_DAY_KIND_WORKDAY {
		t.Fatalf("list: %+v %v", list, err)
	}
	for _, bad := range []*calendarv1.PutDayRequest{
		{Country: testCountry, Day: "2026-13-01", Kind: calendarv1.DayKind_DAY_KIND_HOLIDAY},
		{Country: testCountry, Day: "2026-05-01"},
		{Country: "", Day: "2026-05-01", Kind: calendarv1.DayKind_DAY_KIND_HOLIDAY},
	} {
		if _, err := e.svc.PutDay(e.ctx, bad); code(err) != codes.InvalidArgument {
			t.Errorf("%+v: %v, want InvalidArgument", bad, err)
		}
	}
	if _, err := e.svc.DeleteDay(e.ctx, &calendarv1.DeleteDayRequest{Country: testCountry, Day: "2026-05-01"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.DeleteDay(e.ctx, &calendarv1.DeleteDayRequest{Country: testCountry, Day: "2026-05-01"}); code(err) != codes.NotFound {
		t.Fatalf("deleting twice: %v", err)
	}
	if _, err := e.svc.ListDays(e.ctx, &calendarv1.ListDaysRequest{Country: testCountry, From: "2026-01-01", To: "2040-01-01"}); code(err) != codes.InvalidArgument {
		t.Fatalf("a range over 5 years: %v", err)
	}
}

func TestImportIsAllOrNothing(t *testing.T) {
	e := newEnv(t)
	e.country(65)
	_, err := e.svc.ImportDays(e.ctx, &calendarv1.ImportDaysRequest{Country: testCountry, Days: []*calendarv1.Day{
		{Day: "2026-01-01", Kind: calendarv1.DayKind_DAY_KIND_HOLIDAY, Name: "New Year"},
		{Day: "not-a-date", Kind: calendarv1.DayKind_DAY_KIND_HOLIDAY},
	}})
	if code(err) != codes.InvalidArgument {
		t.Fatalf("a bad line: %v", err)
	}
	if list, _ := e.svc.ListDays(e.ctx, &calendarv1.ListDaysRequest{Country: testCountry, From: "2026-01-01", To: "2026-12-31"}); len(list.Days) != 0 {
		t.Fatalf("a failed import left %d days", len(list.Days))
	}
	res, err := e.svc.ImportDays(e.ctx, &calendarv1.ImportDaysRequest{Country: testCountry, Days: []*calendarv1.Day{
		{Day: "2026-01-01", Kind: calendarv1.DayKind_DAY_KIND_HOLIDAY, Name: "New Year"},
		{Day: "2026-09-02", Kind: calendarv1.DayKind_DAY_KIND_HOLIDAY, Name: "National Day"},
	}})
	if err != nil || res.Imported != 2 {
		t.Fatalf("import: %+v %v", res, err)
	}
}

func TestCopyYearKeepsExisting(t *testing.T) {
	e := newEnv(t)
	e.country(65)
	e.day("2026-01-01", calendarv1.DayKind_DAY_KIND_HOLIDAY, "New Year")
	e.day("2026-09-02", calendarv1.DayKind_DAY_KIND_HOLIDAY, "National Day")
	e.day("2028-01-01", calendarv1.DayKind_DAY_KIND_HOLIDAY, "mine")
	res, err := e.svc.CopyYear(e.ctx, &calendarv1.CopyYearRequest{Country: testCountry, FromYear: 2026, ToYear: 2028})
	if err != nil || res.Copied != 1 {
		t.Fatalf("copied %+v %v, want 1 (the 1 January of 2028 is kept)", res, err)
	}
	list, _ := e.svc.ListDays(e.ctx, &calendarv1.ListDaysRequest{Country: testCountry, From: "2028-01-01", To: "2028-12-31"})
	if len(list.Days) != 2 || list.Days[0].Name != "mine" {
		t.Fatalf("2028: %+v", list.Days)
	}
	if _, err := e.svc.CopyYear(e.ctx, &calendarv1.CopyYearRequest{Country: testCountry, FromYear: 2026, ToYear: 2026}); code(err) != codes.InvalidArgument {
		t.Fatalf("same year: %v", err)
	}
}

func TestNonWorkingAndNext(t *testing.T) {
	e := newEnv(t)
	e.country(65)
	e.day("2026-05-01", calendarv1.DayKind_DAY_KIND_HOLIDAY, "Labour Day") // Friday
	e.day("2026-05-09", calendarv1.DayKind_DAY_KIND_WORKDAY, "make-up")    // Saturday worked
	nw, err := e.svc.ListNonWorkingDays(e.ctx, &calendarv1.ListNonWorkingDaysRequest{Country: testCountry, From: "2026-04-30", To: "2026-05-10"})
	if err != nil || !nw.Complete {
		t.Fatalf("%+v %v", nw, err)
	}
	want := []string{"2026-05-01", "2026-05-02", "2026-05-03", "2026-05-10"}
	if len(nw.Days) != len(want) {
		t.Fatalf("non working: %v, want %v", nw.Days, want)
	}
	for i := range want {
		if nw.Days[i] != want[i] {
			t.Fatalf("non working: %v, want %v", nw.Days, want)
		}
	}
	for in, out := range map[string]string{"2026-04-30": "2026-04-30", "2026-05-01": "2026-05-04", "2026-05-09": "2026-05-09", "2026-05-10": "2026-05-11"} {
		res, err := e.svc.NextBusinessDay(e.ctx, &calendarv1.NextBusinessDayRequest{Country: testCountry, Day: in})
		if err != nil || res.Day != out {
			t.Errorf("Next(%s) = %+v %v, want %s", in, res, err, out)
		}
	}
	// a year without any entry: the weekly rule only, and the answer says so
	res, err := e.svc.NextBusinessDay(e.ctx, &calendarv1.NextBusinessDayRequest{Country: testCountry, Day: "2031-01-04"})
	if err != nil || res.Day != "2031-01-06" || res.Complete {
		t.Fatalf("an empty year: %+v %v", res, err)
	}
	if _, err := e.svc.NextBusinessDay(e.ctx, &calendarv1.NextBusinessDayRequest{Country: "ZZ", Day: "2026-05-01"}); code(err) != codes.InvalidArgument {
		t.Fatalf("unknown country: %v", err)
	}
}

func TestCoverageAndCountries(t *testing.T) {
	e := newEnv(t)
	e.country(65)
	e.day("2026-01-01", calendarv1.DayKind_DAY_KIND_HOLIDAY, "")
	e.day("2027-01-01", calendarv1.DayKind_DAY_KIND_HOLIDAY, "")
	cov, err := e.svc.GetCoverage(e.ctx, &calendarv1.GetCoverageRequest{Country: testCountry})
	if err != nil || len(cov.Years) != 2 || cov.Years[0] != 2026 || cov.Years[1] != 2027 {
		t.Fatalf("coverage: %+v %v", cov, err)
	}
	list, err := e.svc.ListCountries(e.ctx, &calendarv1.ListCountriesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range list.Countries {
		found = found || c.Country == testCountry
	}
	if !found {
		t.Fatal("the new country is not listed")
	}
}
