// Package specialists defines Quorum's deterministic analytical specialists.
//
// This file (telemetry.go) implements the Telemetry Specialist (P2-04, docs/04 §5.1):
//   - Parses metrics.csv (timestamp,service,error_rate,p95_ms[,version])
//   - Filters to the target service and counts non-target & malformed rows
//   - Builds pre- and post-deployment windows around deployed_at
//   - Computes robust medians and p95 summaries (never mean-only)
//   - Detects sustained threshold crossings and exact onset time/row locators
//   - Emits contradiction evidence if onset precedes deployed_at, or temporal-association
//     supporting evidence if onset falls within the post-deploy window
package specialists

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"quorum/agent/internal/evidence"
)

// TelemetryConfig holds all configurable thresholds and window bounds for TelemetrySpecialist.
type TelemetryConfig struct {
	MinPreSamples      int
	MinPostSamples     int
	MinErrorRateDelta  float64
	MinSustainedPoints int
	PreWindow          time.Duration
	PostWindow         time.Duration
}

// DefaultTelemetryConfig returns safe defaults matching config.Load().
func DefaultTelemetryConfig() TelemetryConfig {
	return TelemetryConfig{
		MinPreSamples:      5,
		MinPostSamples:     5,
		MinErrorRateDelta:  0.02,
		MinSustainedPoints: 3,
		PreWindow:          60 * time.Minute,
		PostWindow:         60 * time.Minute,
	}
}

type metricRow struct {
	RowNum    int
	Timestamp time.Time
	Service   string
	ErrorRate float64
	P95Ms     float64
	Version   string
}

// TelemetrySpecialist deterministically analyzes metrics.csv for deployment-associated
// error-rate and latency regressions.
type TelemetrySpecialist struct {
	id  string
	cfg TelemetryConfig
}

// NewTelemetrySpecialist constructs a TelemetrySpecialist with the supplied config.
func NewTelemetrySpecialist(cfg TelemetryConfig) *TelemetrySpecialist {
	if cfg.MinPreSamples <= 0 {
		cfg.MinPreSamples = 5
	}
	if cfg.MinPostSamples <= 0 {
		cfg.MinPostSamples = 5
	}
	if cfg.MinErrorRateDelta <= 0 {
		cfg.MinErrorRateDelta = 0.02
	}
	if cfg.MinSustainedPoints <= 0 {
		cfg.MinSustainedPoints = 3
	}
	if cfg.PreWindow <= 0 {
		cfg.PreWindow = 60 * time.Minute
	}
	if cfg.PostWindow <= 0 {
		cfg.PostWindow = 60 * time.Minute
	}
	return &TelemetrySpecialist{
		id:  "telemetry-specialist",
		cfg: cfg,
	}
}

// ID returns the unique identifier of this specialist.
func (s *TelemetrySpecialist) ID() string { return s.id }

// Role returns RoleTelemetry (participates in cause quorum).
func (s *TelemetrySpecialist) Role() Role { return RoleTelemetry }

