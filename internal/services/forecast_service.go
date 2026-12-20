package services

import (
	"encoding/json"
	"fmt"

	"backend/internal/models"
	"backend/internal/utils"
)

// ForecastPolicy mirrors internal/ai/rules/v1.0.0/forecast_policy.json.
type ForecastPolicy struct {
	RuleVersion          string                                         `json:"rule_version"`
	DefaultHorizonDays   int                                            `json:"default_horizon_days"`
	RequireEstimateLabel bool                                           `json:"require_estimate_label"`
	Scenarios            map[models.ForecastScenarioKey]ScenarioFactors `json:"scenarios"`
}

// ScenarioFactors holds integer basis points (10000 bps = 100%) to avoid float64.
type ScenarioFactors struct {
	ARCollectionRateBps int64 `json:"ar_collection_rate_bps"`
	APPaymentRateBps    int64 `json:"ap_payment_rate_bps"`
	OpexBufferBps       int64 `json:"opex_buffer_bps"`
}

// ForecastBaseline holds deterministic starting inputs computed from SQL/Go.
type ForecastBaseline struct {
	CompanyID    string      `json:"company_id"`
	PeriodID     string      `json:"period_id"`
	HorizonDays  int         `json:"horizon_days"`
	OpeningCash  utils.Money `json:"opening_cash"`
	ScheduledAR  utils.Money `json:"scheduled_ar"`
	ScheduledAP  utils.Money `json:"scheduled_ap"`
	FixedOpex    utils.Money `json:"fixed_opex"`
}

// ForecastScenarioResult holds the deterministic projected cashflow for one scenario.
type ForecastScenarioResult struct {
	Scenario         models.ForecastScenarioKey `json:"scenario"`
	ProjectedInflow  utils.Money                `json:"projected_inflow"`
	ProjectedOutflow utils.Money                `json:"projected_outflow"`
	ProjectedNet     utils.Money                `json:"projected_net"`
	ProjectedClosing utils.Money                `json:"projected_closing"`
	CashCrunchRisk   bool                       `json:"cash_crunch_risk"`
}

// DeterministicForecastResult holds all three 1Q scenarios and their canonical SHA-256 hash.
type DeterministicForecastResult struct {
	IsEstimate  bool                                                  `json:"is_estimate"`
	Label       string                                                `json:"label"`
	RuleVersion string                                                `json:"rule_version"`
	HorizonDays int                                                   `json:"horizon_days"`
	Baseline    ForecastBaseline                                      `json:"baseline"`
	Scenarios   map[models.ForecastScenarioKey]ForecastScenarioResult `json:"scenarios"`
	DataSHA256  string                                                `json:"data_sha256"`
}

// ComputeDeterministic1Q calculates conservative, base, and optimistic 1Q projections
// strictly using integer minor units and basis points (zero float64 arithmetic).
func ComputeDeterministic1Q(baseline ForecastBaseline, policy ForecastPolicy) (*DeterministicForecastResult, error) {
	if len(policy.Scenarios) == 0 {
		return nil, fmt.Errorf("forecast policy must define at least one scenario")
	}
	horizon := baseline.HorizonDays
	if horizon <= 0 {
		horizon = policy.DefaultHorizonDays
	}
	if horizon <= 0 {
		horizon = 90
	}
	baseline.HorizonDays = horizon

	scenarios := make(map[models.ForecastScenarioKey]ForecastScenarioResult, len(policy.Scenarios))
	for key, f := range policy.Scenarios {
		inflow := applyBps(baseline.ScheduledAR, f.ARCollectionRateBps)
		apOut := applyBps(baseline.ScheduledAP, f.APPaymentRateBps)
		opexOut := applyBps(baseline.FixedOpex, f.OpexBufferBps)
		outflow := apOut + opexOut
		net := inflow - outflow
		closing := baseline.OpeningCash + net

		scenarios[key] = ForecastScenarioResult{
			Scenario:         key,
			ProjectedInflow:  inflow,
			ProjectedOutflow: outflow,
			ProjectedNet:     net,
			ProjectedClosing: closing,
			CashCrunchRisk:   closing < 0,
		}
	}

	rawBaseline, err := json.Marshal(baseline)
	if err != nil {
		return nil, fmt.Errorf("marshal forecast baseline: %w", err)
	}

	return &DeterministicForecastResult{
		IsEstimate:  true,
		Label:       fmt.Sprintf("1Q (%d-Day) Forecast Estimate", horizon),
		RuleVersion: policy.RuleVersion,
		HorizonDays: horizon,
		Baseline:    baseline,
		Scenarios:   scenarios,
		DataSHA256:  utils.SHA256Hex(rawBaseline),
	}, nil
}

// applyBps multiplies Money by basis points / 10000 using exact integer arithmetic.
func applyBps(amount utils.Money, bps int64) utils.Money {
	return utils.Money((int64(amount) * bps) / 10000)
}
