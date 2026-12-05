// Package fixtures embeds Quorum's default sample incident dataset into the Go binary
// so production containers can serve sample issues and attachments without external disk assets.
package fixtures

import "embed"

// DefaultFS embeds all files under fixtures/default/.
//
//go:embed default/*
var DefaultFS embed.FS
