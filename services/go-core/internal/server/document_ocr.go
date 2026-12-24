package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"io"
	"math"
	"net/http"
	"os"
	"strconv"
	"sync"
)

func ocrConcurrency() int {
	n, err := strconv.Atoi(os.Getenv("LECTURE_LENS_OCR_CONCURRENCY"))
	if err != nil {
		return 4
	}
	return min(8, max(1, n))
}
func (s *Server) ocrPrice(id string) repo.OCRPrice {
	creds, _ := s.deps.Vault.CaptureOCRCredentials()
	price := repo.OCRPrice{}
	h := sha256.New()
	fmt.Fprint(h, id)
	for _, target := range ocrTargets(creds) {
		price.Cloud = true
		row := repo.UsageLog{Provider: target.route.Provider, Model: target.route.Model, PromptTokens: 16384, CompletionTokens: 2400, UsageSource: "estimate"}
		llm.PriceAttempt(s.deps.Repo, &row)
		if row.PriceStatus != "estimated" {
			price.Unknown = true
		}
		cost := row.EstimatedCost
		if row.Currency == "USD" {
			cost *= repo.ReferenceCNYPerUSD
		}
		price.Micros += int64(math.Ceil(cost * 1e6))
		fmt.Fprintf(h, "/%q/%q/%q/%q/%d", target.route.BaseURL, target.route.Model, row.RateVersion, target.key, price.Micros)
	}
	price.Profile = fmt.Sprintf("%x", h.Sum(nil))
	return price
}
func (s *Server) ocrInfo(ctx context.Context, doc repo.Document, j *repo.Job) (map[string]any, error) {
	data := map[string]any{"document": doc, "job": j, "ocr_concurrency": ocrConcurrency()}
	if j == nil {
		return data, nil
	}
	data["job_id"] = j.ID
	if doc.ParseStatus != "partial" {
		return data, nil
	}
	q, err := s.deps.Repo.DecideOCR(ctx, *j, s.ocrPrice(doc.ID), nil)
	// A last page may have committed between the two status reads.
	if errors.Is(err, repo.ErrJobConflict) {
		latest, e := s.deps.Repo.GetJob(ctx, j.ID)
		if e != nil {
			return nil, e
		}
		current, e := s.deps.Repo.GetDocument(ctx, doc.ID)
		if e != nil {
			return nil, e
		}
		data["job"], data["document"] = latest, current
		return data, nil
	}
	if err != nil {
		return nil, err
	}
	data["pending_pages"] = len(q.Numbers)
	data["pending_page_numbers"] = q.Numbers
	if q.Waiting {
		if j.State != "awaiting_confirmation" {
			j.State = "awaiting_confirmation"
			s.publishJob(*j)
		}
		data["quote_id"] = q.QuoteID
		data["estimated_cost_cny"] = q.Cost
		data["estimate_unknown"] = q.Unknown
		if q.Unknown {
			data["estimated_cost_cny"] = nil
		}
	}
	return data, nil
}
func (s *Server) handleOCRControl(w http.ResponseWriter, r *http.Request) {
	ctx, id := r.Context(), r.PathValue("docId")
	j, err := s.documentProcessingJob(ctx, id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	action := r.PathValue("operation")
	if r.PathValue("pageNo") != "" {
		number, e := strconv.Atoi(r.PathValue("pageNo"))
		if e != nil || number < 1 {
			writeRepoError(w, repo.ErrInvalidInput)
			return
		}
		err = s.deps.Repo.RescanPage(ctx, id, number)
	} else if j == nil {
		err = repo.ErrNotFound
	} else if action == "confirm-ocr" {
		var c repo.OCRConfirmation
		body, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 16384))
		if e != nil || json.Unmarshal(body, &c) != nil {
			writeRepoError(w, repo.ErrInvalidInput)
			return
		}
		_, err = s.deps.Repo.DecideOCR(ctx, *j, s.ocrPrice(id), &c)
	} else if action == "pause" || action == "cancel" {
		_, err = s.deps.Repo.ControlJob(ctx, j.ID, action)
	} else {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		writeRepoError(w, err)
		return
	}
	j, err = s.documentProcessingJob(ctx, id)
	if err != nil || j == nil {
		writeRepoError(w, repo.ErrJobConflict)
		return
	}
	doc, err := s.deps.Repo.GetDocument(ctx, id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	data, err := s.ocrInfo(ctx, doc, j)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	s.publishJob(*j)
	s.WakeDocumentProcessing()
	writeJSON(w, 202, data)
}

func (s *Server) processOCRRound(ctx context.Context, doc repo.Document, job repo.Job) (bool, error) {
	price := s.ocrPrice(doc.ID)
	q, err := s.deps.Repo.DecideOCR(context.WithoutCancel(ctx), job, price, nil)
	if err != nil || q.Waiting {
		return false, err
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	advanced := false
	for range min(len(q.Numbers), ocrConcurrency()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			done, e := s.processDocumentOCRPage(ctx, doc, job, q.Local, price.Profile)
			mu.Lock()
			defer mu.Unlock()
			if done {
				advanced = true
				if latest, err := s.deps.Repo.GetJob(context.WithoutCancel(ctx), job.ID); err == nil {
					s.publishJob(latest)
				}
			}
			if e != nil && err == nil {
				err = e
			}
		}()
	}
	wg.Wait()
	return advanced, err
}
