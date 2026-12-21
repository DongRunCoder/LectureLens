package server

import (
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestModelCatalogIsAuthenticated(t *testing.T) {
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s := New(Dependencies{Store: store, Token: "token", DataDir: t.TempDir()})
	for _, auth := range []bool{false, true} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/api/v1/models/catalog", nil)
		if auth {
			r.Header.Set("Authorization", "Bearer token")
		}
		s.Handler().ServeHTTP(w, r)
		if !auth && w.Code != 401 || auth && (w.Code != 200 || !strings.Contains(w.Body.String(), "whisper-small.en-int8")) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}
