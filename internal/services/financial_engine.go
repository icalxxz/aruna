package services

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"

	"backend/internal/utils"
)

// RatioBPS represents an exact ratio scaled by 10,000 (10000 = 1.0000x / 100.00%).
// Using *int64 allows returning nil ("N/A") safely when denominator is zero.
type RatioBPS = *int64

// FinancialInput holds exact deterministic ledger inputs in minor units (no float64).
type FinancialInput struct {
	Revenue                utils.Money
	COGS                   utils.Money
	OPEX                   utils.Money
	InterestAndTax         utils.Money
	NonCashAdjustments     utils.Money // Depreciation & amortization
	DeltaOperatingAssets   utils.Money // Increase is cash outflow
	DeltaOperatingLiabs    utils.Money // Increase is cash inflow
	OpeningCash            utils.Money
	CurrentAssets          utils.Money
	CurrentLiabilities     utils.Money
	TotalAssets            utils.Money
	TotalLiabilities       utils.Money
	TotalEquity            utils.Money
	AverageTotalAssets     utils.Money
	AverageTotalEquity     utils.Money
	PreviousRevenue        utils.Money
	PreviousNetIncome      utils.Money
	YearAgoRevenue         utils.Money
	YearAgoNetIncome       utils.Money
}

// BalanceSheetCheck verifies Assets == Liabilities + Equity with exact integer precision.
type BalanceSheetCheck struct {
	Balanced    bool        `json:"balanced"`
	TotalAssets utils.Money `json:"total_assets"`
	TotalLiabs  utils.Money `json:"total_liabilities"`
	TotalEquity utils.Money `json:"total_equity"`
	Delta       utils.Money `json:"delta"`
}

// FinancialMetrics holds deterministic financial statements, ratios, DuPont, and QoQ/YoY deltas.
type FinancialMetrics struct {
	GrossProfit        utils.Money       `json:"gross_profit"`
	EBIT               utils.Money       `json:"ebit"`
	NetIncome          utils.Money       `json:"net_income"`
	OperatingCashFlow  utils.Money       `json:"operating_cash_flow"`
	EndingCash         utils.Money       `json:"ending_cash"`
	BalanceCheck       BalanceSheetCheck `json:"balance_check"`
	CurrentRatioBPS    RatioBPS          `json:"current_ratio_bps"`
	DARBPS             RatioBPS          `json:"dar_bps"`
	DERBPS             RatioBPS          `json:"der_bps"`
	EquityMultBPS      RatioBPS          `json:"equity_multiplier_bps"`
	TATOBPS            RatioBPS          `json:"tato_bps"`
	GPMBPS             RatioBPS          `json:"gpm_bps"`
	OPMBPS             RatioBPS          `json:"opm_bps"`
	NPMBPS             RatioBPS          `json:"npm_bps"`
	ROEBPS             RatioBPS          `json:"roe_bps"`
	DuPontCheckROEBPS  RatioBPS          `json:"dupont_check_roe_bps"`
	RevenueQoQBPS      RatioBPS          `json:"revenue_qoq_bps"`
	NetIncomeQoQBPS    RatioBPS          `json:"net_income_qoq_bps"`
	RevenueYoYBPS      RatioBPS          `json:"revenue_yoy_bps"`
	NetIncomeYoYBPS    RatioBPS          `json:"net_income_yoy_bps"`
}

// divBPS computes (numerator * 10000) / denominator using big.Int to avoid overflow.
// Returns nil if denominator == 0.
func divBPS(numerator, denominator int64) RatioBPS {
	if denominator == 0 {
		return nil
	}
	num := new(big.Int).Mul(big.NewInt(numerator), big.NewInt(10000))
	den := big.NewInt(denominator)
	q := new(big.Int).Quo(num, den)
	val := q.Int64()
	return &val
}

// deltaBPS computes ((current - previous) * 10000) / |previous|.
func deltaBPS(current, previous int64) RatioBPS {
	if previous == 0 {
		return nil
	}
	absPrev := previous
	if absPrev < 0 {
		absPrev = -absPrev
	}
	return divBPS(current-previous, absPrev)
}

// mul3BPS computes (a * b * c) / (10000 * 10000) with big.Int for DuPont ROE verification.
func mul3BPS(a, b, c RatioBPS) RatioBPS {
	if a == nil || b == nil || c == nil {
		return nil
	}
	prod := new(big.Int).Mul(big.NewInt(*a), big.NewInt(*b))
	prod.Mul(prod, big.NewInt(*c))
	scale := big.NewInt(10000 * 10000)
	q := new(big.Int).Quo(prod, scale)
	val := q.Int64()
	return &val
}

