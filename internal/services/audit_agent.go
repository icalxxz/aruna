package services

import (
	"backend/internal/ai"
	"backend/internal/models"
	"backend/internal/utils"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type AgentPlanner interface {
	NextAgentCall(context.Context, string, []string) (ai.AgentCall, error)
}
type AgentStep = models.AgentStep
type AgentProposal = models.AgentProposal
type AgentRun = models.AgentRun
type AuditAgent struct {
	Planner  AgentPlanner
	Journals JournalRepository
	Cashflow *CashflowService
}

func (a *AuditAgent) Run(ctx context.Context, company, period, goal string) (*AgentRun, error) {
	goal = strings.TrimSpace(goal)
	if company == "" || period == "" || len(goal) < 3 || len(goal) > 1000 {
		return nil, fmt.Errorf("periode dan tujuan 3-1000 karakter wajib diisi")
	}
	if a == nil || a.Planner == nil || a.Journals == nil || a.Cashflow == nil {
		return nil, fmt.Errorf("layanan agen belum tersedia")
	}
	id, err := utils.NewUUIDv4()
	if err != nil {
		return nil, err
	}
	run := &AgentRun{ID: id, CompanyID: company, PeriodID: period, Goal: goal, Status: "running", CreatedAt: time.Now().UTC(),
		Plan: []string{"Ringkas jurnal posted", "Hitung arus kas", "Analisis hasil", "Ajukan tindak lanjut bila diperlukan"}, Steps: []AgentStep{}}
	planCall, err := a.Planner.NextAgentCall(ctx, "Susun rencana pemeriksaan untuk tujuan: "+goal+". Gunakan plan_tasks dengan urutan get_journals dan calculate_cashflow, lalu analyze_financial_metrics, lalu propose_review_task atau finish.", []string{"plan_tasks"})
	if err != nil {
		return nil, err
	}
	if planCall.Name != "plan_tasks" {
		return nil, fmt.Errorf("rencana tidak valid")
	}
	planned := strings.Split(planCall.Args["steps"], ",")
	for i := range planned {
		planned[i] = strings.TrimSpace(planned[i])
	}
	if len(planned) != 4 || !((planned[0] == "get_journals" && planned[1] == "calculate_cashflow") || (planned[0] == "calculate_cashflow" && planned[1] == "get_journals")) || planned[2] != "analyze_financial_metrics" || (planned[3] != "propose_review_task" && planned[3] != "finish") {
		return nil, fmt.Errorf("rencana alat tidak valid; coba jalankan kembali")
	}
	labels := map[string]string{"get_journals": "Ringkas jurnal posted", "calculate_cashflow": "Hitung arus kas", "analyze_financial_metrics": "Analisis hasil", "propose_review_task": "Ajukan tindak lanjut", "finish": "Selesaikan pemeriksaan"}
	run.Plan = nil
	for _, tool := range planned {
		run.Plan = append(run.Plan, labels[tool])
	}
	run.Steps = append(run.Steps, AgentStep{Tool: "plan_tasks", Result: "Rencana pemeriksaan disusun"})
	done := map[string]bool{}
	for i := 0; i < 5; i++ {
		allowed := []string{}
		if !done[planned[0]] {
			allowed = append(allowed, planned[0])
		} else if !done[planned[1]] {
			allowed = append(allowed, planned[1])
		} else if !done["analyze_financial_metrics"] {
			allowed = append(allowed, "analyze_financial_metrics")
		} else {
			allowed = append(allowed, "propose_review_task", "finish")
		}
		if len(allowed) == 0 {
			break
		}
		history, _ := json.Marshal(run.Steps)
		prompt := fmt.Sprintf("Tujuan pemeriksaan keuangan: %s\nRencana: %s\nHasil langkah: %s\nPilih satu alat yang tersedia. Setelah analisis, ajukan tugas bila perlu ditinjau, atau finish bila tidak. Jangan mengarang angka.", goal, strings.Join(run.Plan, "; "), history)
		call, err := a.Planner.NextAgentCall(ctx, prompt, allowed)
		if err != nil {
			return nil, err
		}
		valid := false
		for _, n := range allowed {
			if n == call.Name {
				valid = true
			}
		}
		if !valid {
			return nil, fmt.Errorf("alat tidak tersedia")
		}
		var result string
		switch call.Name {
		case "get_journals":
			js, e := a.Journals.ListJournals(ctx, company)
			if e != nil {
				return nil, e
			}
			count := 0
			for _, j := range js {
				if j.PeriodID == period && (j.Status == models.JournalApprovedPosted || j.Status == models.JournalPosted) {
					count++
				}
			}
			if run.Metrics == nil {
				run.Metrics = &models.AgentMetrics{}
			}
			run.Metrics.JournalCount = count
			result = fmt.Sprintf("%d jurnal posted pada periode", count)
		case "calculate_cashflow":
			snap, e := a.Cashflow.GetQuarterly(ctx, company, period)
			if e != nil {
				return nil, e
			}
			if run.Metrics == nil {
				run.Metrics = &models.AgentMetrics{}
			}
			run.Metrics.CashIn = snap.CashInflow.String()
			run.Metrics.CashOut = snap.CashOutflow.String()
			run.Metrics.NetCash = snap.NetCashflow.String()
			run.Metrics.ClosingCash = snap.ClosingCash.String()
			result = fmt.Sprintf("Kas masuk %s, keluar %s, bersih %s, saldo akhir %s IDR", snap.CashInflow.String(), snap.CashOutflow.String(), snap.NetCashflow.String(), snap.ClosingCash.String())
		case "analyze_financial_metrics":
			snap, e := a.Cashflow.GetQuarterly(ctx, company, period)
			if e != nil {
				return nil, e
			}
			run.Summary = "Arus kas bersih tidak negatif pada periode ini. Tetap tinjau konteks jurnal untuk menilai kebutuhan tindak lanjut."
			result = "Arus kas bersih tidak negatif. Periksa hasil dan konteks jurnal."
			if snap.NetCashflow < 0 {
				run.Summary = "Arus kas bersih negatif pada periode ini. Pertimbangkan peninjauan arus kas dan jurnal terkait."
				result = "Arus kas bersih negatif. Pertimbangkan review arus kas."
			}
		case "propose_review_task":
			title, reason := strings.TrimSpace(call.Args["title"]), strings.TrimSpace(call.Args["reason"])
			if len(title) < 3 || len(title) > 200 || len(reason) < 3 || len(reason) > 3000 {
				return nil, fmt.Errorf("usulan tugas tidak valid")
			}
			run.Proposal = &AgentProposal{Title: title, Reason: reason}
			run.Status = "pending_review"
			run.Steps = append(run.Steps, AgentStep{Tool: call.Name, Result: "Usulan menunggu keputusan reviewer"})
			return run, nil
		case "finish":
			run.Status = "completed"
			run.Steps = append(run.Steps, AgentStep{Tool: call.Name, Result: "Selesai tanpa usulan"})
			return run, nil
		default:
			return nil, fmt.Errorf("alat tidak dikenal")
		}
		done[call.Name] = true
		run.Steps = append(run.Steps, AgentStep{Tool: call.Name, Result: result})
	}
	return nil, fmt.Errorf("batas langkah agen tercapai")
}
