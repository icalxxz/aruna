package models

import (
	"time"

	"backend/internal/utils"
)

// QuarterlyCashflow represents deterministic cashflow totals computed in SQL/Go.
type QuarterlyCashflow struct {
	CompanyID       string      `json:"company_id"`
	PeriodID        string      `json:"period_id"`
	OpeningCash     utils.Money `json:"opening_cash"`
	CashInflow      utils.Money `json:"cash_inflow"`
	CashOutflow     utils.Money `json:"cash_outflow"`
	NetCashflow     utils.Money `json:"net_cashflow"`
	ClosingCash     utils.Money `json:"closing_cash"`
	TransactionIDs  []string    `json:"transaction_ids"`
	DataSHA256      string      `json:"data_sha256"`
	CalculatedAt    time.Time   `json:"calculated_at"`
}
