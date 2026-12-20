package ai

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// Manifest describes the active AI rules configuration in internal/ai/rules/manifest.json.
type Manifest struct {
	ActiveVersion string   `json:"active_version"`
	EffectiveDate string   `json:"effective_date"`
	Description   string   `json:"description"`
	Files         []string `json:"files"`
}

// RuleBundle holds loaded versioned AI rules and their combined SHA-256 checksum.
type RuleBundle struct {
	Version        string `json:"version"`
	RulesSHA256    string `json:"rules_sha256"`
	SystemRules    string `json:"-"`
	AuditPolicy    []byte `json:"-"`
	ForecastPolicy []byte `json:"-"`
	ResponseSchema []byte `json:"-"`
}

// LoadRules loads the manifest and versioned rule files from rulesDir/<version>.
func LoadRules(rulesDir, version string) (*RuleBundle, error) {
	manifestPath := filepath.Join(rulesDir, "manifest.json")
	rawManifest, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("read ai rules manifest: %w", err)
	}

	var manifest Manifest
	if err := json.Unmarshal(rawManifest, &manifest); err != nil {
		return nil, fmt.Errorf("parse ai rules manifest: %w", err)
	}

	if version == "" {
		version = manifest.ActiveVersion
	}
	if version == "" {
		return nil, fmt.Errorf("no AI rules version specified or active in manifest")
	}

	versionDir := filepath.Join(rulesDir, version)
	readRule := func(name string) ([]byte, error) {
		p := filepath.Join(versionDir, name)
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("read rule file %s: %w", p, err)
		}
		return data, nil
	}

	sysRules, err := readRule("system_rules.md")
	if err != nil {
		return nil, err
	}
	auditPolicy, err := readRule("audit_policy.json")
	if err != nil {
		return nil, err
	}
	forecastPolicy, err := readRule("forecast_policy.json")
	if err != nil {
		return nil, err
	}
	responseSchema, err := readRule("response_schema.json")
	if err != nil {
		return nil, err
	}

	// Deterministic combined checksum over sorted rule files.
	contents := map[string][]byte{
		"system_rules.md":      sysRules,
		"audit_policy.json":    auditPolicy,
		"forecast_policy.json": forecastPolicy,
		"response_schema.json": responseSchema,
	}
	keys := make([]string, 0, len(contents))
	for k := range contents {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	h := sha256.New()
	for _, k := range keys {
		h.Write([]byte(k + "\n"))
		h.Write(contents[k])
		h.Write([]byte("\n"))
	}

	return &RuleBundle{
		Version:        version,
		RulesSHA256:    hex.EncodeToString(h.Sum(nil)),
		SystemRules:    string(sysRules),
		AuditPolicy:    auditPolicy,
		ForecastPolicy: forecastPolicy,
		ResponseSchema: responseSchema,
	}, nil
}
