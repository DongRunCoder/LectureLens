package memory

import (
	"math"
	"time"
)

type FSRSState struct {
	Stability      float64 `json:"fsrs_stability"`
	Difficulty     float64 `json:"fsrs_difficulty"`
	Lapses         int     `json:"fsrs_lapses"`
	Retrievability float64 `json:"retrievability"`
	NextReviewAt   string  `json:"next_review_at"`
	DueForReview   bool    `json:"due_for_review"`
}

// ComputeRetrievability implements the FSRS power-law forgetting curve:
// R(t, S) = (1 + t / (9 * S))^-1
func ComputeRetrievability(elapsedDays, stability float64) float64 {
	if stability <= 0.1 {
		stability = 0.5
	}
	if elapsedDays <= 0 {
		return 1.0
	}
	r := math.Pow(1.0+elapsedDays/(9.0*stability), -1.0)
	if r < 0.05 {
		r = 0.05
	}
	if r > 1.0 {
		r = 1.0
	}
	return math.Round(r*1000) / 1000
}

// NextIntervalDays computes the number of days until retrievability drops to targetR (default 0.85).
func NextIntervalDays(stability, targetR float64) float64 {
	if stability <= 0.1 {
		stability = 0.5
	}
	if targetR <= 0.5 || targetR >= 0.99 {
		targetR = 0.85
	}
	days := 9.0 * stability * (1.0/targetR - 1.0)
	if days < 0.5 {
		days = 0.5
	}
	if days > 120 {
		days = 120
	}
	return days
}

// UpdateFSRS evolves memory stability, difficulty, lapses and the next review timestamp after a scored outcome.
func UpdateFSRS(curStability, curDifficulty float64, curLapses int, outcome, lastPracticedAt string, now time.Time) FSRSState {
	s := curStability
	if s <= 0 {
		s = 1.5
	}
	d := curDifficulty
	if d <= 0 {
		d = 5.0
	}
	lapses := curLapses
	// The caller supplies the local practice timezone. Compare calendar
	// dates, not a rolling 24-hour window or the UTC storage date.
	initial := lastPracticedAt == ""
	sameDay := false
	elapsedDays := 0.0
	if lastPracticedAt != "" {
		if prev, err := time.Parse(time.RFC3339, lastPracticedAt); err == nil {
			sameDay = prev.In(now.Location()).Format(time.DateOnly) == now.Format(time.DateOnly) || prev.After(now)
			elapsedDays = math.Max(0, now.Sub(prev).Hours()/24.0)
		}
	}
	rNow := ComputeRetrievability(elapsedDays, s)

	switch outcome {
	case "mastered":
		if initial || sameDay {
			// At 85% retention, stability 1.88 schedules just under three
			// days. Rehearsal alone cannot grow an established longer interval.
			if s < 1.88 {
				s = math.Min(1.88, s+0.12)
			}
			if initial {
				d = math.Max(1, d-0.45)
			}
			break
		}
		// Stability grows faster when recalled successfully at lower retrievability (desirable difficulty).
		gain := 1.0 + (11.0-d)*0.18*(1.0+math.Exp(1.0-rNow)*0.55)
		s = math.Min(180.0, math.Max(2.0, s*gain))
		d = math.Max(1.0, d-0.45)
	case "partial":
		if sameDay {
			break
		}
		s = math.Min(60.0, math.Max(1.0, s*1.12))
		d = math.Min(10.0, d+0.25)
	case "wrong":
		lapses++
		s = math.Max(0.5, s*0.35)
		d = math.Min(10.0, d+0.85)
	}
	s = math.Round(s*100) / 100
	d = math.Round(d*100) / 100

	intervalDays := NextIntervalDays(s, 0.85)
	if outcome == "wrong" {
		intervalDays = math.Min(intervalDays, 0.5)
	}
	nextTime := now.UTC().Add(time.Duration(intervalDays * 24 * float64(time.Hour)))
	return FSRSState{
		Stability:      s,
		Difficulty:     d,
		Lapses:         lapses,
		Retrievability: 1.0,
		NextReviewAt:   nextTime.Format(time.RFC3339),
		DueForReview:   false,
	}
}

// EvaluateCurrentFSRS calculates live retrievability and whether a topic is due for review right now.
func EvaluateCurrentFSRS(stability, difficulty float64, lapses int, lastPracticedAt, nextReviewAt string, now time.Time) FSRSState {
	if stability <= 0 {
		stability = 1.5
	}
	if difficulty <= 0 {
		difficulty = 5.0
	}
	elapsedDays := 0.0
	if lastPracticedAt != "" {
		if prev, err := time.Parse(time.RFC3339, lastPracticedAt); err == nil {
			elapsedDays = math.Max(0, now.Sub(prev).Hours()/24.0)
		}
	}
	r := ComputeRetrievability(elapsedDays, stability)
	due := r < 0.78
	if nextReviewAt != "" {
		if nr, err := time.Parse(time.RFC3339, nextReviewAt); err == nil && !now.Before(nr) {
			due = true
		}
	}
	return FSRSState{
		Stability:      stability,
		Difficulty:     difficulty,
		Lapses:         lapses,
		Retrievability: r,
		NextReviewAt:   nextReviewAt,
		DueForReview:   due,
	}
}
