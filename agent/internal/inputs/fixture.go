// Package inputs defines the uniform InputProvider interface and concrete adapters.
//
// This file (fixture.go) implements FixtureAdapter, allowing tests and the default
// sample incident demo to run the exact same specialist code without live Jira calls.
package inputs

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// FixtureAdapter loads incident context and attachments from a local fixture directory
// (e.g. fixtures/default/) while implementing the exact same InputProvider contract as JiraAdapter.
type FixtureAdapter struct {
	dir                string
	maxAttachmentBytes int64
}

// NewFixtureAdapter creates a FixtureAdapter reading from dir.
func NewFixtureAdapter(dir string, maxAttachmentBytes int64) *FixtureAdapter {
	if maxAttachmentBytes <= 0 {
		maxAttachmentBytes = 5 * 1024 * 1024
	}
	return &FixtureAdapter{
		dir:                dir,
		maxAttachmentBytes: maxAttachmentBytes,
	}
}

// Fetch reads optional issue.txt (for summary & Quorum context) and target attachments
// from the fixture directory. Missing files become typed AccessNotFound issues.
func (f *FixtureAdapter) Fetch(_ context.Context, req IssueRequest) (*InputBundle, error) {
	bundle := &InputBundle{
		IssueKey:    req.IssueKey,
		Summary:     "Fixture incident " + req.IssueKey,
		Attachments: make(map[string][]byte),
	}

	// Parse issue.txt if present using the exact same context parser as JiraAdapter
	if descBytes, err := os.ReadFile(filepath.Join(f.dir, "issue.txt")); err == nil {
		parsed := ParseQuorumContext(string(descBytes))
		bundle.Service = parsed.Service
		bundle.Deployment = parsed.Deployment
		bundle.DeployedAt = parsed.DeployedAt
		bundle.Unknowns = append(bundle.Unknowns, parsed.Unknowns...)
	}

	targets := req.TargetFiles
	if len(targets) == 0 {
		targets = DefaultTargetAttachments
	}

	for _, name := range targets {
		// Prevent directory traversal
		cleanName := filepath.Base(name)
		if cleanName != name || strings.Contains(name, "..") {
			bundle.AccessIssues = append(bundle.AccessIssues, AccessIssue{
				Type:    AccessFetchFailed,
				Source:  "fixture:file",
				Locator: name,
				Message: "invalid attachment filename",
			})
			continue
		}

		data, err := os.ReadFile(filepath.Join(f.dir, cleanName))
		if err != nil {
			if os.IsNotExist(err) {
				bundle.AccessIssues = append(bundle.AccessIssues, AccessIssue{
					Type:    AccessNotFound,
					Source:  "fixture:file",
					Locator: cleanName,
					Message: fmt.Sprintf("fixture file %s not found", cleanName),
				})
				continue
			}
			bundle.AccessIssues = append(bundle.AccessIssues, AccessIssue{
				Type:    AccessFetchFailed,
				Source:  "fixture:file",
				Locator: cleanName,
				Message: err.Error(),
			})
			continue
		}

		if int64(len(data)) > f.maxAttachmentBytes {
			bundle.AccessIssues = append(bundle.AccessIssues, AccessIssue{
				Type:    AccessSizeExceeded,
				Source:  "fixture:file",
				Locator: cleanName,
				Message: fmt.Sprintf("fixture file exceeds max size (%d > %d bytes)", len(data), f.maxAttachmentBytes),
			})
			continue
		}

		bundle.Attachments[cleanName] = data
	}

	return bundle, nil
}
