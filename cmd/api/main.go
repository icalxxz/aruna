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

	geminiClient := ai.NewGeminiClient(cfg.GeminiAPIKey, cfg.AIModel, cfg.AITimeout, cfg.AIMaxRetries)
	emailService := services.NewEmailService(cfg.ResendAPIKey, cfg.ResendFromEmail, cfg.AppEnv)
	memberCache := middleware.NewMemberCache(cfg.MemberCacheTTL)

	initCtx := context.Background()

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
	var rotationStore services.CompanyRotationStore
	if memberRepo != nil {
		logStore = memberRepo
		memberStore = memberRepo
		onboardingStore = memberRepo
		rotationStore = memberRepo
	}
	var rawVerifier controllers.RawTokenVerifier
	if verifier != nil {
		rawVerifier = verifier
	}
	rotationSvc := services.NewCodeRotationService(cfg.CodePepper, cfg.RoutineCodeRotationDays, emailService, logStore)
	authCtrl := controllers.NewAuthController(rawVerifier, onboardingStore, memberCache, cfg.CodePepper, cfg.RoutineCodeRotationDays)
	if verifier != nil {
		authCtrl.SetPasswordUpdater(verifier)
	}
	codeCtrl := controllers.NewCodeController(rotationSvc)
	memberCtrl := controllers.NewMemberController(memberStore, memberCache)
	workspaceOpsCtrl := controllers.NewWorkspaceOpsController(memberRepo)

	// Start background scheduler for routine 7-day code rotation when Firestore is active.
	schedCtx, cancelSched := context.WithCancel(context.Background())
	defer cancelSched()
	if rotationStore != nil && cfg.CodePepper != "" {
		scheduler := services.NewCodeRotationScheduler(rotationSvc, rotationStore, 1*time.Hour)
		go scheduler.Start(schedCtx)
		log.Printf("started routine code rotation scheduler (period=%dd)", cfg.RoutineCodeRotationDays)
	}

	var journalRepo services.JournalRepository
	var cashflowRepo services.CashflowRepository
	var auditStore services.AuditStore
	var auditQueryStore controllers.AuditQueryStore
	var forecastStore controllers.ForecastStore
	var subledgerMasterStore controllers.SubledgerMasterStore
	var subledgerDocStore controllers.SubledgerDocStore
	var subledgerTreasuryStore controllers.SubledgerTreasuryStore
	var subledgerAssetStore controllers.SubledgerAssetStore
	if dbPool != nil {
		journalRepo = repositories.NewPostgresJournalRepo(dbPool)
		cashflowRepo = repositories.NewPostgresCashflowRepo(dbPool)
		pgAuditRepo := repositories.NewPostgresAuditRepo(dbPool)
		auditStore = pgAuditRepo
		auditQueryStore = pgAuditRepo
		forecastStore = repositories.NewPostgresForecastRepo(dbPool)
		subledgerMasterStore = repositories.NewPostgresSubledgerMasterRepo(dbPool)
		opsRepo := repositories.NewPostgresSubledgerOpsRepo(dbPool)
		subledgerDocStore = opsRepo
		subledgerTreasuryStore = opsRepo
		subledgerAssetStore = opsRepo
	}
	journalSvc := services.NewJournalService(journalRepo)
	journalCtrl := controllers.NewJournalController(journalSvc)
	cashflowSvc := services.NewCashflowService(cashflowRepo)
	cashflowCtrl := controllers.NewCashflowController(cashflowSvc)
	auditSvc := services.NewAuditService(rules, cfg.AIModel, geminiClient, auditStore)
	auditCtrl := controllers.NewAuditController(auditSvc, cashflowSvc, auditQueryStore, geminiClient, rules)
	aiSettingsCtrl := controllers.NewAISettingsController(memberRepo, cfg.GeminiAPIKey != "")
	forecastCtrl := controllers.NewForecastController(rules, cfg.AIModel, geminiClient, forecastStore)
	if memberRepo != nil {
		auditCtrl.SetAISettingsStore(memberRepo)
		forecastCtrl.SetAISettingsStore(memberRepo)
	}
	subledgerMasterCtrl := controllers.NewSubledgerMasterController(subledgerMasterStore)
	subledgerDocCtrl := controllers.NewSubledgerDocController(subledgerDocStore)
	subledgerTreasuryCtrl := controllers.NewSubledgerTreasuryController(subledgerTreasuryStore)
	subledgerTreasuryCtrl.SetJournalCreator(journalSvc)
	subledgerAssetCtrl := controllers.NewSubledgerAssetController(subledgerAssetStore)
	var entAuditLogger services.AuditLogger
	if dbPool != nil {
		entAuditLogger = repositories.NewPostgresAuditLogRepo(dbPool)
	}
	enterpriseSvc := services.NewEnterpriseService(emailService, memberCache, entAuditLogger)
	enterpriseCtrl := controllers.NewEnterpriseController(enterpriseSvc)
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
	}

	handler := routes.NewRouter(routes.Dependencies{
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
		AuditController:             auditCtrl,
		AISettingsController:        aiSettingsCtrl,
		ForecastController:          forecastCtrl,
		SubledgerMasterController:   subledgerMasterCtrl,
		SubledgerDocController:      subledgerDocCtrl,
		SubledgerTreasuryController: subledgerTreasuryCtrl,
		SubledgerAssetController:    subledgerAssetCtrl,
		EnterpriseController:        enterpriseCtrl,
	})

	srv := &http.Server{
		Addr:              ":" + cfg.AppPort,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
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
