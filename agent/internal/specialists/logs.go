// Package specialists defines Quorum's deterministic analytical specialists.
//
// This file (logs.go) implements the Log Specialist (P2-05, docs/04 §5.2):
//   - Parses logs.jsonl line-by-line with 1-based line numbers
//   - Counts invalid/malformed lines and captures a bounded sample of line numbers
//   - Filters to target service and error-level records
//   - Normalizes volatile values (UUIDs, IPs, hex strings, numeric IDs) into stable signatures
//   - Detects new post-deployment signatures exceeding configured count and share thresholds
//   - Emits provenance-backed findings without exposing raw unredacted log payloads
package specialists

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"quorum/agent/internal/evidence"
)

// LogsConfig holds all configurable thresholds for LogsSpecialist.
type LogsConfig struct {
	MinPostErrors           int
	MinSignatureCount       int
	MinShare                float64
	MaxMalformedLineSamples int
	MaxMalformedRate        float64
}

// DefaultLogsConfig returns safe defaults matching config.Load().
func DefaultLogsConfig() LogsConfig {
	return LogsConfig{
		MinPostErrors:           5,
		MinSignatureCount:       3,
		MinShare:                0.30,
		MaxMalformedLineSamples: 5,
		MaxMalformedRate:        0.25,
	}
}

var (
	uuidRe = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	ipRe   = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}(?::\d+)?\b`)
	hexRe  = regexp.MustCompile(`(?i)\b0x[0-9a-f]+\b|\b[0-9a-f]{16,}\b`)
	numRe  = regexp.MustCompile(`\b\d+\b`)
)

// NormalizeLogSignature strips volatile identifiers (UUIDs, IPs, hex hashes, numbers)
// so structurally identical error messages cluster deterministically without leaking IDs.
func NormalizeLogSignature(msg string) string {
	s := strings.TrimSpace(msg)
	s = uuidRe.ReplaceAllString(s, "<UUID>")
	s = ipRe.ReplaceAllString(s, "<IP>")
	s = hexRe.ReplaceAllString(s, "<HEX>")
	s = numRe.ReplaceAllString(s, "<NUM>")
	return s
}

type logEntry struct {
	Timestamp string `json:"timestamp"`
	Level     string `json:"level"`
	Service   string `json:"service"`
	Message   string `json:"message"`
	Version   string `json:"version,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

type sigStats struct {
	Signature string
	PreCount  int
	PostCount int
	FirstPost time.Time
	PostLines []int
}

// LogsSpecialist deterministically clusters logs.jsonl error signatures around deployed_at.
type LogsSpecialist struct {
	id  string
	cfg LogsConfig
}

// NewLogsSpecialist constructs a LogsSpecialist with the supplied config.
func NewLogsSpecialist(cfg LogsConfig) *LogsSpecialist {
	if cfg.MinPostErrors <= 0 {
		cfg.MinPostErrors = 5
	}
	if cfg.MinSignatureCount <= 0 {
		cfg.MinSignatureCount = 3
	}
	if cfg.MinShare <= 0 {
		cfg.MinShare = 0.30
	}
	if cfg.MaxMalformedLineSamples <= 0 {
		cfg.MaxMalformedLineSamples = 5
	}
	if cfg.MaxMalformedRate <= 0 {
		cfg.MaxMalformedRate = 0.25
	}
	return &LogsSpecialist{
		id:  "logs-specialist",
		cfg: cfg,
	}
}

// ID returns the unique identifier of this specialist.
func (s *LogsSpecialist) ID() string { return s.id }

// Role returns RoleLogs (participates in cause quorum).
func (s *LogsSpecialist) Role() Role { return RoleLogs }