// Investigate parses metrics.csv and evaluates pre/post-deployment health changes.
func (s *TelemetrySpecialist) Investigate(ctx context.Context, input Input) (Result, error) {
	res := Result{
		SpecialistID: s.id,
		Role:         RoleTelemetry,
		Health:       HealthSucceeded,
	}

	if err := ctx.Err(); err != nil {
		return res, err
	}

	rawCSV, ok := input.Attachments["metrics.csv"]
	if !ok || len(bytes.TrimSpace(rawCSV)) == 0 {
		res.Unknowns = append(res.Unknowns, "metrics.csv is missing or empty")
		return res, nil
	}
	if strings.TrimSpace(input.Service) == "" {
		res.Unknowns = append(res.Unknowns, "target service is unknown; cannot filter metrics.csv")
		return res, nil
	}
	if input.DeployedAt.IsZero() {
		res.Unknowns = append(res.Unknowns, "deployed_at timestamp is unknown; cannot split pre/post windows")
		return res, nil
	}

	rows, nonTargetCount, malformedCount, err := parseMetricsCSV(rawCSV, input.Service)
	if err != nil {
		res.Unknowns = append(res.Unknowns, fmt.Sprintf("metrics.csv parse error: %v", err))
		return res, nil
	}
	if nonTargetCount > 0 {
		res.Unknowns = append(res.Unknowns, fmt.Sprintf("ignored %d rows for non-target services", nonTargetCount))
	}
	if malformedCount > 0 {
		res.Unknowns = append(res.Unknowns, fmt.Sprintf("skipped %d malformed rows in metrics.csv", malformedCount))
	}

	// Sort chronologically by timestamp for deterministic window & onset detection
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Timestamp.Equal(rows[j].Timestamp) {
			return rows[i].RowNum < rows[j].RowNum
		}
		return rows[i].Timestamp.Before(rows[j].Timestamp)
	})

	preStart := input.DeployedAt.Add(-s.cfg.PreWindow)
	postEnd := input.DeployedAt.Add(s.cfg.PostWindow)

	var preRows, postRows, windowRows []metricRow
	for _, r := range rows {
		if !r.Timestamp.Before(preStart) && r.Timestamp.Before(input.DeployedAt) {
			preRows = append(preRows, r)
			windowRows = append(windowRows, r)
		} else if !r.Timestamp.Before(input.DeployedAt) && !r.Timestamp.After(postEnd) {
			postRows = append(postRows, r)
			windowRows = append(windowRows, r)
		}
	}

	if len(preRows) < s.cfg.MinPreSamples || len(postRows) < s.cfg.MinPostSamples {
		res.Unknowns = append(res.Unknowns, fmt.Sprintf(
			"insufficient telemetry samples for %s (pre=%d/%d, post=%d/%d)",
			input.Service, len(preRows), s.cfg.MinPreSamples, len(postRows), s.cfg.MinPostSamples,
		))
		return res, nil
	}

	preErrs := extractErrors(preRows)
	postErrs := extractErrors(postRows)
	preP95s := extractP95s(preRows)
	postP95s := extractP95s(postRows)

	preMedErr := median(preErrs)
	postMedErr := median(postErrs)
	preP95Err := percentile(preErrs, 0.95)
	postP95Err := percentile(postErrs, 0.95)
	preMedLat := median(preP95s)
	postMedLat := median(postP95s)
	preMAD := mad(preErrs, preMedErr)

	res.TelemetryMetrics = &TelemetrySummary{
		PreMedianErrorRate:  preMedErr,
		PostMedianErrorRate: postMedErr,
		PreVersion:          preRows[len(preRows)-1].Version,
		PostVersion:         postRows[0].Version,
	}

	// Sustained elevation threshold: baseline median + max(configured delta, 3*MAD)
	threshold := preMedErr + math.Max(s.cfg.MinErrorRateDelta, 3*preMAD)

	onsetRow, hasOnset := findSustainedOnset(windowRows, threshold, s.cfg.MinSustainedPoints)
	now := time.Now().UTC()

	postLoc := fmt.Sprintf("rows %d-%d", postRows[0].RowNum, postRows[len(postRows)-1].RowNum)
	preLoc := fmt.Sprintf("rows %d-%d", preRows[0].RowNum, preRows[len(preRows)-1].RowNum)

	if !hasOnset {
		res.Findings = append(res.Findings, Finding{
			ID:            "ev-telemetry-obs-001",
			SpecialistID:  s.id,
			Role:          RoleTelemetry,
			Claim:         fmt.Sprintf("No sustained error-rate step change detected for %s (pre median %.2f%%, post median %.2f%%)", input.Service, preMedErr*100, postMedErr*100),
			Support:       SupportInconclusive,
			Confidence:    string(evidence.ConfidenceMedium),
			EvidenceBasis: fmt.Sprintf("n_pre=%d, n_post=%d, threshold=%.2f%%", len(preRows), len(postRows), threshold*100),
			SourceType:    "attachment",
			SourceRef:     "metrics.csv",
			Locator:       postLoc,
			ObservedAt:    postRows[len(postRows)-1].Timestamp,
			CreatedAt:     now,
		})
		res.Unknowns = append(res.Unknowns, "telemetry shows no sustained error-rate crossing above threshold")
		return res, nil
	}

	// Pre-deploy onset contradicts deployment-associated regression
	if onsetRow.Timestamp.Before(input.DeployedAt) {
		res.Findings = append(res.Findings, Finding{
			ID:            "ev-telemetry-obs-001",
			SpecialistID:  s.id,
			Role:          RoleTelemetry,
			Claim:         fmt.Sprintf("Sustained error-rate elevation for %s began at %s BEFORE deployment at %s (pre median %.2f%% -> post median %.2f%%)", input.Service, onsetRow.Timestamp.Format(time.RFC3339), input.DeployedAt.Format(time.RFC3339), preMedErr*100, postMedErr*100),
			Support:       SupportContradicted,
			Confidence:    string(evidence.ConfidenceHigh),
			EvidenceBasis: fmt.Sprintf("onset row %d (%s < %s); n_pre=%d, n_post=%d, threshold=%.2f%%", onsetRow.RowNum, onsetRow.Timestamp.Format(time.RFC3339), input.DeployedAt.Format(time.RFC3339), len(preRows), len(postRows), threshold*100),
			SourceType:    "attachment",
			SourceRef:     "metrics.csv",
			Locator:       fmt.Sprintf("row %d (%s)", onsetRow.RowNum, preLoc),
			ObservedAt:    onsetRow.Timestamp,
			CreatedAt:     now,
		})
		return res, nil
	}

	// Post-deploy onset supports temporal association with deployment
	ratioDesc := ""
	if preMedErr > 0 {
		ratioDesc = fmt.Sprintf(" (%.1fx baseline)", postMedErr/preMedErr)
	}
	res.Findings = append(res.Findings, Finding{
		ID:            "ev-telemetry-obs-001",
		SpecialistID:  s.id,
		Role:          RoleTelemetry,
		Claim:         fmt.Sprintf("Error rate for %s rose from %.2f%% to %.2f%%%s starting at %s; p95 latency %.0fms -> %.0fms", input.Service, preMedErr*100, postMedErr*100, ratioDesc, onsetRow.Timestamp.Format(time.RFC3339), preMedLat, postMedLat),
		Support:       SupportSupported,
		Confidence:    string(evidence.ConfidenceHigh),
		EvidenceBasis: fmt.Sprintf("n_pre=%d (p95=%.2f%%), n_post=%d (p95=%.2f%%), onset row %d, sustained>=%d", len(preRows), preP95Err*100, len(postRows), postP95Err*100, onsetRow.RowNum, s.cfg.MinSustainedPoints),
		SourceType:    "attachment",
		SourceRef:     "metrics.csv",
		Locator:       fmt.Sprintf("row %d; %s", onsetRow.RowNum, postLoc),
		ObservedAt:    onsetRow.Timestamp,
		CreatedAt:     now,
	})

	return res, nil
}

