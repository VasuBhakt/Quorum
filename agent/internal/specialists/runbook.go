// Package specialists defines Quorum's deterministic analytical specialists.
//
// This file (runbook.go) implements the Runbook Assessor (P2-06, docs/04 §5.3 & §7):
//   - Parses runbook.md for service match ("Applies to: <service>"), Symptoms, Diagnosis,
//     Mitigation/Rollback ordered procedure steps, Preconditions, Verification, and Limitations.
//   - Evaluates prerequisite check IDs against checks.json using the app's authoritative policy
//     (blocking vs advisory). An input checks.json file can never downgrade a blocking check or
//     invent new blocking rules.
//   - Reports "no applicable runbook" when runbook.md is absent or inapplicable.
//   - NEVER votes on or alters diagnostic cause support (SupportNotApplicable only).
package specialists

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"quorum/agent/internal/evidence"
)

const (
	// PrereqClassBlocking indicates a prerequisite that must be satisfied before proposal eligibility.
	PrereqClassBlocking = "blocking"
	// PrereqClassAdvisory indicates a prerequisite that may remain unknown with explicit acknowledgement.
	PrereqClassAdvisory = "advisory"

	// PrereqStatusSatisfied indicates verified evidence exists for the prerequisite.
	PrereqStatusSatisfied = "satisfied"
	// PrereqStatusUnsatisfied indicates the prerequisite check failed.
	PrereqStatusUnsatisfied = "unsatisfied"
	// PrereqStatusUnknown indicates missing or malformed prerequisite evidence.
	PrereqStatusUnknown = "unknown"
)

// RunbookConfig holds the authoritative recovery policy for RunbookSpecialist.
type RunbookConfig struct {
	BlockingChecks []string
	AdvisoryChecks []string
	AllowedActions []string
}

// DefaultRunbookConfig returns the default sample policy matching docs/04 Section 7.
func DefaultRunbookConfig() RunbookConfig {
	return RunbookConfig{
		BlockingChecks: []string{"db-compatibility-check"},
		AdvisoryChecks: []string{"notify-db-owner-notice"},
		AllowedActions: []string{"rollback", "mitigation"},
	}
}

// PrerequisiteResult records the policy classification and evidenced status of one prerequisite check.
type PrerequisiteResult struct {
	ID                string    `json:"id"`
	Class             string    `json:"class"`
	Status            string    `json:"status"`
	Source            string    `json:"source,omitempty"`
	Locator           string    `json:"locator,omitempty"`
	ObservedAt        time.Time `json:"observedAt,omitempty"`
	Basis             string    `json:"basis,omitempty"`
	DeclaredInRunbook bool      `json:"declaredInRunbook"`
}

// RunbookAssessment captures the full structured recovery evaluation produced by RunbookSpecialist.
// It is consumed by the correlation/proposal eligibility gate without ever influencing cause support.
type RunbookAssessment struct {
	Found           bool                 `json:"found"`
	Complete        bool                 `json:"complete"`
	Applicable      bool                 `json:"applicable"`
	Tested          bool                 `json:"tested"`
	AppliesTo       string               `json:"appliesTo,omitempty"`
	ActionName      string               `json:"actionName,omitempty"`
	ActionAllowed   bool                 `json:"actionAllowed"`
	Symptoms        []string             `json:"symptoms,omitempty"`
	Diagnosis       []string             `json:"diagnosis,omitempty"`
	ProcedureSteps  []string             `json:"procedureSteps,omitempty"`
	Verification    []string             `json:"verification,omitempty"`
	Limitations     []string             `json:"limitations,omitempty"`
	Preconditions   []PrerequisiteResult `json:"preconditions,omitempty"`
	MissingSections []string             `json:"missingSections,omitempty"`
	BlockingReasons []string             `json:"blockingReasons,omitempty"`
}

// RunbookSpecialist deterministically assesses recovery applicability and prerequisites.
// It strictly operates in RoleRunbook and never contributes to cause hypotheses.
type RunbookSpecialist struct {
	id  string
	cfg RunbookConfig
}

