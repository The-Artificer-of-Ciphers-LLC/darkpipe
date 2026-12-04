// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package mailmigrate

import (
	"regexp"
	"strings"

	"github.com/darkpipe/darkpipe/deploy/setup/pkg/providers"
)

// FolderMapper handles provider-specific folder name mappings and skip rules
type FolderMapper struct {
	Mappings        map[string]string // source folder -> destination folder
	SkipFolders     map[string]bool   // source folder -> should skip
	LabelsAsFolders bool              // Gmail: create subfolders instead of keywords
}

// NewFolderMapper creates a mapper with provider-specific defaults and user overrides
func NewFolderMapper(provider string, overrides map[string]string) *FolderMapper {
	var p providers.Provider
	if slug := strings.ToLower(strings.TrimSpace(provider)); slug != "" {
		if resolved, err := providers.DefaultRegistry.Get(slug); err == nil {
			p = resolved
		}
	}
	return NewFolderMapperFromProvider(p, overrides)
}

// NewFolderMapperFromProvider creates a mapper using a Provider's folder rules and user overrides
func NewFolderMapperFromProvider(p providers.Provider, overrides map[string]string) *FolderMapper {
	mapper := &FolderMapper{
		Mappings:        make(map[string]string),
		SkipFolders:     make(map[string]bool),
		LabelsAsFolders: false,
	}

	if p != nil {
		for source, skip := range p.GetSkipFolders() {
			if skip {
				mapper.SkipFolders[source] = true
			}
		}
		for source, dest := range p.GetFolderMapping() {
			if dest == "" || mapper.SkipFolders[source] {
				mapper.SkipFolders[source] = true
				continue
			}
			mapper.Mappings[source] = dest
		}
	}

	// Apply user overrides
	for source, dest := range overrides {
		if dest == "" {
			// Empty string means skip this folder
			mapper.SkipFolders[source] = true
			delete(mapper.Mappings, source)
		} else {
			mapper.Mappings[source] = dest
			delete(mapper.SkipFolders, source)
		}
	}

	return mapper
}

// Map returns the destination folder name and whether to skip
// If no mapping exists, returns source folder name (pass-through)
func (m *FolderMapper) Map(sourceFolder string) (destFolder string, skip bool) {
	// Check if folder should be skipped
	if m.SkipFolders[sourceFolder] {
		return "", true
	}

	// Check for explicit mapping
	if dest, exists := m.Mappings[sourceFolder]; exists {
		return dest, false
	}

	// No mapping, pass through source name
	return sourceFolder, false
}

// AllMappings returns all configured mappings for dry-run preview
func (m *FolderMapper) AllMappings() map[string]string {
	result := make(map[string]string)

	// Copy all mappings
	for source, dest := range m.Mappings {
		result[source] = dest
	}

	// Add skip markers
	for source := range m.SkipFolders {
		result[source] = "(skip)"
	}

	return result
}

// LabelToKeyword converts Gmail label to valid IMAP keyword atom
// IMAP keywords are atoms: no spaces, special chars replaced
// Per research Pattern 5 and locked decisions
func (m *FolderMapper) LabelToKeyword(label string) string {
	// Replace spaces with underscores
	keyword := strings.ReplaceAll(label, " ", "_")

	// Remove special characters (keep alphanumeric, underscore, hyphen)
	regex := regexp.MustCompile(`[^a-zA-Z0-9_-]`)
	keyword = regex.ReplaceAllString(keyword, "")

	// IMAP keywords can't start with a digit (make it start with label_)
	if len(keyword) > 0 && keyword[0] >= '0' && keyword[0] <= '9' {
		keyword = "label_" + keyword
	}

	// Empty after sanitization, use default
	if keyword == "" {
		keyword = "custom_label"
	}

	return keyword
}