// ToEvidence converts a TelemetrySpecialist Result into canonical evidence.Evidence items.
func ToEvidence(res Result, deployedAt time.Time) []evidence.Evidence {
	var out []evidence.Evidence
	for _, f := range res.Findings {
		ev := evidence.Evidence{
			ID:         f.ID,
			Specialist: f.SpecialistID,
			Claim:      f.Claim,
			Kind:       evidence.KindObservation,
			Source: evidence.Source{
				Type:      f.SourceType,
				Reference: f.SourceRef,
				Locator:   f.Locator,
			},
			ObservedAt: f.ObservedAt,
			CreatedAt:  f.CreatedAt,
			Confidence: evidence.Confidence{
				Label: evidence.ConfidenceLabel(f.Confidence),
				Basis: f.EvidenceBasis,
			},
		}
		if f.Support == SupportSupported {
			ev.Supports = []string{evidence.HypothesisDeployRegression}
		} else if f.Support == SupportContradicted {
			ev.Contradicts = []string{evidence.HypothesisDeployRegression}
		}
		out = append(out, ev)

		// Add inference summarizing temporal association when supported or contradicted
		if f.Support == SupportSupported || f.Support == SupportContradicted {
			inf := evidence.Evidence{
				ID:         f.ID + "-inf",
				Specialist: f.SpecialistID,
				Claim:      fmt.Sprintf("Telemetry onset timing relative to deployment (%s) %s %s", deployedAt.Format(time.RFC3339), f.Support, evidence.HypothesisDeployRegression),
				Kind:       evidence.KindInference,
				Source:     ev.Source,
				ObservedAt: f.ObservedAt,
				CreatedAt:  f.CreatedAt,
				Confidence: ev.Confidence,
				DerivedFrom: []string{
					f.ID,
				},
			}
			if f.Support == SupportSupported {
				inf.Supports = []string{evidence.HypothesisDeployRegression}
			} else {
				inf.Contradicts = []string{evidence.HypothesisDeployRegression}
			}
			out = append(out, inf)
		}
	}
	return out
}

