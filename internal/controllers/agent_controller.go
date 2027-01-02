package controllers

import (
	"backend/internal/ai"
	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/repositories"
	"backend/internal/services"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

type AgentTaskStore interface {
	SaveTask(context.Context, models.TaskItem) error
}
type AgentController struct {
	Agent      *services.AuditAgent
	Runs       *repositories.AgentRunRepo
	Tasks      AgentTaskStore
	AIResolver CompanyAIResolver
	BaseClient *ai.GeminiClient
}

func (c *AgentController) Start(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, 401, models.APIResponse{Error: "unauthorized"})
		return
	}
	var req struct {
		PeriodID string `json:"period_id"`
		Goal     string `json:"goal"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil {
		models.WriteJSON(w, 400, models.APIResponse{Error: "invalid request"})
		return
	}
	agent := c.Agent
	if c.AIResolver != nil && agent != nil {
		if resolvedClient, _ := c.AIResolver(r.Context(), ac.CompanyID, c.BaseClient, nil); resolvedClient != nil {
			cloned := *agent
			cloned.Planner = resolvedClient
			agent = &cloned
		}
	}
	run, e := agent.Run(r.Context(), ac.CompanyID, strings.TrimSpace(req.PeriodID), req.Goal)
	if e != nil {
		models.WriteJSON(w, 422, models.APIResponse{Error: e.Error()})
		return
	}
	if e = c.Runs.Save(r.Context(), run); e != nil {
		models.WriteJSON(w, 500, models.APIResponse{Error: "gagal menyimpan pemeriksaan"})
		return
	}
	models.WriteJSON(w, 200, models.APIResponse{Success: true, Data: run})
}
func (c *AgentController) List(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, 401, models.APIResponse{Error: "unauthorized"})
		return
	}
	runs, e := c.Runs.List(r.Context(), ac.CompanyID)
	if e != nil {
		models.WriteJSON(w, 500, models.APIResponse{Error: "gagal memuat pemeriksaan"})
		return
	}
	models.WriteJSON(w, 200, models.APIResponse{Success: true, Data: runs})
}
func (c *AgentController) Review(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, 401, models.APIResponse{Error: "unauthorized"})
		return
	}
	run, e := c.Runs.Get(r.Context(), ac.CompanyID, r.PathValue("id"))
	if e != nil {
		models.WriteJSON(w, 404, models.APIResponse{Error: "pemeriksaan tidak ditemukan"})
		return
	}
	var req struct {
		Decision string `json:"decision"`
		Note     string `json:"note"`
		Title    string `json:"title"`
		Reason   string `json:"reason"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil || run.Proposal == nil || run.Status != "pending_review" {
		models.WriteJSON(w, 409, models.APIResponse{Error: "usulan tidak tersedia untuk ditinjau"})
		return
	}
	run.ReviewedBy = ac.FirebaseUID
	run.ReviewNote = strings.TrimSpace(req.Note)
	switch req.Decision {
	case "reject":
		run.Status = "rejected"
	case "revise":
		title, reason := strings.TrimSpace(req.Title), strings.TrimSpace(req.Reason)
		if len(title) < 3 || len(title) > 200 || len(reason) < 3 || len(reason) > 3000 {
			models.WriteJSON(w, 400, models.APIResponse{Error: "judul dan alasan revisi wajib valid"})
			return
		}
		run.Proposal = &services.AgentProposal{Title: title, Reason: reason}
		run.ReviewedBy = ""
		run.ReviewNote = "Revisi usulan: " + run.ReviewNote
	case "approve":
		if c.Tasks == nil {
			models.WriteJSON(w, 503, models.APIResponse{Error: "layanan tugas belum tersedia"})
			return
		}
		run.Status = "executing"
	default:
		models.WriteJSON(w, 400, models.APIResponse{Error: "keputusan tidak valid"})
		return
	}
	if e = c.Runs.Update(r.Context(), run, "pending_review"); e != nil {
		models.WriteJSON(w, 409, models.APIResponse{Error: e.Error()})
		return
	}
	if req.Decision == "approve" {
		now := time.Now().UTC()
		task := models.TaskItem{ID: run.ID, CompanyID: ac.CompanyID, Title: run.Proposal.Title, Description: run.Proposal.Reason, AssignedRole: models.RoleSupervisor, Status: models.TaskPending, CreatedByUID: ac.FirebaseUID, CreatedAt: now, UpdatedAt: now}
		if e = c.Tasks.SaveTask(r.Context(), task); e != nil {
			run.Status = "pending_review"
			_ = c.Runs.Update(r.Context(), run, "executing")
			models.WriteJSON(w, 503, models.APIResponse{Error: "tugas belum dapat disimpan; periksa layanan tugas sebelum mencoba lagi"})
			return
		}
		run.Status = "completed"
		run.TaskID = task.ID
		run.Steps = append(run.Steps, services.AgentStep{Tool: "create_review_task", Result: "Tugas dibuat setelah persetujuan"})
		if e = c.Runs.Update(r.Context(), run, "executing"); e != nil {
			models.WriteJSON(w, 500, models.APIResponse{Error: "tugas dibuat, riwayat perlu diperiksa"})
			return
		}
	}
	models.WriteJSON(w, 200, models.APIResponse{Success: true, Data: run})
}