// ComputeFinancialMetrics deterministically calculates statements, balance check, cash flow, ratios, DuPont & QoQ/YoY.
func ComputeFinancialMetrics(in FinancialInput) FinancialMetrics {
	grossProfit := in.Revenue - in.COGS
	ebit := grossProfit - in.OPEX
	netIncome := ebit - in.InterestAndTax

	// Indirect Cash Flow: Net Income + Non-Cash - ΔOperating Assets + ΔOperating Liabilities
	ocf := netIncome + in.NonCashAdjustments - in.DeltaOperatingAssets + in.DeltaOperatingLiabs
	endingCash := in.OpeningCash + ocf

	delta := in.TotalAssets - (in.TotalLiabilities + in.TotalEquity)
	balCheck := BalanceSheetCheck{
		Balanced:    delta == 0,
		TotalAssets: in.TotalAssets,
		TotalLiabs:  in.TotalLiabilities,
		TotalEquity: in.TotalEquity,
		Delta:       delta,
	}

	avgAssets := in.AverageTotalAssets
	if avgAssets == 0 {
		avgAssets = in.TotalAssets
	}
	avgEquity := in.AverageTotalEquity
	if avgEquity == 0 {
		avgEquity = in.TotalEquity
	}

	npm := divBPS(int64(netIncome), int64(in.Revenue))
	tato := divBPS(int64(in.Revenue), int64(avgAssets))
	eqMult := divBPS(int64(avgAssets), int64(avgEquity))

	return FinancialMetrics{
		GrossProfit:       grossProfit,
		EBIT:              ebit,
		NetIncome:         netIncome,
		OperatingCashFlow: ocf,
		EndingCash:        endingCash,
		BalanceCheck:      balCheck,
		CurrentRatioBPS:   divBPS(int64(in.CurrentAssets), int64(in.CurrentLiabilities)),
		DARBPS:            divBPS(int64(in.TotalLiabilities), int64(in.TotalAssets)),
		DERBPS:            divBPS(int64(in.TotalLiabilities), int64(in.TotalEquity)),
		EquityMultBPS:     eqMult,
		TATOBPS:           tato,
		GPMBPS:            divBPS(int64(grossProfit), int64(in.Revenue)),
		OPMBPS:            divBPS(int64(ebit), int64(in.Revenue)),
		NPMBPS:            npm,
		ROEBPS:            divBPS(int64(netIncome), int64(avgEquity)),
		DuPontCheckROEBPS: mul3BPS(npm, tato, eqMult),
		RevenueQoQBPS:     deltaBPS(int64(in.Revenue), int64(in.PreviousRevenue)),
		NetIncomeQoQBPS:   deltaBPS(int64(netIncome), int64(in.PreviousNetIncome)),
		RevenueYoYBPS:     deltaBPS(int64(in.Revenue), int64(in.YearAgoRevenue)),
		NetIncomeYoYBPS:   deltaBPS(int64(netIncome), int64(in.YearAgoNetIncome)),
	}
}

// ComputeStateHash returns a deterministic SHA-256 hash binding AI traces & executive snapshots to ledger state.
func ComputeStateHash(companyID, periodID string, items []string) string {
	sorted := make([]string, len(items))
	copy(sorted, items)
	sort.Strings(sorted)

	payload, _ := json.Marshal(struct {
		CompanyID string   `json:"company_id"`
		PeriodID  string   `json:"period_id"`
		Items     []string `json:"items"`
	}{
		CompanyID: companyID,
		PeriodID:  periodID,
		Items:     sorted,
	})
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// FormatExecutiveCharts builds the 6 Executive Dashboard chart payloads from deterministic FinancialMetrics.
func FormatExecutiveCharts(m FinancialMetrics, findingsByDiv map[string]int, forecastLow, forecastBase, forecastHigh utils.Money) map[string]any {
	return map[string]any{
		"waterfall_cash_flow": map[string]any{
			"net_income":          m.NetIncome.String(),
			"operating_cash_flow": m.OperatingCashFlow.String(),
			"ending_cash":         m.EndingCash.String(),
		},
		"margin_trend_qoq_yoy": map[string]any{
			"gross_profit":      m.GrossProfit.String(),
			"ebit":              m.EBIT.String(),
			"net_income":        m.NetIncome.String(),
			"gpm_bps":           m.GPMBPS,
			"opm_bps":           m.OPMBPS,
			"npm_bps":           m.NPMBPS,
			"revenue_qoq_bps":   m.RevenueQoQBPS,
			"net_income_qoq_bps": m.NetIncomeQoQBPS,
			"revenue_yoy_bps":   m.RevenueYoYBPS,
			"net_income_yoy_bps": m.NetIncomeYoYBPS,
		},
		"balance_sheet_leverage": map[string]any{
			"total_assets":          m.BalanceCheck.TotalAssets.String(),
			"total_liabilities":     m.BalanceCheck.TotalLiabs.String(),
			"total_equity":          m.BalanceCheck.TotalEquity.String(),
			"balanced":              m.BalanceCheck.Balanced,
			"dar_bps":               m.DARBPS,
			"der_bps":               m.DERBPS,
			"equity_multiplier_bps": m.EquityMultBPS,
		},
		"dupont_tree": map[string]any{
			"roe_bps":              m.ROEBPS,
			"dupont_check_roe_bps": m.DuPontCheckROEBPS,
			"npm_bps":              m.NPMBPS,
			"tato_bps":             m.TATOBPS,
			"equity_multiplier_bps": m.EquityMultBPS,
		},
		"ai_anomaly_heatmap": map[string]any{
			"findings_by_division": findingsByDiv,
		},
		"cash_runway_forecast_1q": map[string]any{
			"low":  forecastLow.String(),
			"base": forecastBase.String(),
			"high": forecastHigh.String(),
		},
	}
}

// Unused import guard placeholder helper if needed.
var _ = fmt.Sprintf