func parseMetricsCSV(raw []byte, targetService string) ([]metricRow, int, int, error) {
	// Strip UTF-8 BOM if exported from Excel or Google Sheets.
	trimmed := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	r := csv.NewReader(bytes.NewReader(trimmed))
	r.TrimLeadingSpace = true

	header, err := r.Read()
	if err != nil {
		return nil, 0, 0, fmt.Errorf("failed reading header: %w", err)
	}
	colIdx := make(map[string]int, len(header))
	for i, h := range header {
		colIdx[strings.ToLower(strings.TrimSpace(h))] = i
	}
	for _, req := range []string{"timestamp", "service", "error_rate", "p95_ms"} {
		if _, ok := colIdx[req]; !ok {
			return nil, 0, 0, fmt.Errorf("missing required column %q", req)
		}
	}

	var rows []metricRow
	var nonTarget, malformed int
	rowNum := 1 // 1 is header; first data row is 2

	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		rowNum++
		if err != nil {
			malformed++
			continue
		}
		if len(rec) < 4 {
			malformed++
			continue
		}

		svc := strings.TrimSpace(rec[colIdx["service"]])
		if svc != targetService {
			nonTarget++
			continue
		}

		ts, err := time.Parse(time.RFC3339, strings.TrimSpace(rec[colIdx["timestamp"]]))
		if err != nil {
			malformed++
			continue
		}
		errRate, err := strconv.ParseFloat(strings.TrimSpace(rec[colIdx["error_rate"]]), 64)
		if err != nil || math.IsNaN(errRate) || math.IsInf(errRate, 0) || errRate < 0 || errRate > 1 {
			malformed++
			continue
		}
		p95, err := strconv.ParseFloat(strings.TrimSpace(rec[colIdx["p95_ms"]]), 64)
		if err != nil || math.IsNaN(p95) || math.IsInf(p95, 0) || p95 < 0 {
			malformed++
			continue
		}

		var ver string
		if vIdx, ok := colIdx["version"]; ok && vIdx < len(rec) {
			ver = strings.TrimSpace(rec[vIdx])
		}

		rows = append(rows, metricRow{
			RowNum:    rowNum,
			Timestamp: ts.UTC(),
			Service:   svc,
			ErrorRate: errRate,
			P95Ms:     p95,
			Version:   ver,
		})
	}
	return rows, nonTarget, malformed, nil
}

func findSustainedOnset(rows []metricRow, threshold float64, minSustained int) (metricRow, bool) {
	streak := 0
	for i, r := range rows {
		if r.ErrorRate >= threshold {
			streak++
			if streak >= minSustained {
				return rows[i-minSustained+1], true
			}
		} else {
			streak = 0
		}
	}
	return metricRow{}, false
}

func extractErrors(rows []metricRow) []float64 {
	out := make([]float64, len(rows))
	for i, r := range rows {
		out[i] = r.ErrorRate
	}
	return out
}

func extractP95s(rows []metricRow) []float64 {
	out := make([]float64, len(rows))
	for i, r := range rows {
		out[i] = r.P95Ms
	}
	return out
}

func median(vals []float64) float64 {
	return percentile(vals, 0.50)
}

func percentile(vals []float64, p float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	cp := make([]float64, len(vals))
	copy(cp, vals)
	sort.Float64s(cp)
	if len(cp) == 1 {
		return cp[0]
	}
	idx := p * float64(len(cp)-1)
	lo := int(math.Floor(idx))
	hi := int(math.Ceil(idx))
	if lo == hi {
		return cp[lo]
	}
	frac := idx - float64(lo)
	return cp[lo]*(1-frac) + cp[hi]*frac
}

func mad(vals []float64, med float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	devs := make([]float64, len(vals))
	for i, v := range vals {
		devs[i] = math.Abs(v - med)
	}
	return median(devs)
}
