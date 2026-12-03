// Package service is the gRPC implementation of CalendarService: the days off of each country. It knows nothing
// about the apps that ask; the decision of what is a working day is gocommon/businessday.
package service

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/huponx/calendar/internal/store"
	"github.com/huponx/gocommon/apperror"
	"github.com/huponx/gocommon/authn"
	"github.com/huponx/gocommon/businessday"
	"github.com/huponx/gocommon/country"
	"github.com/huponx/gocommon/grpcserver"
	calendarv1 "github.com/huponx/protogen/go/calendar/v1"
	"google.golang.org/grpc/codes"
)

// Permissions is the rule of every method, read from the authz.v1.rule options of calendar.proto. It is deny by
// default: an RPC without a rule is closed, and TestCoverage fails the build for it.
var Permissions = grpcserver.PermissionsFromProto(calendarv1.File_calendar_v1_calendar_proto, calendarv1.File_calendar_v1_permissions_proto)

const (
	dateLayout = "2006-01-02"
	maxName    = 200
	// maxImport is the most entries one ImportDays carries (a year has about 20; this allows a few years at once).
	maxImport = 1000
	// maxListYears bounds the range of ListDays and ListNonWorkingDays.
	maxListYears = 5
)

// Store is what the service needs from the database; *store.Store implements it.
type Store interface {
	ListCountries(ctx context.Context) ([]store.Country, error)
	PutCountry(ctx context.Context, c store.Country) (store.Country, error)
	ListDays(ctx context.Context, country string, from, to time.Time) ([]store.Day, error)
	PutDay(ctx context.Context, d store.Day, by string) error
	DeleteDay(ctx context.Context, country string, day time.Time) error
	ImportDays(ctx context.Context, country string, days []store.Day, by string) error
	CopyYear(ctx context.Context, country string, fromYear, toYear int, by string) (int, error)
	Years(ctx context.Context, country string) ([]int, error)
	Calendar(ctx context.Context, country string, from, to time.Time) (businessday.Calendar, bool, error)
}

// Service implements calendarv1.CalendarServiceServer.
type Service struct {
	calendarv1.UnimplementedCalendarServiceServer
	st Store
}

// New builds the service.
func New(st Store) *Service { return &Service{st: st} }

func (s *Service) ListCountries(ctx context.Context, _ *calendarv1.ListCountriesRequest) (*calendarv1.ListCountriesResponse, error) {
	list, err := s.st.ListCountries(ctx)
	if err != nil {
		return nil, internal(err)
	}
	out := &calendarv1.ListCountriesResponse{}
	for _, c := range list {
		out.Countries = append(out.Countries, countryMsg(c))
	}
	return out, nil
}

func (s *Service) PutCountry(ctx context.Context, req *calendarv1.PutCountryRequest) (*calendarv1.PutCountryResponse, error) {
	code := country.Normalize(req.GetCountry())
	if !country.Valid(code) {
		return nil, apperror.InvalidArgument("country must be a known ISO 3166-1 alpha-2 code")
	}
	name := strings.TrimSpace(req.GetName())
	if name == "" {
		name = country.Name(code)
	}
	if utf8.RuneCountInString(name) > 100 {
		return nil, apperror.InvalidArgument("name is at most 100 characters")
	}
	// bits 0..6 are the weekdays; at least one, so that a day off a week is a fact of the data
	if req.GetWeekendDays() < 1 || req.GetWeekendDays() > 127 {
		return nil, apperror.InvalidArgument("weekend_days is a mask of the weekdays, 1 to 127")
	}
	c, err := s.st.PutCountry(ctx, store.Country{Country: code, Name: name, WeekendDays: int(req.GetWeekendDays())})
	if err != nil {
		return nil, internal(err)
	}
	return &calendarv1.PutCountryResponse{Country: countryMsg(c)}, nil
}

