package routes

import (
	"context"
	"net/http"
	"strings"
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
 AgentController *controllers.AgentController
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
	WorkspaceOpsController *controllers.WorkspaceOpsController
	JournalController  *controllers.JournalController
	CashflowController          *controllers.CashflowController
	FinancialReportController   *controllers.FinancialReportController
	AuditController             *controllers.AuditController
	AISettingsController        *controllers.AISettingsController
	ForecastController          *controllers.ForecastController
	SubledgerMasterController   *controllers.SubledgerMasterController
	SubledgerDocController      *controllers.SubledgerDocController
	SubledgerTreasuryController *controllers.SubledgerTreasuryController
	SubledgerAssetController    *controllers.SubledgerAssetController
	SubledgerWorkflowController *controllers.SubledgerWorkflowController
	ChangeRequestController     *controllers.ChangeRequestController
	EnterpriseController        *controllers.EnterpriseController
	ModeApprovalController      *controllers.ModeApprovalController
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

	// Helper to protect operating mode approval routes: allows active admin, owner, or main_admin
	// so owner/main_admin accounts are validated in ModeApprovalService rather than rejected early by role-only guard.
	modeApprovalAccess := func(h http.HandlerFunc) http.Handler {
		return middleware.FirebaseAuth(deps.Verifier)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ac, ok := middleware.GetAuthContext(r.Context())
			if !ok {
				models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
				return
			}
			scope := strings.ToLower(strings.TrimSpace(ac.RoleScope))
			isAllowed := ac.Status == models.MemberStatusActive &&
				(ac.Role == models.RoleAdmin || scope == models.RoleScopeOwner || scope == models.RoleScopeMainAdmin)
			if !isAllowed {
				models.WriteJSON(w, http.StatusForbidden, models.APIResponse{
					Success: false,
					Code:    "FORBIDDEN",
					Error:   "hanya admin/owner aktif yang dapat mengelola perubahan mode",
				})
				return
			}
			h(w, r)
		}))
	}

	// Sliding-window rate limiters for auth onboarding and heavy AI/mutation endpoints
	authLimiter := middleware.NewOTPRateLimiter(30, 15*time.Minute)
	aiLimiter := middleware.NewOTPRateLimiter(30, 5*time.Minute)
	limitAuth := func(key string, h http.HandlerFunc) http.Handler {
		return middleware.RateLimitMiddleware(authLimiter, "auth:"+key)(h)
	}
	limitAI := func(key string, h http.Handler) http.Handler {
		return middleware.RateLimitMiddleware(aiLimiter, "ai:"+key)(h)
	}

	// Auth & Membership
	if deps.AuthController != nil {
		mux.Handle("POST /api/v1/auth/check-availability", limitAuth("check-availability", deps.AuthController.CheckAvailability))
		mux.Handle("POST /api/v1/auth/bootstrap", limitAuth("bootstrap", deps.AuthController.Bootstrap))
		mux.HandleFunc("POST /api/v1/auth/otp/request", deps.AuthController.RequestLoginOTP)
		mux.HandleFunc("GET /api/v1/auth/otp/status", deps.AuthController.GetOTPStatus)
		mux.HandleFunc("POST /api/v1/auth/otp/verify", deps.AuthController.VerifyLoginOTP)
		mux.HandleFunc("GET /api/v1/auth/me", deps.AuthController.GetMe)
		mux.HandleFunc("POST /api/v1/auth/logout", deps.AuthController.Logout)
		mux.HandleFunc("POST /api/v1/auth/forgot-password/otp/request", deps.AuthController.RequestForgotPasswordOTP)
		mux.HandleFunc("POST /api/v1/auth/forgot-password/reset", deps.AuthController.ResetPassword)
		mux.HandleFunc("POST /api/v1/auth/forgot-password/request", deps.AuthController.RequestForgotPassword)
		mux.HandleFunc("POST /api/v1/auth/forgot-password/verify", deps.AuthController.VerifyForgotPasswordOTP)
		mux.HandleFunc("POST /api/v1/auth/forgot-password/confirm", deps.AuthController.ConfirmForgotPassword)
		mux.HandleFunc("POST /auth/forgot-password/request", deps.AuthController.RequestForgotPassword)
		mux.HandleFunc("POST /auth/forgot-password/verify", deps.AuthController.VerifyForgotPasswordOTP)
		mux.HandleFunc("POST /auth/forgot-password/confirm", deps.AuthController.ConfirmForgotPassword)
		mux.Handle("POST /api/v1/members/join", limitAuth("members-join", deps.AuthController.Join))
	} else {
		mux.HandleFunc("POST /api/v1/auth/check-availability", notImplemented("auth/check-availability"))
		mux.HandleFunc("POST /api/v1/auth/bootstrap", notImplemented("auth/bootstrap"))
		mux.HandleFunc("POST /api/v1/auth/otp/request", notImplemented("auth/otp/request"))
		mux.HandleFunc("GET /api/v1/auth/otp/status", notImplemented("auth/otp/status"))
		mux.HandleFunc("POST /api/v1/auth/otp/verify", notImplemented("auth/otp/verify"))
		mux.HandleFunc("GET /api/v1/auth/me", notImplemented("auth/me"))
		mux.HandleFunc("POST /api/v1/auth/logout", notImplemented("auth/logout"))
		mux.HandleFunc("POST /api/v1/auth/forgot-password/otp/request", notImplemented("auth/forgot-password/otp/request"))
		mux.HandleFunc("POST /api/v1/auth/forgot-password/reset", notImplemented("auth/forgot-password/reset"))
		mux.HandleFunc("POST /api/v1/auth/forgot-password/request", notImplemented("auth/forgot-password/request"))
		mux.HandleFunc("POST /api/v1/auth/forgot-password/verify", notImplemented("auth/forgot-password/verify"))
		mux.HandleFunc("POST /api/v1/auth/forgot-password/confirm", notImplemented("auth/forgot-password/confirm"))
		mux.HandleFunc("POST /auth/forgot-password/request", notImplemented("auth/forgot-password/request"))
		mux.HandleFunc("POST /auth/forgot-password/verify", notImplemented("auth/forgot-password/verify"))
		mux.HandleFunc("POST /auth/forgot-password/confirm", notImplemented("auth/forgot-password/confirm"))
		mux.HandleFunc("POST /api/v1/members/join", notImplemented("members/join"))
	}
	if deps.MemberController != nil {
		mux.Handle("GET /api/v1/members", adminOnly(deps.MemberController.ListMembers))
		mux.Handle("POST /api/v1/members/approve-by-email", adminOnly(deps.MemberController.ApproveMemberByEmail))
		mux.Handle("DELETE /api/v1/members/by-email", adminOnly(deps.MemberController.RevokeMemberByEmail))
		mux.Handle("POST /api/v1/members/{uid}/approve", adminOnly(deps.MemberController.ApproveMember))
		mux.Handle("DELETE /api/v1/members/{uid}", adminOnly(deps.MemberController.RevokeMember))
		mux.Handle("PATCH /api/v1/profile", middleware.FirebaseAuth(deps.Verifier)(middleware.RequireRoles(models.RoleAdmin, models.RoleSupervisor, models.RoleStaff)(http.HandlerFunc(deps.MemberController.UpdateMyProfile))))
	} else {
		mux.HandleFunc("GET /api/v1/members", notImplemented("members/list"))
		mux.HandleFunc("POST /api/v1/members/approve-by-email", notImplemented("members/approve-by-email"))
		mux.HandleFunc("DELETE /api/v1/members/by-email", notImplemented("members/revoke-by-email"))
		mux.HandleFunc("POST /api/v1/members/{uid}/approve", notImplemented("members/approve"))
		mux.HandleFunc("DELETE /api/v1/members/{uid}", notImplemented("members/revoke"))
		mux.HandleFunc("PATCH /api/v1/profile", notImplemented("profile/update"))
	}
	if deps.WorkspaceOpsController != nil {
		allActive := func(h http.HandlerFunc) http.Handler {
			return middleware.FirebaseAuth(deps.Verifier)(middleware.RequireRoles(models.RoleAdmin, models.RoleSupervisor, models.RoleStaff)(h))
		}
		mux.Handle("GET /api/v1/profile/name-request", allActive(deps.WorkspaceOpsController.GetMyNameRequest))
		mux.Handle("POST /api/v1/profile/name-request", allActive(deps.WorkspaceOpsController.RequestNameChange))
		mux.Handle("GET /api/v1/members/name-requests", adminOnly(deps.WorkspaceOpsController.ListNameChangeRequests))
		mux.Handle("POST /api/v1/members/name-requests/{id}/review", adminOnly(deps.WorkspaceOpsController.ReviewNameChangeRequest))

		mux.Handle("GET /api/v1/tasks", allActive(deps.WorkspaceOpsController.ListTasks))
		mux.Handle("POST /api/v1/tasks", adminOnly(deps.WorkspaceOpsController.CreateTask))
		mux.Handle("POST /api/v1/tasks/{id}/warn", adminOnly(deps.WorkspaceOpsController.WarnTask))
		mux.Handle("POST /api/v1/tasks/{id}/submit", allActive(deps.WorkspaceOpsController.SubmitTask))
		mux.Handle("POST /api/v1/tasks/{id}/review", adminOnly(deps.WorkspaceOpsController.ReviewTask))

		mux.Handle("GET /api/v1/notifications", allActive(deps.WorkspaceOpsController.ListNotifications))
		mux.Handle("PATCH /api/v1/notifications/{id}/read", allActive(deps.WorkspaceOpsController.MarkNotificationRead))
		mux.Handle("POST /api/v1/notifications/read-all", allActive(deps.WorkspaceOpsController.MarkAllNotificationsRead))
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
	withRolesAndStaffScope := func(h http.HandlerFunc, scope models.Scope, roles ...models.Role) http.Handler {
		return middleware.FirebaseAuth(deps.Verifier)(middleware.RequireRoles(roles...)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if ac, ok := middleware.GetAuthContext(r.Context()); ok {
				if ac.Role == models.RoleStaff && !ac.HasScope(scope) {
					models.WriteJSON(w, http.StatusForbidden, models.APIResponse{
						Success: false,
						Error:   "insufficient scope permissions",
					})
					return
				}
				if ac.Role == models.RoleSupervisor && len(ac.Scopes) > 0 && !ac.HasScope(scope) {
					models.WriteJSON(w, http.StatusForbidden, models.APIResponse{
						Success: false,
						Error:   "insufficient supervisor scope permissions",
					})
					return
				}
			}
			h.ServeHTTP(w, r)
		})))
	}
	if deps.JournalController != nil {
		mux.Handle("GET /api/v1/journals", withRoles(deps.JournalController.List, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("GET /api/v1/journals/{id}", withRoles(deps.JournalController.GetByID, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("POST /api/v1/journals", withRoles(deps.JournalController.CreateDraft, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("PUT /api/v1/journals/{id}", withRoles(deps.JournalController.UpdateDraft, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("DELETE /api/v1/journals/{id}", withRoles(deps.JournalController.DeleteDraft, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("POST /api/v1/journals/{id}/submit", withRoles(deps.JournalController.Submit, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("POST /api/v1/journals/{id}/approve", withRoles(deps.JournalController.Approve, models.RoleAdmin, models.RoleSupervisor))
		mux.Handle("POST /api/v1/journals/{id}/reverse", withRoles(deps.JournalController.Reverse, models.RoleAdmin))
	} else {
		mux.HandleFunc("GET /api/v1/journals", notImplemented("journals/list"))
		mux.HandleFunc("GET /api/v1/journals/{id}", notImplemented("journals/detail"))
		mux.HandleFunc("POST /api/v1/journals", notImplemented("journals/create"))
		mux.HandleFunc("PUT /api/v1/journals/{id}", notImplemented("journals/update"))
		mux.HandleFunc("DELETE /api/v1/journals/{id}", notImplemented("journals/delete"))
		mux.HandleFunc("POST /api/v1/journals/{id}/submit", notImplemented("journals/submit"))
		mux.HandleFunc("POST /api/v1/journals/{id}/approve", notImplemented("journals/approve"))
		mux.HandleFunc("POST /api/v1/journals/{id}/reverse", notImplemented("journals/reverse"))
	}
	if deps.CashflowController != nil {
		mux.Handle("GET /api/v1/cashflow/quarterly", withRoles(deps.CashflowController.GetQuarterly, models.RoleAdmin, models.RoleSupervisor))
	} else {
		mux.HandleFunc("GET /api/v1/cashflow/quarterly", notImplemented("cashflow/quarterly"))
	}
	if deps.FinancialReportController != nil {
		mux.Handle("GET /api/v1/reports/financial", withRoles(deps.FinancialReportController.GetFinancialReport, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff, models.RoleExecutive))
		mux.Handle("GET /api/v1/reports/financial/export", withRoles(deps.FinancialReportController.ExportFinancialReport, models.RoleAdmin, models.RoleSupervisor, models.RoleExecutive))
	} else {
		mux.HandleFunc("GET /api/v1/reports/financial", notImplemented("reports/financial"))
		mux.HandleFunc("GET /api/v1/reports/financial/export", notImplemented("reports/financial/export"))
	}

	if deps.AgentController != nil {
  mux.Handle("POST /api/v1/agent/runs", limitAI("agent-runs", withRoles(deps.AgentController.Start, models.RoleAdmin, models.RoleSupervisor)))
  mux.Handle("GET /api/v1/agent/runs", withRoles(deps.AgentController.List, models.RoleAdmin, models.RoleSupervisor))
  mux.Handle("POST /api/v1/agent/runs/{id}/review", adminOnly(deps.AgentController.Review))
 }
	// AI Audits, Chat & 1Q Forecast
	if deps.AuditController != nil {
		mux.Handle("POST /api/v1/audits/run", limitAI("audits-run", withRoles(deps.AuditController.RunAudit, models.RoleAdmin, models.RoleSupervisor)))
		mux.Handle("GET /api/v1/audits/runs", withRoles(deps.AuditController.ListRuns, models.RoleAdmin, models.RoleSupervisor))
		mux.Handle("GET /api/v1/audits/runs/{run_id}", withRoles(deps.AuditController.GetRunDetail, models.RoleAdmin, models.RoleSupervisor))
		mux.Handle("GET /api/v1/audits/findings", withRoles(deps.AuditController.ListFindings, models.RoleAdmin, models.RoleSupervisor))
		mux.Handle("PATCH /api/v1/audits/findings/{finding_id}", withRoles(deps.AuditController.UpdateFinding, models.RoleAdmin, models.RoleSupervisor))
		mux.Handle("POST /api/v1/ai/chat", limitAI("ai-chat", withRoles(deps.AuditController.Chat, models.RoleAdmin, models.RoleSupervisor)))
	} else {
		mux.HandleFunc("POST /api/v1/audits/run", notImplemented("audits/run"))
		mux.HandleFunc("GET /api/v1/audits/runs", notImplemented("audits/runs"))
		mux.HandleFunc("GET /api/v1/audits/runs/{run_id}", notImplemented("audits/run-detail"))
		mux.HandleFunc("GET /api/v1/audits/findings", notImplemented("audits/findings"))
		mux.HandleFunc("PATCH /api/v1/audits/findings/{finding_id}", notImplemented("audits/finding-update"))
		mux.HandleFunc("POST /api/v1/ai/chat", notImplemented("ai/chat"))
	}
	if deps.AISettingsController != nil {
		mux.Handle("GET /api/v1/ai/settings", withRoles(deps.AISettingsController.GetSettings, models.RoleAdmin, models.RoleSupervisor))
		mux.Handle("PUT /api/v1/ai/settings", adminOnly(deps.AISettingsController.UpdateSettings))
		mux.Handle("POST /api/v1/ai/settings/test", limitAI("ai-settings-test", adminOnly(deps.AISettingsController.TestSettings)))
		mux.Handle("DELETE /api/v1/ai/settings/rules", adminOnly(deps.AISettingsController.ResetCustomRules))
	} else {
		mux.HandleFunc("GET /api/v1/ai/settings", notImplemented("ai/settings/get"))
		mux.HandleFunc("PUT /api/v1/ai/settings", notImplemented("ai/settings/update"))
		mux.HandleFunc("DELETE /api/v1/ai/settings/rules", notImplemented("ai/settings/reset"))
	}
	if deps.ForecastController != nil {
		mux.Handle("POST /api/v1/forecasts/1q", limitAI("forecasts-1q", withRoles(deps.ForecastController.Create1Q, models.RoleAdmin, models.RoleSupervisor)))
		mux.Handle("GET /api/v1/forecasts/{id}", withRoles(deps.ForecastController.GetByID, models.RoleAdmin, models.RoleSupervisor))
	} else {
		mux.HandleFunc("POST /api/v1/forecasts/1q", notImplemented("forecasts/1q"))
		mux.HandleFunc("GET /api/v1/forecasts/{id}", notImplemented("forecasts/detail"))
	}

	// Sub-Ledger Master Data
	if deps.SubledgerMasterController != nil {
		mux.Handle("GET /api/v1/periods", withRoles(deps.SubledgerMasterController.ListPeriods, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff, models.RoleExecutive))
		mux.Handle("POST /api/v1/periods", adminOnly(deps.SubledgerMasterController.CreatePeriod))
		mux.Handle("PATCH /api/v1/periods/{id}", adminOnly(deps.SubledgerMasterController.UpdatePeriod))
		mux.Handle("DELETE /api/v1/periods/{id}", adminOnly(deps.SubledgerMasterController.DeletePeriod))
		mux.Handle("GET /api/v1/accounts", withRoles(deps.SubledgerMasterController.ListAccounts, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff, models.RoleExecutive))
		mux.Handle("POST /api/v1/accounts", adminOnly(deps.SubledgerMasterController.CreateAccount))
		mux.Handle("GET /api/v1/parties", withRoles(deps.SubledgerMasterController.ListParties, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("POST /api/v1/parties", middleware.FirebaseAuth(deps.Verifier)(middleware.RequireRoles(models.RoleAdmin, models.RoleSupervisor, models.RoleStaff)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if ac, ok := middleware.GetAuthContext(r.Context()); ok {
				restricted := ac.Role == models.RoleStaff || (ac.Role == models.RoleSupervisor && len(ac.Scopes) > 0)
				if restricted && !ac.HasScope(models.ScopeSales) && !ac.HasScope(models.ScopeProcurement) {
					models.WriteJSON(w, http.StatusForbidden, models.APIResponse{
						Success: false,
						Error:   "insufficient scope permissions for creating party",
					})
					return
				}
			}
			deps.SubledgerMasterController.CreateParty(w, r)
		}))))
		mux.Handle("PATCH /api/v1/parties/{id}", adminOnly(deps.SubledgerMasterController.UpdateParty))
		mux.Handle("GET /api/v1/dimensions", withRoles(deps.SubledgerMasterController.ListDimensions, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("POST /api/v1/dimensions", adminOnly(deps.SubledgerMasterController.CreateDimension))
		mux.Handle("GET /api/v1/tax-codes", withRoles(deps.SubledgerMasterController.ListTaxCodes, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("POST /api/v1/tax-codes", adminOnly(deps.SubledgerMasterController.CreateTaxCode))
		mux.Handle("GET /api/v1/fx-rates", withRoles(deps.SubledgerMasterController.ListFXRates, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("POST /api/v1/fx-rates", adminOnly(deps.SubledgerMasterController.CreateFXRate))
	}

	// Sub-Ledger AR/AP Documents & Attachments
	if deps.SubledgerDocController != nil {
		mux.Handle("GET /api/v1/documents", withRoles(deps.SubledgerDocController.ListDocuments, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("GET /api/v1/documents/{id}", withRoles(deps.SubledgerDocController.GetDocument, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("POST /api/v1/documents", withRoles(deps.SubledgerDocController.CreateDocument, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("PATCH /api/v1/documents/{id}/status", withRoles(deps.SubledgerDocController.UpdateDocumentStatus, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("GET /api/v1/attachments", withRoles(deps.SubledgerDocController.ListAttachments, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("POST /api/v1/attachments", withRoles(deps.SubledgerDocController.CreateAttachment, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
	}

	// Sub-Ledger Treasury (Payments, Allocations, Bank & Reconciliation)
	if deps.SubledgerTreasuryController != nil {
		mux.Handle("GET /api/v1/payments", withRolesAndStaffScope(deps.SubledgerTreasuryController.ListPayments, models.ScopeTreasury, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("POST /api/v1/payments", withRolesAndStaffScope(deps.SubledgerTreasuryController.CreatePayment, models.ScopeTreasury, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("POST /api/v1/payments/{id}/allocations", withRolesAndStaffScope(deps.SubledgerTreasuryController.AllocatePayment, models.ScopeTreasury, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("GET /api/v1/bank-accounts", withRolesAndStaffScope(deps.SubledgerTreasuryController.ListBankAccounts, models.ScopeTreasury, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("POST /api/v1/bank-accounts", withRolesAndStaffScope(deps.SubledgerTreasuryController.CreateBankAccount, models.ScopeTreasury, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("GET /api/v1/bank-transactions", withRolesAndStaffScope(deps.SubledgerTreasuryController.ListBankTransactions, models.ScopeTreasury, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("POST /api/v1/bank-transactions", withRolesAndStaffScope(deps.SubledgerTreasuryController.CreateBankTransaction, models.ScopeTreasury, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("POST /api/v1/reconciliations", withRolesAndStaffScope(deps.SubledgerTreasuryController.CreateReconciliationMatch, models.ScopeTreasury, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
	}

	// Sub-Ledger Fixed Assets & Depreciation
	if deps.SubledgerAssetController != nil {
		mux.Handle("GET /api/v1/fixed-assets", withRolesAndStaffScope(deps.SubledgerAssetController.ListFixedAssets, models.ScopeAssets, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("POST /api/v1/fixed-assets", withRolesAndStaffScope(deps.SubledgerAssetController.CreateFixedAsset, models.ScopeAssets, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("GET /api/v1/fixed-assets/{id}/depreciations", withRolesAndStaffScope(deps.SubledgerAssetController.ListDepreciationEntries, models.ScopeAssets, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("POST /api/v1/fixed-assets/{id}/depreciations", withRolesAndStaffScope(deps.SubledgerAssetController.CreateDepreciationEntry, models.ScopeAssets, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
	}

	// Sub-Ledger Approval Workflow, Optimistic-Locked Edits & Revision History (4 tabs)
	if deps.SubledgerWorkflowController != nil {
		allSubledger := []models.Role{models.RoleAdmin, models.RoleSupervisor, models.RoleStaff}
		mux.Handle("POST /api/v1/subledger/{entity_type}/{id}/submit-to-supervisor", withRoles(deps.SubledgerWorkflowController.SubmitToSupervisor, allSubledger...))
		mux.Handle("POST /api/v1/subledger/{entity_type}/{id}/request-revision", withRoles(deps.SubledgerWorkflowController.RequestRevision, models.RoleAdmin, models.RoleSupervisor))
		mux.Handle("POST /api/v1/subledger/{entity_type}/{id}/submit-to-admin", withRoles(deps.SubledgerWorkflowController.SubmitToAdmin, models.RoleAdmin, models.RoleSupervisor))
		mux.Handle("POST /api/v1/subledger/{entity_type}/{id}/approve", adminOnly(deps.SubledgerWorkflowController.ApproveAndPost))
		mux.Handle("POST /api/v1/subledger/{entity_type}/{id}/reject", adminOnly(deps.SubledgerWorkflowController.Reject))
		mux.Handle("GET /api/v1/subledger/{entity_type}/{id}/revisions", withRoles(deps.SubledgerWorkflowController.GetRevisions, allSubledger...))
		mux.Handle("PATCH /api/v1/subledger/{entity_type}/{id}", withRoles(deps.SubledgerWorkflowController.EditRecord, allSubledger...))
		mux.Handle("DELETE /api/v1/subledger/{entity_type}/{id}", withRoles(deps.SubledgerWorkflowController.DeleteRecord, models.RoleAdmin, models.RoleStaff))
	}

	// Supervisor Edit/Delete Change Requests (PENDING_ADMIN_APPROVAL)
	if deps.ChangeRequestController != nil {
		mux.Handle("POST /api/v1/change-requests", withRoles(deps.ChangeRequestController.Submit, models.RoleAdmin, models.RoleSupervisor))
		mux.Handle("GET /api/v1/change-requests", withRoles(deps.ChangeRequestController.List, models.RoleAdmin, models.RoleSupervisor))
		mux.Handle("POST /api/v1/change-requests/{id}/review", adminOnly(deps.ChangeRequestController.Review))
	}

	// Enterprise Expansion v2.0 (Operating Mode, Delegated RBAC Queue, Checklists, AI Tracer & Executive Dashboard)
	if deps.EnterpriseController != nil {
		mux.Handle("GET /api/v1/companies/{id}/mode", withRoles(deps.EnterpriseController.GetMode, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff, models.RoleExecutive))
		// Direct mode switching is locked to prevent bypassing OTP / Dual Approval (SoD) workflow.
		mux.Handle("PATCH /api/v1/companies/{id}/mode", modeApprovalAccess(func(w http.ResponseWriter, r *http.Request) {
			models.WriteJSON(w, http.StatusConflict, models.APIResponse{
				Success: false,
				Code:    "MODE_APPROVAL_REQUIRED",
				Error:   "perubahan mode langsung dinonaktifkan; ajukan melalui POST /api/v1/companies/{id}/mode/requests",
			})
		}))

		mux.Handle("POST /api/v1/rbac/requests", withRoles(deps.EnterpriseController.SubmitRBACRequest, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("GET /api/v1/rbac/requests", withRoles(deps.EnterpriseController.ListRBACRequests, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("POST /api/v1/rbac/requests/{id}/approve", adminOnly(deps.EnterpriseController.ApproveRBACRequest))
		mux.Handle("POST /api/v1/rbac/requests/{id}/reject", adminOnly(deps.EnterpriseController.RejectRBACRequest))

		mux.Handle("GET /api/v1/periods/{id}/checklists", withRoles(deps.EnterpriseController.ListChecklists, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("PATCH /api/v1/periods/{id}/checklists", withRoles(deps.EnterpriseController.UpdateChecklist, models.RoleAdmin, models.RoleSupervisor, models.RoleStaff))
		mux.Handle("POST /api/v1/periods/{id}/roll-forward", adminOnly(deps.EnterpriseController.RollForwardPeriod))

		mux.Handle("POST /api/v1/ai-traces/run", limitAI("ai-traces-run", withRoles(deps.EnterpriseController.RunAITrace, models.RoleAdmin, models.RoleSupervisor)))
		mux.Handle("GET /api/v1/ai-traces/rules", withRoles(deps.EnterpriseController.GetAITraceRules, models.RoleAdmin, models.RoleSupervisor))
		mux.Handle("PUT /api/v1/ai-traces/rules", withRoles(deps.EnterpriseController.UpdateAITraceRules, models.RoleAdmin, models.RoleSupervisor))
		mux.Handle("GET /api/v1/ai-traces/{id}/findings", withRoles(deps.EnterpriseController.ListAIFindings, models.RoleAdmin, models.RoleSupervisor, models.RoleExecutive))
		mux.Handle("POST /api/v1/ai-traces/findings/{id}/review", withRoles(deps.EnterpriseController.ReviewAIFinding, models.RoleAdmin, models.RoleSupervisor))

		mux.Handle("GET /api/v1/executive/dashboard", withRoles(deps.EnterpriseController.GetExecutiveDashboard, models.RoleAdmin, models.RoleSupervisor, models.RoleExecutive))
	}

	// Operating Mode Change Approval Workflow (single_admin_otp & dual_approval SoD)
	if deps.ModeApprovalController != nil {
		mux.Handle("POST /api/v1/companies/{id}/mode/requests", modeApprovalAccess(deps.ModeApprovalController.CreateRequest))
		mux.Handle("GET /api/v1/companies/{id}/mode/requests", modeApprovalAccess(deps.ModeApprovalController.ListRequests))
		mux.Handle("POST /api/v1/companies/{id}/mode/requests/{reqId}/verify-otp", modeApprovalAccess(deps.ModeApprovalController.VerifyOTP))
		mux.Handle("POST /api/v1/companies/{id}/mode/requests/{reqId}/resend-otp", modeApprovalAccess(deps.ModeApprovalController.ResendOTP))
		mux.Handle("POST /api/v1/companies/{id}/mode/requests/{reqId}/approve", modeApprovalAccess(deps.ModeApprovalController.Approve))
		mux.Handle("POST /api/v1/companies/{id}/mode/requests/{reqId}/reject", modeApprovalAccess(deps.ModeApprovalController.Reject))
		mux.Handle("POST /api/v1/companies/{id}/mode/requests/{reqId}/cancel", modeApprovalAccess(deps.ModeApprovalController.Cancel))
	}

	var corsHandler func(http.Handler) http.Handler
	if deps.Config != nil && len(deps.Config.CORSAllowedOrigins) > 0 {
		corsHandler = middleware.CORSWithOrigins(deps.Config.CORSAllowedOrigins)
	} else {
		corsHandler = middleware.CORS
	}
	return middleware.Logger(
		middleware.SecurityHeaders(
			corsHandler(
				middleware.BodyLimit(2 << 20)(
					middleware.Gzip(mux),
				),
			),
		),
	)
}
