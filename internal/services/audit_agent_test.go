package services

import (
	"backend/internal/ai"
	"backend/internal/models"
	"backend/internal/utils"
	"context"
	"fmt"
	"testing"
)

type agentTestJournals struct{ JournalRepository }

func (agentTestJournals) ListJournals(context.Context, string) ([]models.JournalEntry, error) {
	return []models.JournalEntry{{PeriodID: "p", Status: models.JournalApprovedPosted}, {PeriodID: "other", Status: models.JournalApprovedPosted}}, nil
}

type agentTestCash struct{}

func (agentTestCash) GetQuarterlyCashflow(context.Context, string, string) (*models.QuarterlyCashflow, error) {
	return &models.QuarterlyCashflow{CashInflow: utils.Money(10000), CashOutflow: utils.Money(20000)}, nil
}

type agentTestPlanner struct {
	calls  int
	finish bool
}

func (p *agentTestPlanner) NextAgentCall(_ context.Context, _ string, allowed []string) (ai.AgentCall, error) {
	p.calls++
	if p.calls == 1 {
		return ai.AgentCall{Name: "plan_tasks", Args: map[string]string{"steps": "get_journals,calculate_cashflow,analyze_financial_metrics,propose_review_task"}}, nil
	}
	if p.calls == 5 {
		if p.finish {
			return ai.AgentCall{Name: "finish"}, nil
		}
		return ai.AgentCall{Name: "propose_review_task", Args: map[string]string{"title": "Review cash", "reason": "Cash flow negative"}}, nil
	}
	return ai.AgentCall{Name: allowed[0]}, nil
}
func TestAuditAgentProposal(t *testing.T) {
	p := &agentTestPlanner{}
	a := AuditAgent{Planner: p, Journals: agentTestJournals{}, Cashflow: NewCashflowService(agentTestCash{})}
	run, e := a.Run(context.Background(), "company", "p", "Review cash flow")
	if e != nil {
		t.Fatal(e)
	}
	if run.Status != "pending_review" || run.Proposal == nil || len(run.Steps) != 5 {
		t.Fatalf("unexpected run: %+v", run)
	}
	if run.Steps[1].Result != "1 jurnal posted pada periode" {
		t.Fatal(run.Steps[1])
	}
	if run.Steps[3].Result != "Arus kas bersih negatif. Pertimbangkan review arus kas." {
		t.Fatal(run.Steps[3])
	}
}
func TestAuditAgentFinish(t *testing.T) {
	a := AuditAgent{Planner: &agentTestPlanner{finish: true}, Journals: agentTestJournals{}, Cashflow: NewCashflowService(agentTestCash{})}
	run, e := a.Run(context.Background(), "company", "p", "Review cash flow")
	if e != nil || run.Status != "completed" || run.Proposal != nil {
		t.Fatal(fmt.Sprint(run, e))
	}
}
func TestAuditAgentInvalidGoal(t *testing.T) {
	a := AuditAgent{}
	if _, e := a.Run(context.Background(), "company", "p", ""); e == nil {
		t.Fatal("expected validation error")
	}
}