// NewRunbookSpecialist constructs a RunbookSpecialist with the authoritative policy config.
func NewRunbookSpecialist(cfg RunbookConfig) *RunbookSpecialist {
	if len(cfg.BlockingChecks) == 0 && len(cfg.AdvisoryChecks) == 0 {
		def := DefaultRunbookConfig()
		cfg.BlockingChecks = def.BlockingChecks
		cfg.AdvisoryChecks = def.AdvisoryChecks
	}
	if len(cfg.AllowedActions) == 0 {
		cfg.AllowedActions = DefaultRunbookConfig().AllowedActions
	}
	return &RunbookSpecialist{
		id:  "runbook-specialist",
		cfg: cfg,
	}
}

// ID returns the unique identifier of this specialist.
func (s *RunbookSpecialist) ID() string { return s.id }

// Role returns RoleRunbook (recovery-only; never votes on cause).
func (s *RunbookSpecialist) Role() Role { return RoleRunbook }

// Investigate implements the uniform Specialist interface by delegating to Assess.
func (s *RunbookSpecialist) Investigate(ctx context.Context, input Input) (Result, error) {
	_, res, err := s.Assess(ctx, input)
	return res, err
}

// Assess evaluates runbook.md and checks.json against the authoritative policy and returns
// both the structured RunbookAssessment and the provenance-backed Specialist Result.
func (s *RunbookSpecialist) Assess(ctx context.Context, input Input) (RunbookAssessment, Result, error) {
	res := Result{
		SpecialistID: s.id,
		Role:         RoleRunbook,
		Health:       HealthSucceeded,
	}
	assessment := RunbookAssessment{
		Tested: false, // Found procedures are never assumed tested without a separate verified test record
	}

	if err := ctx.Err(); err != nil {
		return assessment, res, err
	}

	rawRunbook, hasRunbook := input.Attachments["runbook.md"]
	if !hasRunbook || len(bytes.TrimSpace(rawRunbook)) == 0 {
		assessment.BlockingReasons = append(assessment.BlockingReasons, "no applicable runbook")
		res.Unknowns = append(res.Unknowns, "no applicable runbook")
		res.Assessment = &assessment
	return assessment, res, nil
	}

	assessment.Found = true
	parsed := parseRunbookMarkdown(string(rawRunbook))
	assessment.AppliesTo = parsed.appliesTo
	assessment.ActionName = parsed.actionName
	assessment.Symptoms = parsed.symptoms
	assessment.Diagnosis = parsed.diagnosis
	assessment.ProcedureSteps = parsed.procedureSteps
	assessment.Verification = parsed.verification
	assessment.Limitations = parsed.limitations

	// Verify all required sections from docs/04 §3
	if len(parsed.symptoms) == 0 {
		assessment.MissingSections = append(assessment.MissingSections, "Symptoms")
	}
	if len(parsed.diagnosis) == 0 {
		assessment.MissingSections = append(assessment.MissingSections, "Diagnosis")
	}
	if len(parsed.procedureSteps) == 0 {
		assessment.MissingSections = append(assessment.MissingSections, "Mitigation/Rollback")
	}
	if len(parsed.preconditionIDs) == 0 && len(parsed.rawPreconditions) == 0 {
		assessment.MissingSections = append(assessment.MissingSections, "Preconditions")
	}
	if len(parsed.verification) == 0 {
		assessment.MissingSections = append(assessment.MissingSections, "Verification")
	}
	if len(parsed.limitations) == 0 {
		assessment.MissingSections = append(assessment.MissingSections, "Limitations")
	}

	assessment.Complete = len(assessment.MissingSections) == 0
	if !assessment.Complete {
		msg := fmt.Sprintf("runbook.md missing required sections or items: %s", strings.Join(assessment.MissingSections, ", "))
		assessment.BlockingReasons = append(assessment.BlockingReasons, msg)
		res.Unknowns = append(res.Unknowns, msg)
	}

	// Verify service match
	serviceMatches := false
	if strings.TrimSpace(input.Service) == "" {
		msg := "target service is unknown; cannot verify runbook applicability"
		assessment.BlockingReasons = append(assessment.BlockingReasons, msg)
		res.Unknowns = append(res.Unknowns, msg)
	} else if strings.TrimSpace(parsed.appliesTo) == "" {
		msg := "runbook.md missing 'Applies to: <service>' declaration"
		assessment.BlockingReasons = append(assessment.BlockingReasons, msg)
		res.Unknowns = append(res.Unknowns, msg)
	} else if !strings.EqualFold(strings.TrimSpace(parsed.appliesTo), strings.TrimSpace(input.Service)) {
		msg := fmt.Sprintf("runbook applies to %q, not target service %q", parsed.appliesTo, input.Service)
		assessment.BlockingReasons = append(assessment.BlockingReasons, msg)
		res.Unknowns = append(res.Unknowns, msg)
	} else {
		serviceMatches = true
	}

	// Verify action is in simulation allow-list
	for _, allowed := range s.cfg.AllowedActions {
		if strings.EqualFold(allowed, assessment.ActionName) && assessment.ActionName != "" {
			assessment.ActionAllowed = true
			break
		}
	}
	if assessment.ActionName != "" && !assessment.ActionAllowed {
		msg := fmt.Sprintf("runbook action %q is not in simulation allow-list", assessment.ActionName)
		assessment.BlockingReasons = append(assessment.BlockingReasons, msg)
		res.Unknowns = append(res.Unknowns, msg)
	}

	assessment.Applicable = assessment.Found && assessment.Complete && serviceMatches

	// Build authoritative policy map
	policyClass := make(map[string]string)
	orderedPolicyIDs := make([]string, 0, len(s.cfg.BlockingChecks)+len(s.cfg.AdvisoryChecks))
	for _, id := range s.cfg.BlockingChecks {
		if _, exists := policyClass[id]; !exists {
			orderedPolicyIDs = append(orderedPolicyIDs, id)
		}
		policyClass[id] = PrereqClassBlocking
	}
	for _, id := range s.cfg.AdvisoryChecks {
		if _, exists := policyClass[id]; !exists {
			orderedPolicyIDs = append(orderedPolicyIDs, id)
			policyClass[id] = PrereqClassAdvisory
		}
	}

	declaredSet := make(map[string]bool, len(parsed.preconditionIDs))
	for _, id := range parsed.preconditionIDs {
		declaredSet[id] = true
		if _, known := policyClass[id]; !known {
			msg := fmt.Sprintf("runbook declares precondition %q not in authoritative policy", id)
			res.Unknowns = append(res.Unknowns, msg)
		}
	}

	// Parse checks.json if present
	rawChecks, hasChecks := input.Attachments["checks.json"]
	parsedChecks := make(map[string]PrerequisiteResult)
	var latestCheckTime time.Time

	if hasChecks && len(bytes.TrimSpace(rawChecks)) > 0 {
		var cf checksFile
		if err := json.Unmarshal(rawChecks, &cf); err != nil {
			msg := fmt.Sprintf("checks.json parse error: %v", err)
			assessment.BlockingReasons = append(assessment.BlockingReasons, msg)
			res.Unknowns = append(res.Unknowns, msg)
		} else {
			for i, chk := range cf.Checks {
				pClass, allowed := policyClass[chk.ID]
				if !allowed {
					res.Unknowns = append(res.Unknowns, fmt.Sprintf("unknown check ID in checks.json: %s", chk.ID))
					continue
				}
				if pClass == PrereqClassBlocking && strings.EqualFold(chk.Classification, PrereqClassAdvisory) {
					res.Unknowns = append(res.Unknowns, fmt.Sprintf("checks.json attempted to classify blocking check %q as advisory; policy enforced blocking", chk.ID))
				}

				pr := PrerequisiteResult{
					ID:                chk.ID,
					Class:             pClass, // Authoritative policy only
					Status:            PrereqStatusUnknown,
					DeclaredInRunbook: declaredSet[chk.ID],
				}

				switch strings.ToLower(strings.TrimSpace(chk.Status)) {
				case PrereqStatusSatisfied:
					if chk.Evidence == nil ||
						strings.TrimSpace(chk.Evidence.Source) == "" ||
						strings.TrimSpace(chk.Evidence.Locator) == "" ||
						strings.TrimSpace(chk.Evidence.Basis) == "" {
						res.Unknowns = append(res.Unknowns, fmt.Sprintf("malformed prerequisite evidence for %s at checks[%d]", chk.ID, i))
						pr.Status = PrereqStatusUnknown
					} else {
						obsTime, err := time.Parse(time.RFC3339, strings.TrimSpace(chk.Evidence.ObservedAt))
						if err != nil {
							res.Unknowns = append(res.Unknowns, fmt.Sprintf("invalid observedAt for %s at checks[%d]: %v", chk.ID, i, err))
							pr.Status = PrereqStatusUnknown
						} else {
							pr.Status = PrereqStatusSatisfied
							pr.Source = chk.Evidence.Source
							pr.Locator = chk.Evidence.Locator
							pr.ObservedAt = obsTime
							pr.Basis = chk.Evidence.Basis
							if obsTime.After(latestCheckTime) {
								latestCheckTime = obsTime
							}
						}
					}
				case PrereqStatusUnsatisfied:
					pr.Status = PrereqStatusUnsatisfied
					if chk.Evidence != nil {
						pr.Source = chk.Evidence.Source
						pr.Locator = chk.Evidence.Locator
						pr.Basis = chk.Evidence.Basis
					}
				default:
					pr.Status = PrereqStatusUnknown
				}

				parsedChecks[chk.ID] = pr
			}
		}
	} else {
		res.Unknowns = append(res.Unknowns, "checks.json is missing or empty; prerequisite statuses remain unknown")
	}

	// Materialize final Preconditions slice for every policy-declared check
	var satisfiedCount, blockingFailures int
	for _, id := range orderedPolicyIDs {
		pr, ok := parsedChecks[id]
		if !ok {
			pr = PrerequisiteResult{
				ID:                id,
				Class:             policyClass[id],
				Status:            PrereqStatusUnknown,
				DeclaredInRunbook: declaredSet[id],
			}
		}
		assessment.Preconditions = append(assessment.Preconditions, pr)

		if pr.Status == PrereqStatusSatisfied {
			satisfiedCount++
		}
		if pr.Class == PrereqClassBlocking && pr.Status != PrereqStatusSatisfied {
			blockingFailures++
			assessment.BlockingReasons = append(assessment.BlockingReasons, fmt.Sprintf("blocking prerequisite %s is %s", pr.ID, pr.Status))
		}
		if pr.Class == PrereqClassAdvisory && pr.Status != PrereqStatusSatisfied {
			res.Unknowns = append(res.Unknowns, fmt.Sprintf("advisory prerequisite %s is %s (requires owner acknowledgement)", pr.ID, pr.Status))
		}
	}

	now := time.Now().UTC()
	obsAt := latestCheckTime
	if obsAt.IsZero() {
		if !input.DeployedAt.IsZero() {
			obsAt = input.DeployedAt
		} else {
			obsAt = now
		}
	}

	// Emit provenance-backed findings with SupportNotApplicable (never votes on cause!)
	res.Findings = append(res.Findings, Finding{
		ID:            "ev-runbook-001",
		SpecialistID:  s.id,
		Role:          RoleRunbook,
		Claim:         fmt.Sprintf("Runbook assessment: found=%t complete=%t applicable=%t tested=%t action=%s steps=%d", assessment.Found, assessment.Complete, assessment.Applicable, assessment.Tested, assessment.ActionName, len(assessment.ProcedureSteps)),
		Support:       SupportNotApplicable,
		Confidence:    string(evidence.ConfidenceHigh),
		EvidenceBasis: fmt.Sprintf("parsed runbook.md (%d lines); appliesTo=%q; missingSections=%d", parsed.lineCount, assessment.AppliesTo, len(assessment.MissingSections)),
		SourceType:    "attachment",
		SourceRef:     "runbook.md",
		Locator:       fmt.Sprintf("lines 1-%d", parsed.lineCount),
		ObservedAt:    obsAt,
		CreatedAt:     now,
	})

	if hasChecks && len(bytes.TrimSpace(rawChecks)) > 0 {
		res.Findings = append(res.Findings, Finding{
			ID:            "ev-runbook-002",
			SpecialistID:  s.id,
			Role:          RoleRunbook,
			Claim:         fmt.Sprintf("Prerequisite checks evaluated: %d/%d satisfied, %d blocking failures", satisfiedCount, len(assessment.Preconditions), blockingFailures),
			Support:       SupportNotApplicable,
			Confidence:    string(evidence.ConfidenceHigh),
			EvidenceBasis: fmt.Sprintf("evaluated %d policy prerequisites against checks.json", len(assessment.Preconditions)),
			SourceType:    "attachment",
			SourceRef:     "checks.json",
			Locator:       "checks",
			ObservedAt:    obsAt,
			CreatedAt:     now,
		})
	}

	res.Assessment = &assessment
	return assessment, res, nil
}

