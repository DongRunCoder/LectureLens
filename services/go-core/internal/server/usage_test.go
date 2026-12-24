package server

import (
	"net/url"
	"testing"
	"time"
)

func TestUsageQueryValidation(t *testing.T) {
	for _, raw := range []string{"tz_offset_min=841", "offset=-1", "limit=x", "limit=0", "limit=201", "tz_offset_min=-900"} {
		q, _ := url.ParseQuery(raw)
		if _, err := usageFilter(q); err == nil {
			t.Fatal(raw)
		}
	}
	q, _ := url.ParseQuery("provider=p&feature=f&status=ok&course_id=c&limit=12&offset=15&tz_offset_min=-210")
	f, err := usageFilter(q)
	if err != nil {
		t.Fatal(err)
	}
	_, off := time.Now().In(f.Location).Zone()
	if f.Provider != "p" || f.Feature != "f" || f.CourseID != "c" || f.Status != "ok" || f.Limit != 12 || f.Offset != 15 || off != -210*60 {
		t.Fatal(f)
	}
}