func (s *Service) ListDays(ctx context.Context, req *calendarv1.ListDaysRequest) (*calendarv1.ListDaysResponse, error) {
	code, from, to, err := countryRange(req.GetCountry(), req.GetFrom(), req.GetTo())
	if err != nil {
		return nil, err
	}
	list, err := s.st.ListDays(ctx, code, from, to)
	if err != nil {
		return nil, internal(err)
	}
	out := &calendarv1.ListDaysResponse{}
	for _, d := range list {
		out.Days = append(out.Days, dayMsg(d))
	}
	return out, nil
}

func (s *Service) PutDay(ctx context.Context, req *calendarv1.PutDayRequest) (*calendarv1.PutDayResponse, error) {
	user, err := authn.RequireUser(ctx)
	if err != nil {
		return nil, err
	}
	d, err := parseDay(req.GetCountry(), req.GetDay(), req.GetKind(), req.GetName())
	if err != nil {
		return nil, err
	}
	if err := s.st.PutDay(ctx, d, user); err != nil {
		return nil, mapNotFound(err, "country has no calendar")
	}
	return &calendarv1.PutDayResponse{Day: dayMsg(d)}, nil
}

func (s *Service) DeleteDay(ctx context.Context, req *calendarv1.DeleteDayRequest) (*calendarv1.DeleteDayResponse, error) {
	code := country.Normalize(req.GetCountry())
	day, err := time.Parse(dateLayout, req.GetDay())
	if err != nil || !country.Valid(code) {
		return nil, apperror.InvalidArgument("country and day (YYYY-MM-DD) are required")
	}
	if err := s.st.DeleteDay(ctx, code, day); err != nil {
		return nil, mapNotFound(err, "no such day")
	}
	return &calendarv1.DeleteDayResponse{}, nil
}

func (s *Service) ImportDays(ctx context.Context, req *calendarv1.ImportDaysRequest) (*calendarv1.ImportDaysResponse, error) {
	user, err := authn.RequireUser(ctx)
	if err != nil {
		return nil, err
	}
	code := country.Normalize(req.GetCountry())
	if !country.Valid(code) {
		return nil, apperror.InvalidArgument("country must be a known ISO 3166-1 alpha-2 code")
	}
	if len(req.GetDays()) == 0 || len(req.GetDays()) > maxImport {
		return nil, apperror.InvalidArgument("days: 1 to 1000 entries")
	}
	days := make([]store.Day, 0, len(req.GetDays()))
	for _, in := range req.GetDays() {
		d, err := parseDay(code, in.GetDay(), in.GetKind(), in.GetName())
		if err != nil {
			return nil, err
		}
		days = append(days, d)
	}
	if err := s.st.ImportDays(ctx, code, days, user); err != nil {
		return nil, mapNotFound(err, "country has no calendar")
	}
	return &calendarv1.ImportDaysResponse{Imported: int32(len(days))}, nil
}

func (s *Service) CopyYear(ctx context.Context, req *calendarv1.CopyYearRequest) (*calendarv1.CopyYearResponse, error) {
	user, err := authn.RequireUser(ctx)
	if err != nil {
		return nil, err
	}
	code := country.Normalize(req.GetCountry())
	from, to := int(req.GetFromYear()), int(req.GetToYear())
	if !country.Valid(code) || from < 2000 || from > 2100 || to < 2000 || to > 2100 || from == to {
		return nil, apperror.InvalidArgument("country and two different years between 2000 and 2100 are required")
	}
	n, err := s.st.CopyYear(ctx, code, from, to, user)
	if err != nil {
		return nil, mapNotFound(err, "country has no calendar")
	}
	return &calendarv1.CopyYearResponse{Copied: int32(n)}, nil
}

func (s *Service) ListNonWorkingDays(ctx context.Context, req *calendarv1.ListNonWorkingDaysRequest) (*calendarv1.ListNonWorkingDaysResponse, error) {
	code, from, to, err := countryRange(req.GetCountry(), req.GetFrom(), req.GetTo())
	if err != nil {
		return nil, err
	}
	cal, complete, err := s.st.Calendar(ctx, code, from, to)
	if err != nil {
		return nil, mapNotFound(err, "country has no calendar")
	}
	out := &calendarv1.ListNonWorkingDaysResponse{Complete: complete}
	for _, d := range cal.NonWorking(from, to) {
		out.Days = append(out.Days, d.Format(dateLayout))
	}
	return out, nil
}

