package asr

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

type vadWorker struct{ t *testing.T }

func (w vadWorker) PostJSON(_ context.Context, path string, payload, out any) error {
	data, _ := json.Marshal(payload)
	if path != "/v1/asr/vad-transcribe" || !strings.Contains(string(data), "Eigenvalue") {
		w.t.Error("invalid request")
	}
	return json.Unmarshal([]byte(`{"segments":[{"start_ms":0,"end_ms":100,"text":"Hello"}]}`), out)
}
func TestLocalVADTimeline(t *testing.T) {
	s := OpenLocalVAD(context.Background(), vadWorker{t}, []string{"Eigenvalue"})
	defer s.Close()
	for range 17 {
		if err := s.SendPCM(make([]byte, 3200)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Finish(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int64{0, 1500} {
		got, err := s.Next()
		if err != nil || !got.Final || got.BeginMS != want || got.Text != "Hello" {
			t.Fatal(got, err)
		}
	}
	if _, err := s.Next(); err != io.EOF {
		t.Fatal(err)
	}
}
