package models

import (
	"encoding/json"
	"time"
)

// ForecastScenarioKey defines the three deterministic 1Q scenarios.
type ForecastScenarioKey string

const (
	ScenarioConservative ForecastScenarioKey = "conservative"
	ScenarioBase         ForecastScenarioKey = "base"
	ScenarioOptimistic   ForecastScenarioKey = "optimistic"
)

// ForecastRun mirrors ai_forecast_runs in Supabase PostgreSQL.
type ForecastRun struct {
	ID              string          `json:"id"`
	CompanyID       string          `json:"company_id"`
	PeriodID        string          `json:"period_id"`
	HorizonDays     int             `json:"horizon_days"`
	IsEstimate      bool            `json:"is_estimate"`
	Label           string          `json:"label"`
	DataSHA256      string          `json:"data_sha256"`
	RuleVersion     string          `json:"rule_version"`
	RulesSHA256     string          `json:"rules_sha256"`
	ModelName       string          `json:"model_name"`
	BaselineJSON    json.RawMessage `json:"baseline_json"`
	ScenariosJSON   json.RawMessage `json:"scenarios_json"`
	NarrativeJSON   json.RawMessage `json:"narrative_json"`
	TriggeredByCode string          `json:"triggered_by_code"`
	CreatedAt       time.Time       `json:"created_at"`
}