// Investigate parses logs.jsonl, clusters normalized error signatures, and checks for
// material new post-deployment error signatures.
func (s *LogsSpecialist) Investigate(ctx context.Context, input Input) (Result, error) {
	res := Result{
		SpecialistID: s.id,
		Role:         RoleLogs,
		Health:       HealthSucceeded,
	}

	if err := ctx.Err(); err != nil {
		return res, err
	}

	rawLogs, ok := input.Attachments["logs.jsonl"]
	if !ok || len(bytes.TrimSpace(rawLogs)) == 0 {
		res.Unknowns = append(res.Unknowns, "logs.jsonl is missing or empty")
		return res, nil
	}
	if strings.TrimSpace(input.Service) == "" {
		res.Unknowns = append(res.Unknowns, "target service is unknown; cannot filter logs.jsonl")
		return res, nil
	}
	if input.DeployedAt.IsZero() {
		res.Unknowns = append(res.Unknowns, "deployed_at timestamp is unknown; cannot split pre/post log windows")
		return res, nil
	}

	scanner := bufio.NewScanner(bytes.NewReader(rawLogs))
	// Support lines up to 256 KiB
	scanner.Buffer(make([]byte, 0, 64*1024), 256*1024)

	var totalLines, malformedCount, totalPostErrors int
	var malformedSample []string
	bySig := make(map[string]*sigStats)

	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		totalLines++

		var entry logEntry
		if err := json.Unmarshal(line, &entry); err != nil ||
			strings.TrimSpace(entry.Timestamp) == "" ||
			strings.TrimSpace(entry.Service) == "" ||
			strings.TrimSpace(entry.Message) == "" {
			malformedCount++
			if len(malformedSample) < s.cfg.MaxMalformedLineSamples {
				malformedSample = append(malformedSample, strconv.Itoa(lineNum))
			}
			continue
		}

		ts, err := time.Parse(time.RFC3339, strings.TrimSpace(entry.Timestamp))
		if err != nil {
			malformedCount++
			if len(malformedSample) < s.cfg.MaxMalformedLineSamples {
				malformedSample = append(malformedSample, strconv.Itoa(lineNum))
			}
			continue
		}
		ts = ts.UTC()

		if strings.TrimSpace(entry.Service) != input.Service {
			continue
		}
		if !isErrorLevel(entry.Level) {
			continue
		}

		sig := NormalizeLogSignature(entry.Message)
		st, exists := bySig[sig]
		if !exists {
			st = &sigStats{Signature: sig}
			bySig[sig] = st
		}

		if ts.Before(input.DeployedAt) {
			st.PreCount++
		} else {
			st.PostCount++
			totalPostErrors++
			if st.FirstPost.IsZero() || ts.Before(st.FirstPost) {
				st.FirstPost = ts
			}
			st.PostLines = append(st.PostLines, lineNum)
		}
	}

	if err := scanner.Err(); err != nil {
		res.Unknowns = append(res.Unknowns, fmt.Sprintf("logs.jsonl read error: %v", err))
		return res, nil
	}

	if malformedCount > 0 {
		res.Unknowns = append(res.Unknowns, fmt.Sprintf(
			"malformed JSONL lines: %d of %d (sample lines: %s)",
			malformedCount, totalLines, strings.Join(malformedSample, ","),
		))
	}

	if totalLines == 0 {
		res.Unknowns = append(res.Unknowns, "logs.jsonl contained no parseable entries")
		return res, nil
	}
	if float64(malformedCount)/float64(totalLines) > s.cfg.MaxMalformedRate {
		res.Unknowns = append(res.Unknowns, fmt.Sprintf(
			"malformed JSONL rate %.0f%% exceeds threshold %.0f%%",
			(float64(malformedCount)/float64(totalLines))*100, s.cfg.MaxMalformedRate*100,
		))
		return res, nil
	}

	if totalPostErrors < s.cfg.MinPostErrors {
		res.Unknowns = append(res.Unknowns, fmt.Sprintf(
			"insufficient post-deploy error logs for %s (%d < %d)",
			input.Service, totalPostErrors, s.cfg.MinPostErrors,
		))
		return res, nil
	}

	// Collect signatures first seen post-deployment
	var newSigs []*sigStats
	for _, st := range bySig {
		if st.PreCount == 0 && st.PostCount > 0 {
			newSigs = append(newSigs, st)
		}
	}
	sort.Slice(newSigs, func(i, j int) bool {
		if newSigs[i].PostCount != newSigs[j].PostCount {
			return newSigs[i].PostCount > newSigs[j].PostCount
		}
		return newSigs[i].Signature < newSigs[j].Signature
	})

	now := time.Now().UTC()
	if len(newSigs) == 0 {
		res.Findings = append(res.Findings, Finding{
			ID:            "ev-logs-obs-001",
			SpecialistID:  s.id,
			Role:          RoleLogs,
			Claim:         fmt.Sprintf("No new post-deployment error signature emerged for %s across %d post-deploy errors", input.Service, totalPostErrors),
			Support:       SupportInconclusive,
			Confidence:    string(evidence.ConfidenceMedium),
			EvidenceBasis: fmt.Sprintf("n_post_errors=%d, new_signatures=0", totalPostErrors),
			SourceType:    "attachment",
			SourceRef:     "logs.jsonl",
			Locator:       fmt.Sprintf("lines 1-%d", lineNum),
			ObservedAt:    input.DeployedAt,
			CreatedAt:     now,
		})
		res.Unknowns = append(res.Unknowns, "all dominant post-deploy error signatures were already present pre-deploy")
		return res, nil
	}

	top := newSigs[0]
	share := float64(top.PostCount) / float64(totalPostErrors)
	locator := formatLineLocator(top.PostLines, 5)

	if top.PostCount < s.cfg.MinSignatureCount || share < s.cfg.MinShare {
		res.Findings = append(res.Findings, Finding{
			ID:            "ev-logs-obs-001",
			SpecialistID:  s.id,
			Role:          RoleLogs,
			Claim:         fmt.Sprintf("New post-deploy signature %q appeared %d/%d times (%.0f%%), below significance thresholds", top.Signature, top.PostCount, totalPostErrors, share*100),
			Support:       SupportInconclusive,
			Confidence:    string(evidence.ConfidenceLow),
			EvidenceBasis: fmt.Sprintf("count=%d/%d (min=%d), share=%.2f (min=%.2f)", top.PostCount, totalPostErrors, s.cfg.MinSignatureCount, share, s.cfg.MinShare),
			SourceType:    "attachment",
			SourceRef:     "logs.jsonl",
			Locator:       locator,
			ObservedAt:    top.FirstPost,
			CreatedAt:     now,
		})
		res.Unknowns = append(res.Unknowns, "new post-deploy log signature did not meet minimum count/share threshold")
		return res, nil
	}

	res.Findings = append(res.Findings, Finding{
		ID:            "ev-logs-obs-001",
		SpecialistID:  s.id,
		Role:          RoleLogs,
		Claim:         fmt.Sprintf("New post-deploy error signature %q accounts for %.0f%% (%d/%d) of %s errors", top.Signature, share*100, top.PostCount, totalPostErrors, input.Service),
		Support:       SupportSupported,
		Confidence:    string(evidence.ConfidenceHigh),
		EvidenceBasis: fmt.Sprintf("pre_count=0, post_count=%d/%d (%.0f%% share), first_seen=%s", top.PostCount, totalPostErrors, share*100, top.FirstPost.Format(time.RFC3339)),
		SourceType:    "attachment",
		SourceRef:     "logs.jsonl",
		Locator:       locator,
		ObservedAt:    top.FirstPost,
		CreatedAt:     now,
	})

	return res, nil
}

func isErrorLevel(level string) bool {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "error", "err", "fatal", "critical":
		return true
	default:
		return false
	}
}

func formatLineLocator(lines []int, maxSample int) string {
	if len(lines) == 0 {
		return "lines none"
	}
	limit := len(lines)
	if limit > maxSample {
		limit = maxSample
	}
	parts := make([]string, limit)
	for i := 0; i < limit; i++ {
		parts[i] = strconv.Itoa(lines[i])
	}
	if len(lines) > maxSample {
		return fmt.Sprintf("lines %s (+%d more)", strings.Join(parts, ","), len(lines)-maxSample)
	}
	return "lines " + strings.Join(parts, ",")
}
