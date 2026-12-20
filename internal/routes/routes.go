package routes

import (
	"context"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"backend/internal/ai"
	"backend/internal/config"
	"backend/internal/controllers"
	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/services"
)

// Dependencies holds shared runtime dependencies for HTTP routing.
type Dependencies struct {
	Config             *config.Config
	DB                 *pgxpool.Pool
	AIRules            *ai.RuleBundle
	GeminiClient       *ai.GeminiClient
	EmailService       *services.EmailService
	MemberCache        *middleware.MemberCache
	Verifier           middleware.TokenVerifier
	AuthController     *controllers.AuthController
	CodeController     *controllers.CodeController
	MemberController   *controllers.MemberController
	JournalController  *controllers.JournalController
	CashflowController *controllers.CashflowController
	AuditController    *controllers.AuditController
	ForecastController *controllers.ForecastController
}

// NewRouter registers health, status, and foundational /api/v1 endpoints.
func NewRouter(deps Dependencies) http.Handler {
	mux := http.NewServeMux()

	// Public health check
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		models.WriteJSON(w, http.StatusOK, models.APIResponse{
			Success: true,
			Data: map[string]any{
				"service":             "aruna-backend",
				"status":              "ok",
				"env":                 deps.Config.AppEnv,
				"db_connected":        deps.DB != nil,
				"firebase_configured": deps.Verifier != nil,
			},
		})
	})

	// Live Postgres readiness check
	mux.HandleFunc("GET /health/db", func(w http.ResponseWriter, r *http.Request) {
		if deps.DB == nil {
			models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{
				Success: false,
				Error:   "database pool is not initialized",
			})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if err := deps.DB.Ping(ctx); err != nil {
			models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{
				Success: false,
				Error:   "database ping failed",
			})
			return
		}
		models.WriteJSON(w, http.StatusOK, models.APIResponse{
			Success: true,
			Data:    map[string]string{"database": "connected"},
		})
	})

	// AI readiness/status (never leaks GEMINI_API_KEY)
	mux.HandleFunc("GET /api/v1/ai/status", func(w http.ResponseWriter, r *http.Request) {
		rulesVersion := deps.Config.AIRulesVersion
		rulesSHA := ""
		if deps.AIRules != nil {
			rulesVersion = deps.AIRules.Version
			rulesSHA = deps.AIRules.RulesSHA256
		}
		models.WriteJSON(w, http.StatusOK, models.APIResponse{
			Success: true,
			Data: map[string]any{
				"provider":              deps.Config.AIProvider,
				"model":                 deps.Config.AIModel,
				"api_key_configured":    deps.Config.GeminiAPIKey != "",
				"email_configured":      deps.EmailService != nil && deps.Config.ResendAPIKey != "",
				"rules_version":         rulesVersion,
				"rules_sha256":          rulesSHA,
				"forecast_horizon_days": deps.Config.ForecastHorizonDays,
				"anomaly_threshold":     deps.Config.AIAnomalyRiskThreshold,
			},
		})
	})

	// Placeholder handler for planned TRD v1.1 endpoints awaiting Phase 1-3 integrations
	notImplemented := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			models.WriteJSON(w, http.StatusNotImplemented, models.APIResponse{
				Success: false,
				Error:   name + " endpoint is scaffolded but not implemented yet",
			})
		}
	}

	// Helper to protect admin-only routes with FirebaseAuth + RequireRoles(admin)
	adminOnly := func(h http.HandlerFunc) http.Handler {
		return middleware.FirebaseAuth(deps.Verifier)(middleware.RequireRoles(models.RoleAdmin)(h))
	}

	// Auth & Membership
	if deps.AuthController != nil {
		mux.HandleFunc("POST /api/v1/auth/bootstrap", deps.AuthController.Bootstrap)
		mux.HandleFunc("POST /api/v1/members/join", deps.AuthController.Join)
	} else {
		mux.HandleFunc("POST /api/v1/auth/bootstrap", notImplemented("auth/bootstrap"))
		mux.HandleFunc("POST /api/v1/members/join", notImplemented("members/join"))
	}
	if deps.MemberController != nil {
		mux.Handle("POST /api/v1/members/{uid}/approve", adminOnly(deps.MemberController.ApproveMember))
		mux.Handle("DELETE /api/v1/members/{uid}", adminOnly(deps.MemberController.RevokeMember))
	} else {
		mux.HandleFunc("POST /api/v1/members/{uid}/approve", notImplemented("members/approve"))
		mux.HandleFunc("DELETE /api/v1/members/{uid}", notImplemented("members/revoke"))
	}
	if deps.CodeController != nil {
		mux.Handle("POST /api/v1/codes/rotate-manual", adminOnly(deps.CodeController.RotateManual))
	} else {
		mux.HandleFunc("POST /api/v1/codes/rotate-manual", notImplemented("codes/rotate-manual"))
	}

	// Journals & Cashflow
	withRoles := func(h http.HandlerFunc, roles ...models.Role) http.Handler {
		return middleware.FirebaseAuth(deps.Verifier)(middleware.RequireRoles(roles...)(h))
	}
	if deps.JournalController != nil {
		mux.Handle("GET /api/v1/journals", withRoles(deps.JournalController.List, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("POST /api/v1/journals", withRoles(deps.JournalController.CreateDraft, models.RoleAdmin, models.RoleStaff))
		mux.Handle("POST /api/v1/journals/{id}/submit", withRoles(deps.JournalController.Submit, models.RoleAdmin, models.RoleStaff))
		mux.Handle("POST /api/v1/journals/{id}/approve", withRoles(deps.JournalController.Approve, models.RoleAdmin, models.RoleSupervisor))
		mux.Handle("POST /api/v1/journals/{id}/reverse", withRoles(deps.JournalController.Reverse, models.RoleAdmin))
	} else {
		mux.HandleFunc("GET /api/v1/journals", notImplemented("journals/list"))
		mux.HandleFunc("POST /api/v1/journals", notImplemented("journals/create"))
		mux.HandleFunc("POST /api/v1/journals/{id}/submit", notImplemented("journals/submit"))
		mux.HandleFunc("POST /api/v1/journals/{id}/approve", notImplemented("journals/approve"))
		mux.HandleFunc("POST /api/v1/journals/{id}/reverse", notImplemented("journals/reverse"))
	}
	if deps.CashflowController != nil {
		mux.Handle("GET /api/v1/cashflow/quarterly", withRoles(deps.CashflowController.GetQuarterly, models.RoleAdmin, models.RoleSupervisor))
	} else {
		mux.HandleFunc("GET /api/v1/cashflow/quarterly", notImplemented("cashflow/quarterly"))
	}

	// AI Audits, Chat & 1Q Forecast
	if deps.AuditController != nil {
		mux.Handle("POST /api/v1/audits/run", withRoles(deps.AuditController.RunAudit, models.RoleAdmin, models.RoleSupervisor))
		mux.Handle("GET /api/v1/audits/runs", withRoles(deps.AuditController.ListRuns, models.RoleAdmin, models.RoleSupervisor))
		mux.Handle("GET /api/v1/audits/runs/{run_id}", withRoles(deps.AuditController.GetRunDetail, models.RoleAdmin, models.RoleSupervisor))
		mux.Handle("GET /api/v1/audits/findings", withRoles(deps.AuditController.ListFindings, models.RoleAdmin, models.RoleSupervisor))
		mux.Handle("PATCH /api/v1/audits/findings/{finding_id}", withRoles(deps.AuditController.UpdateFinding, models.RoleAdmin, models.RoleSupervisor))
		mux.Handle("POST /api/v1/ai/chat", withRoles(deps.AuditController.Chat, models.RoleAdmin, models.RoleSupervisor))
	} else {
		mux.HandleFunc("POST /api/v1/audits/run", notImplemented("audits/run"))
		mux.HandleFunc("GET /api/v1/audits/runs", notImplemented("audits/runs"))
		mux.HandleFunc("GET /api/v1/audits/runs/{run_id}", notImplemented("audits/run-detail"))
		mux.HandleFunc("GET /api/v1/audits/findings", notImplemented("audits/findings"))
		mux.HandleFunc("PATCH /api/v1/audits/findings/{finding_id}", notImplemented("audits/finding-update"))
		mux.HandleFunc("POST /api/v1/ai/chat", notImplemented("ai/chat"))
	}
	if deps.ForecastController != nil {
		mux.Handle("POST /api/v1/forecasts/1q", withRoles(deps.ForecastController.Create1Q, models.RoleAdmin, models.RoleSupervisor))
		mux.Handle("GET /api/v1/forecasts/{id}", withRoles(deps.ForecastController.GetByID, models.RoleAdmin, models.RoleSupervisor))
	} else {
		mux.HandleFunc("POST /api/v1/forecasts/1q", notImplemented("forecasts/1q"))
		mux.HandleFunc("GET /api/v1/forecasts/{id}", notImplemented("forecasts/detail"))
	}

	return middleware.Logger(middleware.CORS(mux))
}