func (s *Service) NextBusinessDay(ctx context.Context, req *calendarv1.NextBusinessDayRequest) (*calendarv1.NextBusinessDayResponse, error) {
	code := country.Normalize(req.GetCountry())
	day, err := time.Parse(dateLayout, req.GetDay())
	if err != nil || !country.Valid(code) {
		return nil, apperror.InvalidArgument("country and day (YYYY-MM-DD) are required")
	}
	// a year ahead is more than the search ever goes (businessday gives up after 366 days)
	cal, complete, err := s.st.Calendar(ctx, code, day, day.AddDate(0, 0, 366))
	if err != nil {
		return nil, mapNotFound(err, "country has no calendar")
	}
	return &calendarv1.NextBusinessDayResponse{Day: cal.Next(day).Format(dateLayout), Complete: complete}, nil
}

func (s *Service) GetCoverage(ctx context.Context, req *calendarv1.GetCoverageRequest) (*calendarv1.GetCoverageResponse, error) {
	code := country.Normalize(req.GetCountry())
	if !country.Valid(code) {
		return nil, apperror.InvalidArgument("country must be a known ISO 3166-1 alpha-2 code")
	}
	years, err := s.st.Years(ctx, code)
	if err != nil {
		return nil, internal(err)
	}
	out := &calendarv1.GetCoverageResponse{}
	for _, y := range years {
		out.Years = append(out.Years, int32(y))
	}
	return out, nil
}

// ---- helpers ----

func countryRange(code, from, to string) (string, time.Time, time.Time, error) {
	code = country.Normalize(code)
	f, err1 := time.Parse(dateLayout, from)
	t, err2 := time.Parse(dateLayout, to)
	if err1 != nil || err2 != nil || !country.Valid(code) {
		return "", f, t, apperror.InvalidArgument("country, from and to (YYYY-MM-DD) are required")
	}
	if t.Before(f) || t.After(f.AddDate(maxListYears, 0, 0)) {
		return "", f, t, apperror.InvalidArgument("to must not be before from, and at most 5 years after it")
	}
	return code, f, t, nil
}

func parseDay(code, dayStr string, kindEnum calendarv1.DayKind, rawName string) (store.Day, error) {
	code = country.Normalize(code)
	day, err := time.Parse(dateLayout, dayStr)
	if err != nil || !country.Valid(code) {
		return store.Day{}, apperror.InvalidArgument("country and day (YYYY-MM-DD) are required")
	}
	var kind string
	switch kindEnum {
	case calendarv1.DayKind_DAY_KIND_HOLIDAY:
		kind = store.KindHoliday
	case calendarv1.DayKind_DAY_KIND_WORKDAY:
		kind = store.KindWorkday
	default:
		return store.Day{}, apperror.InvalidArgument("kind is holiday or workday")
	}
	name := strings.TrimSpace(rawName)
	if utf8.RuneCountInString(name) > maxName {
		return store.Day{}, apperror.InvalidArgument("name is at most 200 characters")
	}
	return store.Day{Country: code, Day: day, Kind: kind, Name: name}, nil
}

func countryMsg(c store.Country) *calendarv1.Country {
	return &calendarv1.Country{Country: c.Country, Name: c.Name, WeekendDays: int32(c.WeekendDays)}
}

func dayMsg(d store.Day) *calendarv1.Day {
	k := calendarv1.DayKind_DAY_KIND_HOLIDAY
	if d.Kind == store.KindWorkday {
		k = calendarv1.DayKind_DAY_KIND_WORKDAY
	}
	return &calendarv1.Day{Country: d.Country, Day: d.Day.Format(dateLayout), Kind: k, Name: d.Name}
}

func mapNotFound(err error, msg string) error {
	if errors.Is(err, store.ErrNotFound) {
		return apperror.NotFound(msg)
	}
	return internal(err)
}

func internal(err error) error {
	var ae *apperror.Error
	if errors.As(err, &ae) {
		return err
	}
	return apperror.Wrap(codes.Internal, "internal error", err)
}
