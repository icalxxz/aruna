package services

import (
	"encoding/json"
	"testing"

	"backend/internal/ai"
	"backend/internal/models"
)

func TestComputeDeterministic1QReproducible(t *testing.T) {
	bundle, err := ai.LoadRules("../ai/rules", "v1.0.0")
	if err != nil {
		t.Fatalf("LoadRules failed: %v", err)
	}

	var policy ForecastPolicy
	if err := json.Unmarshal(bundle.ForecastPolicy, &policy); err != nil {
		t.Fatalf("parse forecast policy: %v", err)
	}

	baseline := ForecastBaseline{
		CompanyID:   "comp-1",
		PeriodID:    "2026-Q4",
		OpeningCash: 10000000, // 100,000.00
		ScheduledAR: 5000000,  // 50,000.00
		ScheduledAP: 3000000,  // 30,000.00
		FixedOpex:   2000000,  // 20,000.00
	}

	res1, err := ComputeDeterministic1Q(baseline, policy)
	if err != nil {
		t.Fatalf("ComputeDeterministic1Q failed: %v", err)
	}
	res2, err := ComputeDeterministic1Q(baseline, policy)
	if err != nil {
		t.Fatalf("ComputeDeterministic1Q second run failed: %v", err)
	}

	if !res1.IsEstimate {
		t.Error("forecast must always be marked as estimate")
	}
	if res1.DataSHA256 != res2.DataSHA256 {
		t.Error("expected identical data_sha256 for identical baseline")
	}

	cons := res1.Scenarios[models.ScenarioConservative]
	base := res1.Scenarios[models.ScenarioBase]
	opt := res1.Scenarios[models.ScenarioOptimistic]

	if !(cons.ProjectedClosing <= base.ProjectedClosing && base.ProjectedClosing <= opt.ProjectedClosing) {
		t.Errorf("expected conservative <= base <= optimistic, got cons=%d base=%d opt=%d",
			cons.ProjectedClosing, base.ProjectedClosing, opt.ProjectedClosing)
	}

	// Conservative: inflow 50,000*80%=40,000; outflow 30,000*100% + 20,000*110% = 52,000; closing = 88,000.00
	if cons.ProjectedClosing != 8800000 {
		t.Errorf("conservative closing = %d, want 8800000", cons.ProjectedClosing)
	}
}
