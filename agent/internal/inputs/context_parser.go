// Package inputs defines the uniform InputProvider interface and concrete adapters.
//
// This file (context_parser.go) deterministically extracts the documented "Quorum context"
// key-value block (service, deployment, deployed_at) from plain text or Jira ADF descriptions
// per docs/04-SPECIALISTS-AND-EVIDENCE.md Section 2. Missing values become explicit unknowns.
package inputs

import (
	"encoding/json"
	"strings"
	"time"
)

// ParsedContext holds the deterministic fields extracted from an issue description.
type ParsedContext struct {
	Service    string
	Deployment string
	DeployedAt time.Time
	Unknowns   []string
}

// ParseQuorumContext extracts documented keys (service, deployment, deployed_at) from raw
// description text. Only documented keys are parsed; missing or invalid values produce
// explicit unknowns rather than guesses.
func ParseQuorumContext(description string) ParsedContext {
	var out ParsedContext

	lines := strings.Split(description, "\n")
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		line = strings.TrimLeft(line, "-*• \t")
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		key := strings.ToLower(strings.Trim(strings.TrimSpace(line[:colon]), "`*\"'"))
		val := strings.Trim(strings.TrimSpace(line[colon+1:]), "`")

		switch key {
		case "service":
			if val != "" {
				out.Service = val
			}
		case "deployment":
			if val != "" {
				out.Deployment = val
			}
		case "deployed_at":
			if val != "" {
				if ts, err := time.Parse(time.RFC3339, val); err == nil {
					out.DeployedAt = ts.UTC()
				} else {
					out.Unknowns = append(out.Unknowns, "deployed_at is not valid RFC3339")
				}
			}
		}
	}

	if out.Service == "" {
		out.Unknowns = append(out.Unknowns, "service is unknown (missing from Quorum context)")
	}
	if out.Deployment == "" {
		out.Unknowns = append(out.Unknowns, "deployment is unknown (missing from Quorum context)")
	}
	if out.DeployedAt.IsZero() {
		out.Unknowns = append(out.Unknowns, "deployed_at is unknown or invalid")
	}

	return out
}

// ExtractPlainTextFromDescription converts either a plain string or a Jira Cloud REST v3
// Atlassian Document Format (ADF) JSON object into newline-separated plain text.
func ExtractPlainTextFromDescription(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var asString string
	if err := json.Unmarshal(raw, &asString); err == nil {
		return asString
	}

	var adfNode struct {
		Type    string            `json:"type"`
		Text    string            `json:"text"`
		Content []json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(raw, &adfNode); err != nil {
		return ""
	}

	if adfNode.Type == "text" {
		return adfNode.Text
	}
	if adfNode.Type == "hardBreak" {
		return "\n"
	}

	var sb strings.Builder
	for i, child := range adfNode.Content {
		childText := ExtractPlainTextFromDescription(child)
		if childText == "" {
			continue
		}
		if i > 0 && (adfNode.Type == "doc" || adfNode.Type == "paragraph" || adfNode.Type == "codeBlock") {
			if sb.Len() > 0 && !strings.HasSuffix(sb.String(), "\n") {
				sb.WriteByte('\n')
			}
		}
		sb.WriteString(childText)
	}
	return sb.String()
}
