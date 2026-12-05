// Package remediation implements Quorum's deterministic remediation proposal
// builder, safety eligibility gate, single-use approval verification, and simulated
// executor (P3-04..P3-06, ADR-012, AGENTS.md Rule 14).
//
// This file (approval.go) implements the typed approval command parser and single-use,
// expiring, proposal-hash-bound Challenge verification store. Plain-language chat
// replies never bypass the typed command parser.
package remediation

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

var (
	// ErrProposalBlocked is returned when attempting to issue a challenge for a blocked proposal.
	ErrProposalBlocked = errors.New("cannot issue approval challenge for blocked proposal")

	// ErrChallengeNotFound is returned when no challenge exists for the target task ID.
	ErrChallengeNotFound = errors.New("approval challenge not found for task")

	// ErrChallengeConsumed is returned on replay of an already-used challenge.
	ErrChallengeConsumed = errors.New("approval challenge already consumed")

	// ErrChallengeExpired is returned when the challenge TTL has elapsed.
	ErrChallengeExpired = errors.New("approval challenge expired")

	// ErrUnauthorizedApprover is returned when installation, cloud, user, or context does not match owner.
	ErrUnauthorizedApprover = errors.New("unauthorized: caller does not match challenge owner or context")

	// ErrProposalHashMismatch is returned when the proposal changed after the challenge was issued.
	ErrProposalHashMismatch = errors.New("proposal hash mismatch: challenge is bound to a different proposal")

	// ErrInvalidCommand is returned when input does not match the strict typed ACK/APPROVE/REJECT syntax.
	ErrInvalidCommand = errors.New("invalid approval command: use exact typed APPROVE/ACK/REJECT syntax")

	// ErrInvalidCode is returned when the supplied confirmation code does not match the challenge code.
	ErrInvalidCode = errors.New("invalid confirmation code")

	// ErrMissingAdvisoryAck is returned when required advisory uncertainties have not been acknowledged.
	ErrMissingAdvisoryAck = errors.New("missing required advisory acknowledgement")
)

// CommandAction identifies the parsed typed approval action.
type CommandAction string

const (
	CommandApprove CommandAction = "APPROVE"
	CommandReject  CommandAction = "REJECT"
	CommandAck     CommandAction = "ACK"
)

// ParsedCommand represents a strictly parsed typed approval/acknowledgement/rejection command.
type ParsedCommand struct {
	Action CommandAction
	Code   string
	AckIDs []string
}

// ParseCommand strictly parses typed approval commands:
//   - APPROVE <CODE>
//   - APPROVE <CODE> ACK <id1>[,<id2>...]
//   - ACK <id1>[,<id2>...] APPROVE <CODE>
//   - ACK <id1>[,<id2>...]
//   - REJECT <CODE>
//
// Normalizes invisible Unicode spacing/zero-width characters, wrapping single backticks,
// and an optional leading `@Quorum` chat mention while rejecting all plain-language prose
// (e.g. "yes go ahead and rollback" or "please APPROVE CONFIRM-123").
func ParseCommand(input string) (ParsedCommand, error) {
	cleaned := normalizeCommandInput(input)
	tokens := strings.Fields(cleaned)
	if len(tokens) == 0 {
		return ParsedCommand{}, ErrInvalidCommand
	}
	if strings.EqualFold(tokens[0], "@quorum") || strings.EqualFold(tokens[0], "@quorum:") || strings.EqualFold(tokens[0], "@quorum,") {
		tokens = tokens[1:]
		if len(tokens) == 0 {
			return ParsedCommand{}, ErrInvalidCommand
		}
	}

	switch tokens[0] {
	case "APPROVE":
		if len(tokens) == 2 {
			return ParsedCommand{Action: CommandApprove, Code: tokens[1]}, nil
		}
		if len(tokens) == 4 && tokens[2] == "ACK" {
			acks := splitAckIDs(tokens[3])
			if len(acks) == 0 {
				return ParsedCommand{}, ErrInvalidCommand
			}
			return ParsedCommand{Action: CommandApprove, Code: tokens[1], AckIDs: acks}, nil
		}
		return ParsedCommand{}, ErrInvalidCommand

	case "ACK":
		if len(tokens) == 2 {
			acks := splitAckIDs(tokens[1])
			if len(acks) == 0 {
				return ParsedCommand{}, ErrInvalidCommand
			}
			return ParsedCommand{Action: CommandAck, AckIDs: acks}, nil
		}
		if len(tokens) == 4 && tokens[2] == "APPROVE" {
			acks := splitAckIDs(tokens[1])
			if len(acks) == 0 {
				return ParsedCommand{}, ErrInvalidCommand
			}
			return ParsedCommand{Action: CommandApprove, Code: tokens[3], AckIDs: acks}, nil
		}
		return ParsedCommand{}, ErrInvalidCommand

	case "REJECT":
		if len(tokens) == 2 {
			return ParsedCommand{Action: CommandReject, Code: tokens[1]}, nil
		}
		return ParsedCommand{}, ErrInvalidCommand

	default:
		return ParsedCommand{}, ErrInvalidCommand
	}
}

