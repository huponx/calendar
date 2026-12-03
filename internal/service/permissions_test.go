package service

import (
	"testing"

	"github.com/huponx/gocommon/grpcserver"
	calendarv1 "github.com/huponx/protogen/go/calendar/v1"
)

// Every RPC of CalendarService has exactly one rule and every name in them is declared in permissions.proto.
func TestCoverage(t *testing.T) {
	grpcserver.CheckCoverage(t, calendarv1.File_calendar_v1_calendar_proto, calendarv1.File_calendar_v1_permissions_proto)
	for _, m := range calendarv1.CalendarService_ServiceDesc.Methods {
		full := "/" + calendarv1.CalendarService_ServiceDesc.ServiceName + "/" + m.MethodName
		if _, ok := Permissions[full]; !ok {
			t.Errorf("%s is not in Permissions", full)
		}
	}
}

func TestPermissionsOfTheMethods(t *testing.T) {
	cases := map[string]string{
		"ListCountries": "calendar:day:read", "ListDays": "calendar:day:read", "ListNonWorkingDays": "calendar:day:read",
		"NextBusinessDay": "calendar:day:read", "GetCoverage": "calendar:day:read",
		"PutDay": "calendar:day:write", "DeleteDay": "calendar:day:write", "ImportDays": "calendar:day:write", "CopyYear": "calendar:day:write",
		"PutCountry": "calendar:country:write",
	}
	for m, want := range cases {
		r := Permissions["/calendar.v1.CalendarService/"+m]
		if len(r.Any) != 1 || r.Any[0] != want || len(r.All) != 0 || r.Public {
			t.Errorf("%s: %+v, want %s", m, r, want)
		}
	}
}
