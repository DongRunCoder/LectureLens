package asr

import (
	"errors"
	"github.com/dongruncoder/lecture-lens/go-core/internal/db"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"io"
	"path/filepath"
	"testing"
	"time"
)

type sampleSession struct{ sent, closed int }

func (s *sampleSession) SendPCM([]byte) error {
	s.sent++
	if s.sent > 1 {
		return errors.New("private")
	}
	return nil
}
func (s *sampleSession) Next() (BailianSentence, error) { return BailianSentence{}, io.EOF }
func (s *sampleSession) Finish() error                  { return nil }
func (s *sampleSession) Close() error                   { s.closed++; return nil }
func TestLiveUsageCountsOnlySentSamplesOnce(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "asr.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := repo.New(store)
	meter := Meter{Repo: r, CourseID: "course", LectureID: "lecture"}
	meter.OpenFailed("deepgram", "nova-3", 429, time.Now())
	for range 2 {
		transport := &sampleSession{}
		s := meter.Live(transport, "bailian", "fun-asr-realtime", time.Now())
		if s.SendPCM(make([]byte, 16000)) != nil || s.SendPCM(make([]byte, 32000)) == nil {
			t.Fatal("send")
		}
		s.Close()
		s.Close()
		if transport.closed != 1 {
			t.Fatal("double close")
		}
	}
	sum, err := r.GetUsageSummary(t.Context(), "course")
	if err != nil || sum.AllTime.Requests != 3 || sum.AllTime.AudioSeconds != 1 {
		t.Fatal(sum, err)
	}
	for _, row := range sum.Recent {
		if row.Provider == "bailian" && (row.Status != "send_error" || row.AudioSeconds != .5 || row.Currency != "CNY" || row.EstimatedCost != .000165) {
			t.Fatal(row)
		}
		if row.Provider == "deepgram" && (row.AudioSeconds != 0 || row.Status != "http_429") {
			t.Fatal(row)
		}
	}
}
