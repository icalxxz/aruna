package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"backend/internal/ai"
	"backend/internal/config"
	"backend/internal/controllers"
	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/repositories"
	"backend/internal/routes"
	"backend/internal/services"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("failed to load config: %v", err)
	}
	if err := cfg.ValidateProduction(); err != nil {
		log.Fatalf("production config validation failed: %v", err)
	}

	rules, err := ai.LoadRules(cfg.AIRulesDir, cfg.AIRulesVersion)
	if err != nil {
		log.Printf("warning: failed to load AI rules (%s/%s): %v", cfg.AIRulesDir, cfg.AIRulesVersion, err)
	} else {
		log.Printf("loaded AI rules version=%s sha256=%s", rules.Version, rules.RulesSHA256)
	}

	geminiClient, err := ai.NewConfiguredClient(cfg.GeminiAPIKey, cfg.AIModel, cfg.AITimeout, cfg.AIMaxRetries)
	if err != nil {
		log.Fatal(err)
	}
	cfg.AIModel = geminiClient.Model
	emailService := services.NewEmailService(cfg.ResendAPIKey, cfg.ResendFromEmail, cfg.AppEnv)
	memberCache := middleware.NewMemberCache(cfg.MemberCacheTTL)

	initCtx, initCancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer initCancel()

	// Optional live Supabase PostgreSQL pool
	var dbPool *pgxpool.Pool
	if cfg.DatabaseURL != "" {
		pool, err := config.NewPostgresPool(initCtx, cfg.DatabaseURL)
		if err != nil {
			log.Printf("warning: failed to connect to Postgres: %v", err)
		} else {
			dbPool = pool
			defer dbPool.Close()
			log.Println("connected to Supabase PostgreSQL")
		}
	}

	// Optional live Firebase Admin SDK + Firestore verifier
	var verifier *services.FirebaseTokenVerifier
	var middlewareVerifier middleware.TokenVerifier
	var memberRepo *repositories.FirestoreMemberRepo
	if cfg.FirebaseCredentialsJSON != "" || cfg.FirebaseCredentialsFile != "" {
		if fbApp, err := config.NewFirebaseApp(initCtx, cfg.FirebaseProjectID, cfg.FirebaseCredentialsFile, cfg.FirebaseCredentialsJSON); err != nil {
			log.Printf("warning: Firebase not initialized: %v", err)
		} else {
			authClient, authErr := config.NewFirebaseAuthClient(initCtx, fbApp)
			fsClient, fsErr := config.NewFirestoreClient(initCtx, fbApp)
			if authErr != nil {
				log.Printf("warning: Firebase Auth client failed: %v", authErr)
			}
			if fsErr != nil {
				log.Printf("warning: Firestore client failed: %v", fsErr)
			}
			if authErr == nil && fsErr == nil {
				defer fsClient.Close()
				memberRepo = repositories.NewFirestoreMemberRepo(fsClient)
				verifier = services.NewFirebaseTokenVerifier(authClient, memberRepo, memberCache)
				middlewareVerifier = verifier
				log.Println("initialized Firebase Auth & Firestore")
			}
		}
	}

	var logStore services.RotationLogStore
	var memberStore controllers.MemberStore
	var onboardingStore controllers.AuthOnboardingStore
	var otpStore services.OTPStore
	var resetTokenStore services.PasswordResetTokenStore
	if memberRepo != nil {
		logStore = memberRepo
		memberStore = memberRepo
		onboardingStore = memberRepo
		otpStore = memberRepo
		resetTokenStore = memberRepo
	}
	var rawVerifier controllers.RawTokenVerifier
	if verifier != nil {
		rawVerifier = verifier
	}
	otpSecret := cfg.OTPSecret
	if otpSecret == "" {
		otpSecret = cfg.CodePepper
	}
	otpSvc := services.NewOTPService(otpStore, emailService, otpSecret, cfg.OTPTTL, cfg.OTPResendCooldown)
	resetTokenSvc := services.NewPasswordResetTokenService(resetTokenStore, 10*time.Minute)
	rotationSvc := services.NewCodeRotationService(cfg.CodePepper, cfg.RoutineCodeRotationDays, emailService, logStore)
	authCtrl := controllers.NewAuthController(rawVerifier, onboardingStore, memberCache, cfg.CodePepper, cfg.RoutineCodeRotationDays)
	authCtrl.SetOTPService(otpSvc)
	authCtrl.SetResetTokenService(resetTokenSvc)
	authCtrl.SetSessionConfig(otpSecret, cfg.AppEnv == "production")
	authCtrl.SetOTPRateLimiters(
		middleware.NewOTPRateLimiter(20, 15*time.Minute),
		middleware.NewOTPRateLimiter(5, 15*time.Minute),
	)
	authCtrl.SetDailyEmailRateLimiter(middleware.NewOTPRateLimiter(10, 24*time.Hour))
	if verifier != nil {
		authCtrl.SetPasswordUpdater(verifier)
		authCtrl.SetUserLookup(verifier)
	}
	codeCtrl := controllers.NewCodeController(rotationSvc)
	memberCtrl := controllers.NewMemberController(memberStore, memberCache)
	workspaceOpsCtrl := controllers.NewWorkspaceOpsController(memberRepo)

	var journalRepo services.JournalRepository
	var crJournalStore controllers.ChangeRequestJournalStore
	var crSubledgerStore controllers.ChangeRequestSubledgerStore
	var crMasterStore controllers.ChangeRequestMasterStore
	var cashflowRepo services.CashflowRepository
	var financialReportStore controllers.FinancialReportStore
	var auditStore services.AuditStore
	var auditQueryStore controllers.AuditQueryStore
	var forecastStore controllers.ForecastStore
	var subledgerMasterStore controllers.SubledgerMasterStore
	var subledgerDocStore controllers.SubledgerDocStore
	var subledgerTreasuryStore controllers.SubledgerTreasuryStore
	var subledgerAssetStore controllers.SubledgerAssetStore
	var subledgerWorkflowStore controllers.SubledgerWorkflowStore
	if dbPool != nil {
		pgJournalRepo := repositories.NewPostgresJournalRepo(dbPool)
		journalRepo = pgJournalRepo
		crJournalStore = pgJournalRepo
		cashflowRepo = repositories.NewPostgresCashflowRepo(dbPool)
		financialReportStore = repositories.NewPostgresFinancialReportRepo(dbPool)
		pgAuditRepo := repositories.NewPostgresAuditRepo(dbPool)
		auditStore = pgAuditRepo
		auditQueryStore = pgAuditRepo
		forecastStore = repositories.NewPostgresForecastRepo(dbPool)
		pgMasterRepo := repositories.NewPostgresSubledgerMasterRepo(dbPool)
		subledgerMasterStore = pgMasterRepo
		crMasterStore = pgMasterRepo
		opsRepo := repositories.NewPostgresSubledgerOpsRepo(dbPool)
		subledgerDocStore = opsRepo
		subledgerTreasuryStore = opsRepo
		subledgerAssetStore = opsRepo
		subledgerWorkflowStore = repositories.NewPostgresSubledgerWorkflowRepo(dbPool)
		crSubledgerStore = opsRepo
	}
	journalSvc := services.NewJournalService(journalRepo)
	journalCtrl := controllers.NewJournalController(journalSvc)
	if memberRepo != nil {
		journalCtrl.SetNotifier(memberRepo)
	}
	cashflowSvc := services.NewCashflowService(cashflowRepo)
	cashflowCtrl := controllers.NewCashflowController(cashflowSvc)
	financialReportCtrl := controllers.NewFinancialReportController(financialReportStore)
	auditSvc := services.NewAuditService(rules, cfg.AIModel, geminiClient, auditStore)
	auditCtrl := controllers.NewAuditController(auditSvc, cashflowSvc, auditQueryStore, geminiClient, rules)
	auditCtrl.SetFinancialReportStore(financialReportStore)
	aiSettingsCtrl := controllers.NewAISettingsController(memberRepo, geminiClient.APIKey != "")
	provider := geminiClient.Provider
	if provider == "" {
		provider = "gemini"
	}
	aiSettingsCtrl.SetProvider(provider, geminiClient.Model)
	aiSettingsCtrl.SetAllowLocalURLs(cfg.AIAllowLocalURLs)
	if cfg.AIKeyEncryptionKey != "" {
		encKey, keyErr := ai.ParseEncryptionKey(cfg.AIKeyEncryptionKey)
		if keyErr != nil {
			log.Printf("warning: invalid AI_KEY_ENCRYPTION_KEY: %v", keyErr)
		} else {
			aiSettingsCtrl.SetEncryptionKey(encKey)
		}
	} else {
		log.Println("warning: AI_KEY_ENCRYPTION_KEY is not set; saving BYOK AI keys will fail until configured")
	}
	forecastCtrl := controllers.NewForecastController(rules, cfg.AIModel, geminiClient, forecastStore)
	if memberRepo != nil {
		auditCtrl.SetAISettingsStore(memberRepo)
		auditCtrl.SetAIResolver(aiSettingsCtrl.ResolveCompanyAI)
		forecastCtrl.SetAISettingsStore(memberRepo)
		forecastCtrl.SetAIResolver(aiSettingsCtrl.ResolveCompanyAI)
	}
	subledgerMasterCtrl := controllers.NewSubledgerMasterController(subledgerMasterStore)
	subledgerDocCtrl := controllers.NewSubledgerDocController(subledgerDocStore)
	subledgerTreasuryCtrl := controllers.NewSubledgerTreasuryController(subledgerTreasuryStore)
	subledgerTreasuryCtrl.SetJournalCreator(journalSvc)
	subledgerAssetCtrl := controllers.NewSubledgerAssetController(subledgerAssetStore)
	subledgerWorkflowCtrl := controllers.NewSubledgerWorkflowController(subledgerWorkflowStore)
	if memberRepo != nil {
		subledgerWorkflowCtrl.SetNotifier(memberRepo)
	}
	var crStore controllers.ChangeRequestStore
	if memberRepo != nil {
		crStore = memberRepo
	}
	changeRequestCtrl := controllers.NewChangeRequestController(crStore, crJournalStore, crSubledgerStore, crMasterStore)
	var entAuditLogger services.AuditLogger
	if dbPool != nil {
		entAuditLogger = repositories.NewPostgresAuditLogRepo(dbPool)
	}
	enterpriseSvc := services.NewEnterpriseService(emailService, memberCache, entAuditLogger)
	if dbPool != nil {
		enterpriseSvc.SetModeStore(repositories.NewPostgresCompanyModeRepo(dbPool))
	}
	enterpriseCtrl := controllers.NewEnterpriseController(enterpriseSvc)
	var modeApprovalStore services.ModeApprovalStore
	if dbPool != nil {
		modeApprovalStore = repositories.NewPostgresModeApprovalRepo(dbPool)
	}
	var modeMemberLister services.CompanyMemberLister
	if memberRepo != nil {
		modeMemberLister = memberRepo
	}
	modeApprovalSvc := services.NewModeApprovalService(modeApprovalStore, modeMemberLister, enterpriseSvc, emailService, otpSecret)
	modeApprovalCtrl := controllers.NewModeApprovalController(modeApprovalSvc)
	aiSettingsCtrl.SetModeLookup(func(companyID string) models.OperatingMode {
		return enterpriseSvc.GetOperatingMode(companyID)
	})
	if dbPool != nil {
		companyRepo := repositories.NewPostgresCompanyRepo(dbPool)
		auditLogRepo := repositories.NewPostgresAuditLogRepo(dbPool)
		authCtrl.SetCompanySyncer(companyRepo)
		authCtrl.SetAuditLogger(auditLogRepo)
		journalCtrl.SetAuditLogger(auditLogRepo)
		memberCtrl.SetAuditLogger(auditLogRepo)
		codeCtrl.SetAuditLogger(auditLogRepo)
		auditCtrl.SetAuditLogger(auditLogRepo)
		aiSettingsCtrl.SetAuditLogger(auditLogRepo)
		forecastCtrl.SetAuditLogger(auditLogRepo)
		subledgerMasterCtrl.SetAuditLogger(auditLogRepo)
		subledgerDocCtrl.SetAuditLogger(auditLogRepo)
		subledgerTreasuryCtrl.SetAuditLogger(auditLogRepo)
		subledgerAssetCtrl.SetAuditLogger(auditLogRepo)
		subledgerWorkflowCtrl.SetAuditLogger(auditLogRepo)
		changeRequestCtrl.SetAuditLogger(auditLogRepo)
	}

 var agentCtrl *controllers.AgentController
 if dbPool != nil && memberRepo != nil {
  agentCtrl = &controllers.AgentController{
   Agent: &services.AuditAgent{Planner: geminiClient, Journals: journalRepo, Cashflow: cashflowSvc},
   Runs: repositories.NewAgentRunRepo(dbPool), Tasks: memberRepo,
   AIResolver: aiSettingsCtrl.ResolveCompanyAI, BaseClient: geminiClient,
  }
 }
	handler := routes.NewRouter(routes.Dependencies{
  AgentController: agentCtrl,
		Config:                      cfg,
		DB:                          dbPool,
		AIRules:                     rules,
		GeminiClient:                geminiClient,
		EmailService:                emailService,
		MemberCache:                 memberCache,
		Verifier:                    middlewareVerifier,
		AuthController:              authCtrl,
		CodeController:              codeCtrl,
		MemberController:            memberCtrl,
		WorkspaceOpsController:      workspaceOpsCtrl,
		JournalController:           journalCtrl,
		CashflowController:          cashflowCtrl,
		FinancialReportController:   financialReportCtrl,
		AuditController:             auditCtrl,
		AISettingsController:        aiSettingsCtrl,
		ForecastController:          forecastCtrl,
		SubledgerMasterController:   subledgerMasterCtrl,
		SubledgerDocController:      subledgerDocCtrl,
		SubledgerTreasuryController: subledgerTreasuryCtrl,
		SubledgerAssetController:    subledgerAssetCtrl,
		SubledgerWorkflowController: subledgerWorkflowCtrl,
		ChangeRequestController:     changeRequestCtrl,
		EnterpriseController:        enterpriseCtrl,
		ModeApprovalController:      modeApprovalCtrl,
	})

	srv := &http.Server{
		Addr:              ":" + cfg.AppPort,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      90 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	go func() {
		log.Printf("aruna.org backend listening on :%s (env=%s)", cfg.AppPort, cfg.AppEnv)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server error: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("graceful shutdown error: %v", err)
	}
	log.Println("server stopped")
}