type checksFile struct {
	Checks []checkEntry `json:"checks"`
}

type checkEntry struct {
	ID             string         `json:"id"`
	Classification string         `json:"classification"`
	Status         string         `json:"status"`
	Evidence       *checkEvidence `json:"evidence"`
}

type checkEvidence struct {
	Source     string `json:"source"`
	Locator    string `json:"locator"`
	ObservedAt string `json:"observedAt"`
	Basis      string `json:"basis"`
}

type parsedRunbook struct {
	lineCount        int
	appliesTo        string
	actionName       string
	symptoms         []string
	diagnosis        []string
	procedureSteps   []string
	rawPreconditions []string
	preconditionIDs  []string
	verification     []string
	limitations      []string
}

var (
	reOrderedStep    = regexp.MustCompile(`^\d+\.\s+(.+)$`)
	reBulletItem     = regexp.MustCompile(`^[-*]\s+(.+)$`)
	reBacktickID     = regexp.MustCompile("`([a-z0-9][a-z0-9-]+)`")
	reKebabPrefixID  = regexp.MustCompile(`^([a-z0-9]+(?:-[a-z0-9]+)+)\b`)
	reAppliesToClean = regexp.MustCompile(`(?i)^\*{0,2}applies\s+to\*{0,2}\s*:\s*\*{0,2}([^*\n]+)\*{0,2}$`)
)

