package repositories

import (
	"backend/internal/models"
	"context"
	"encoding/json"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
)

type AgentRunRepo struct{ pool *pgxpool.Pool }

func NewAgentRunRepo(p *pgxpool.Pool) *AgentRunRepo { return &AgentRunRepo{pool: p} }
func (r *AgentRunRepo) Save(ctx context.Context, run *models.AgentRun) error {
	b, e := json.Marshal(run)
	if e != nil {
		return e
	}
	_, e = r.pool.Exec(ctx, `INSERT INTO ai_agent_runs(id,company_id,period_id,status,payload) VALUES($1,$2,$3,$4,$5)`, run.ID, run.CompanyID, run.PeriodID, run.Status, b)
	return e
}
func (r *AgentRunRepo) Get(ctx context.Context, company, id string) (*models.AgentRun, error) {
	var b []byte
	if e := r.pool.QueryRow(ctx, `SELECT payload FROM ai_agent_runs WHERE company_id=$1 AND id=$2`, company, id).Scan(&b); e != nil {
		return nil, e
	}
	var run models.AgentRun
	e := json.Unmarshal(b, &run)
	return &run, e
}
func (r *AgentRunRepo) List(ctx context.Context, company string) ([]models.AgentRun, error) {
	rows, e := r.pool.Query(ctx, `SELECT payload FROM ai_agent_runs WHERE company_id=$1 ORDER BY created_at DESC LIMIT 30`, company)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []models.AgentRun{}
	for rows.Next() {
		var b []byte
		var run models.AgentRun
		if e = rows.Scan(&b); e != nil {
			return nil, e
		}
		if e = json.Unmarshal(b, &run); e != nil {
			return nil, e
		}
		out = append(out, run)
	}
	return out, rows.Err()
}

// Update replaces a run only if its previous state still matches.
func (r *AgentRunRepo) Update(ctx context.Context, run *models.AgentRun, previous string) error {
	b, e := json.Marshal(run)
	if e != nil {
		return e
	}
	tag, e := r.pool.Exec(ctx, `UPDATE ai_agent_runs SET status=$1,payload=$2 WHERE company_id=$3 AND id=$4 AND status=$5`, run.Status, b, run.CompanyID, run.ID, previous)
	if e != nil {
		return e
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("status pemeriksaan telah berubah")
	}
	return nil
}