func normalizeCommandInput(input string) string {
	replacer := strings.NewReplacer(
		"\u00a0", " ",
		"\u2007", " ",
		"\u202f", " ",
		"\u200b", "",
		"\u200c", "",
		"\u200d", "",
		"\ufeff", "",
	)
	s := strings.TrimSpace(replacer.Replace(input))
	if len(s) >= 2 && strings.HasPrefix(s, "`") && strings.HasSuffix(s, "`") {
		s = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(s, "`"), "`"))
	}
	return s
}

func splitAckIDs(raw string) []string {
	parts := strings.Split(raw, ",")
	var out []string
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// Challenge binds a single-use approval code to tenant, user, context, task, proposal hash, and expiry.
type Challenge struct {
	Code                 string
	InstallationID       string
	CloudID              string
	UserAccountID        string
	ContextID            string
	TaskID               string
	ProposalHash         string
	Proposal             Proposal
	RequiredAdvisoryAcks []string
	AcknowledgedAdvisory map[string]bool
	CreatedAt            time.Time
	ExpiresAt            time.Time
	Consumed             bool
	Decision             string
}

// VerifyRequest supplies the authenticated caller context, target task/proposal, and typed command.
type VerifyRequest struct {
	InstallationID string
	CloudID        string
	UserAccountID  string
	ContextID      string
	TaskID         string
	ProposalHash   string
	CommandText    string
	Now            time.Time
}

// ApprovalStore manages single-use remediation approval challenges in memory.
type ApprovalStore struct {
	mu         sync.Mutex
	ttl        time.Duration
	challenges map[string]*Challenge // keyed by TaskID
}

// NewApprovalStore constructs an ApprovalStore with the configured challenge TTL.
func NewApprovalStore(ttl time.Duration) *ApprovalStore {
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	return &ApprovalStore{
		ttl:        ttl,
		challenges: make(map[string]*Challenge),
	}
}

// IssueChallenge creates and binds a single-use approval challenge for an eligible proposal.
// Refuses blocked proposals or proposals lacking a valid ProposalHash.
func (s *ApprovalStore) IssueChallenge(
	installationID, cloudID, userAccountID, contextID, taskID string,
	proposal Proposal,
) (*Challenge, error) {
	if proposal.Status != StatusEligible || strings.TrimSpace(proposal.ProposalHash) == "" {
		return nil, ErrProposalBlocked
	}
	if strings.TrimSpace(taskID) == "" || strings.TrimSpace(contextID) == "" {
		return nil, errors.New("taskID and contextID are required to issue challenge")
	}

	code := generateConfirmCode()
	now := time.Now().UTC()
	ch := &Challenge{
		Code:                 code,
		InstallationID:       installationID,
		CloudID:              cloudID,
		UserAccountID:        userAccountID,
		ContextID:            contextID,
		TaskID:               taskID,
		ProposalHash:         proposal.ProposalHash,
		Proposal:             proposal,
		RequiredAdvisoryAcks: append([]string(nil), proposal.AdvisoryAckRequired...),
		AcknowledgedAdvisory: make(map[string]bool),
		CreatedAt:            now,
		ExpiresAt:            now.Add(s.ttl),
	}

	s.mu.Lock()
	s.challenges[taskID] = ch
	s.mu.Unlock()

	return cloneChallenge(ch), nil
}

// GetChallenge returns a copy of the challenge bound to taskID, if any.
func (s *ApprovalStore) GetChallenge(taskID string) (*Challenge, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch, ok := s.challenges[taskID]
	if !ok {
		return nil, false
	}
	return cloneChallenge(ch), true
}

// VerifyAndConsume atomically validates caller identity, expiry, proposal hash, typed command,
// confirmation code, and advisory acknowledgements, consuming the challenge on APPROVE or REJECT.
func (s *ApprovalStore) VerifyAndConsume(req VerifyRequest) (*Challenge, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	ch, ok := s.challenges[req.TaskID]
	if !ok {
		return nil, ErrChallengeNotFound
	}
	if ch.Consumed {
		return nil, ErrChallengeConsumed
	}

	now := req.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if now.After(ch.ExpiresAt) {
		return nil, ErrChallengeExpired
	}

	if req.InstallationID != ch.InstallationID ||
		req.CloudID != ch.CloudID ||
		req.UserAccountID != ch.UserAccountID ||
		req.ContextID != ch.ContextID {
		return nil, ErrUnauthorizedApprover
	}

	if req.ProposalHash != ch.ProposalHash {
		return nil, ErrProposalHashMismatch
	}

	cmd, err := ParseCommand(req.CommandText)
	if err != nil {
		return nil, err
	}

	if cmd.Action == CommandAck {
		for _, id := range cmd.AckIDs {
			ch.AcknowledgedAdvisory[id] = true
		}
		cp := cloneChallenge(ch)
		cp.Decision = "ack_recorded"
		return cp, nil
	}

	if cmd.Code != ch.Code {
		return nil, ErrInvalidCode
	}

	if cmd.Action == CommandReject {
		ch.Consumed = true
		ch.Decision = "rejected"
		return cloneChallenge(ch), nil
	}

	// CommandApprove: record any inline ACKs, then verify all required advisory checks are acknowledged
	for _, id := range cmd.AckIDs {
		ch.AcknowledgedAdvisory[id] = true
	}
	var missing []string
	for _, reqID := range ch.RequiredAdvisoryAcks {
		if !ch.AcknowledgedAdvisory[reqID] {
			missing = append(missing, reqID)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%w: %s", ErrMissingAdvisoryAck, strings.Join(missing, ", "))
	}

	ch.Consumed = true
	ch.Decision = "approved"
	return cloneChallenge(ch), nil
}

// FormatExpectedCommand returns the exact typed command string the owner must enter.
func FormatExpectedCommand(code string, advisoryAcks []string) string {
	if len(advisoryAcks) == 0 {
		return fmt.Sprintf("APPROVE %s", code)
	}
	return fmt.Sprintf("APPROVE %s ACK %s", code, strings.Join(advisoryAcks, ","))
}

func generateConfirmCode() string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return "CONFIRM-" + strings.ToUpper(hex.EncodeToString(b))
}

func cloneChallenge(ch *Challenge) *Challenge {
	cp := *ch
	cp.RequiredAdvisoryAcks = append([]string(nil), ch.RequiredAdvisoryAcks...)
	cp.AcknowledgedAdvisory = make(map[string]bool, len(ch.AcknowledgedAdvisory))
	for k, v := range ch.AcknowledgedAdvisory {
		cp.AcknowledgedAdvisory[k] = v
	}
	return &cp
}