func parseRunbookMarkdown(content string) parsedRunbook {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	out := parsedRunbook{
		lineCount: len(lines),
	}

	section := ""
	for _, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			continue
		}

		// Extract Applies to: <service>
		if m := reAppliesToClean.FindStringSubmatch(trimmed); len(m) == 2 {
			out.appliesTo = strings.TrimSpace(strings.Trim(m[1], "`"))
			continue
		}

		// Detect markdown headings (#, ##, ###)
		if strings.HasPrefix(trimmed, "#") {
			heading := strings.ToLower(strings.TrimSpace(strings.TrimLeft(trimmed, "#")))
			switch {
			case strings.Contains(heading, "symptom"):
				section = "symptoms"
			case strings.Contains(heading, "diagnos"):
				section = "diagnosis"
			case strings.Contains(heading, "rollback"):
				section = "procedure"
				out.actionName = "rollback"
			case strings.Contains(heading, "mitigation"):
				section = "procedure"
				if out.actionName == "" {
					out.actionName = "mitigation"
				}
			case strings.Contains(heading, "precondition") || strings.Contains(heading, "prerequisit"):
				section = "preconditions"
			case strings.Contains(heading, "verif"):
				section = "verification"
			case strings.Contains(heading, "limit"):
				section = "limitations"
			default:
				section = ""
			}
			continue
		}

		// Collect section items
		switch section {
		case "symptoms":
			out.symptoms = append(out.symptoms, stripListPrefix(trimmed))
		case "diagnosis":
			out.diagnosis = append(out.diagnosis, stripListPrefix(trimmed))
		case "procedure":
			if m := reOrderedStep.FindStringSubmatch(trimmed); len(m) == 2 {
				out.procedureSteps = append(out.procedureSteps, strings.TrimSpace(m[1]))
			}
		case "preconditions":
			item := stripListPrefix(trimmed)
			out.rawPreconditions = append(out.rawPreconditions, item)
			if id := extractCheckID(item); id != "" {
				out.preconditionIDs = append(out.preconditionIDs, id)
			}
		case "verification":
			out.verification = append(out.verification, stripListPrefix(trimmed))
		case "limitations":
			out.limitations = append(out.limitations, stripListPrefix(trimmed))
		}
	}

	return out
}

func stripListPrefix(s string) string {
	if m := reOrderedStep.FindStringSubmatch(s); len(m) == 2 {
		return strings.TrimSpace(m[1])
	}
	if m := reBulletItem.FindStringSubmatch(s); len(m) == 2 {
		return strings.TrimSpace(m[1])
	}
	return s
}

func extractCheckID(line string) string {
	if m := reBacktickID.FindStringSubmatch(line); len(m) == 2 {
		return m[1]
	}
	if m := reKebabPrefixID.FindStringSubmatch(strings.ToLower(line)); len(m) == 2 {
		return m[1]
	}
	return ""
}
