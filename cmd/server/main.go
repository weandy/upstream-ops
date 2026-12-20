package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/bejix/upstream-ops/backend/api"
	"github.com/bejix/upstream-ops/backend/channel"
	"github.com/bejix/upstream-ops/backend/config"
	"github.com/bejix/upstream-ops/backend/crypto"
	embedsvc "github.com/bejix/upstream-ops/backend/embed"
	"github.com/bejix/upstream-ops/backend/gateway"
	"github.com/bejix/upstream-ops/backend/intelligence"
	"github.com/bejix/upstream-ops/backend/intelligence/llmclient"
	"github.com/bejix/upstream-ops/backend/ipgeo"
	"github.com/bejix/upstream-ops/backend/logger"
	"github.com/bejix/upstream-ops/backend/monitor"
	"github.com/bejix/upstream-ops/backend/notify"
	"github.com/bejix/upstream-ops/backend/runtimeconfig"
	"github.com/bejix/upstream-ops/backend/scheduler"
	"github.com/bejix/upstream-ops/backend/siteops"
	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/bejix/upstream-ops/web"
	"github.com/gin-gonic/gin"

	// 注册 connector 实现。
	_ "github.com/bejix/upstream-ops/backend/connector/newapi"
	_ "github.com/bejix/upstream-ops/backend/connector/sub2api"
)

func main() {
	configPath := flag.String("config", "", "path to config.yaml (optional; env vars also supported)")
	flag.Parse()

	cfg, usedConfigPath, err := config.LoadWithPath(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load config failed: %v\n", err)
		os.Exit(1)
	}
	resolvedConfigPath := config.ResolvePath(*configPath, usedConfigPath)

	log := logger.New(cfg.Log.Level, cfg.Log.Format)
	log.Info("starting UpstreamOps", "port", cfg.Server.Port, "mode", cfg.Server.Mode)

	if cfg.Server.RequireSecureAuth {
		if err := config.ValidateSecureAuth(cfg.Auth, cfg.Security.AppSecret); err != nil {
			log.Error("secure auth check failed", "err", err)
			os.Exit(1)
		}
	}

	if _, err := os.Stat(resolvedConfigPath); errors.Is(err, os.ErrNotExist) {
		bootstrapCfg := *cfg
		bootstrapCfg.Server.RequireSecureAuth = false
		if strings.TrimSpace(os.Getenv("SERVER_TRUSTED_PROXIES")) != "" {
			bootstrapCfg.Server.TrustedProxies = nil
		}
		if err := config.Save(resolvedConfigPath, &bootstrapCfg); err != nil {
			log.Error("create config failed", "path", resolvedConfigPath, "err", err)
			os.Exit(1)
		}
		log.Info("config bootstrapped from defaults and env", "path", resolvedConfigPath)
	} else {
		log.Info("config loaded", "path", resolvedConfigPath, "dynamic_source", "file", "infra_source", "env_over_file")
	}

	cipher, err := crypto.NewCipher(cfg.Security.AppSecret)
	if err != nil {
		log.Error("init cipher failed (set APP_SECRET)", "err", err)
		os.Exit(1)
	}

	// Auth：默认开启（admin / admin_ops），首次登录后强制要求修改账号密码；
	// 显式关闭（AUTH_ENABLED=false 或 config.yaml 中 auth.enabled: false）时免 token。
	authSvc, err := runtimeconfig.BuildAuth(cfg.Auth, cfg.Security.AppSecret)
	if err != nil {
		log.Error("init auth failed (set ADMIN_USERNAME / ADMIN_PASSWORD or AUTH_ENABLED=false)", "err", err)
		os.Exit(1)
	}
	if authSvc != nil {
		if authSvc.MustChangeCredentials() {
			log.Warn("auth enabled with default credentials; credential change required on first login", "username", cfg.Auth.Username)
		} else {
			log.Info("auth enabled", "username", cfg.Auth.Username)
		}
	} else {
		log.Warn("auth disabled — all /api/* endpoints are open; set AUTH_ENABLED=true for production exposure")
	}

	db, err := storage.Open(cfg.Database.ToStorageConfig())
	if err != nil {
		log.Error("open database failed", "err", err)
		os.Exit(1)
	}
	if err := storage.AutoMigrate(db); err != nil {
		log.Error("auto migrate failed", "err", err)
		os.Exit(1)
	}

	readDB, err := storage.OpenReadDB(cfg.Database.ToStorageConfig(), db)
	if err != nil {
		log.Error("open read database failed", "err", err)
		os.Exit(1)
	}
	if readDB != db {
		pool, _ := readDB.DB()
		defer pool.Close()
	}

	channels := storage.NewChannels(db)
	authSessions := storage.NewAuthSessions(db)
	captchas := storage.NewCaptchas(db)
	notifies := storage.NewNotifications(db)
	announcements := storage.NewUpstreamAnnouncements(db)
	rates := storage.NewRates(db)
	monLogs := storage.NewMonitorLogs(db)
	gatewayGroups := storage.NewGatewayGroups(db)
	gatewayKeys := storage.NewGatewayKeys(db)
	gatewayRoutes := storage.NewGatewayRoutes(db)
	gatewayProviders := storage.NewGatewayProviders(db)
	gatewayUsage := storage.NewGatewayUsageLogs(db)
	modelPrices := storage.NewModelPriceOverrides(db)

	channelSvc := channel.NewService(channels, authSessions, captchas, rates, monLogs, cipher)
	channelSvc.UpdateProxyConfig(cfg.Proxy)
	channelSvc.UpdateUpstreamConfig(cfg.Upstream)
	gatewaySvc := gateway.NewService(gatewayGroups, gatewayKeys, gatewayRoutes, gatewayUsage, modelPrices, channels, channelSvc, cipher, log)
	gatewaySvc.SetProviders(gatewayProviders)
	gatewaySvc.UpdateProxyConfig(cfg.Proxy)
	gatewaySvc.UpdateUpstreamConfig(cfg.Upstream)
	gatewaySvc.UpdateGatewayConfig(cfg.Gateway)
	gatewaySvc.StartPricing(cfg.Pricing)
	defer gatewaySvc.Stop()
	dispatcher := notify.NewDispatcher(notifies, cipher, log, notify.Policy{
		NotificationPrefix:                       cfg.App.NotificationPrefix,
		MinChangePct:                             cfg.Notifications.MinChangePct,
		BalanceLowCooldown:                       time.Duration(cfg.Notifications.BalanceLowCooldownMinutes) * time.Minute,
		SubscriptionDailyRemainingThresholdPct:   cfg.Notifications.SubscriptionDailyRemainingThresholdPct,
		SubscriptionWeeklyRemainingThresholdPct:  cfg.Notifications.SubscriptionWeeklyRemainingThresholdPct,
		SubscriptionMonthlyRemainingThresholdPct: cfg.Notifications.SubscriptionMonthlyRemainingThresholdPct,
		SubscriptionExpiryThreshold:              time.Duration(cfg.Notifications.SubscriptionExpiryThresholdHours) * time.Hour,
		SubscriptionAlertCooldown:                time.Duration(cfg.Notifications.SubscriptionAlertCooldownMinutes) * time.Minute,
		IntelligenceAlertCooldown:                time.Duration(cfg.Notifications.IntelligenceAlertCooldownMinutes) * time.Minute,
		SendMaxAttempts:                          cfg.Notifications.SendMaxAttempts,
	})
	dispatcher.UpdateProxyConfig(cfg.Proxy)
	monitorSvc := monitor.NewService(channels, announcements, rates, monLogs, channelSvc, dispatcher, log)
	intelCfg := cfg.Intelligence.WithDefaults()
	intelligenceSvc := intelligence.NewService(db, cipher, channelSvc, llmclient.New(), log)
	intelligenceSvc.SetPricingCatalog(gatewaySvc.Pricing)
	intelligenceSvc.Costs.SetReadDB(readDB)
	intelligenceSvc.UpdateProxyConfig(cfg.Proxy)
	intelligenceSvc.UpdateUpstreamConfig(cfg.Upstream)
	intelligenceSvc.SetLMFPDDataDir(intelCfg.LMFPDDataDir)
	intelligenceSvc.UpdateBackoffConfig(intelCfg)
	intelAlerter := intelligence.NewAlerter(intelligenceSvc.Liveness, intelligenceSvc.Runs, dispatcher, log)
	intelAlerter.SetCooldownStore(notifies)
	intelligenceSvc.SetResultHook(intelAlerter.HandleResult)
	intelligenceSvc.Start(time.Duration(intelCfg.TickIntervalSeconds)*time.Second, intelCfg.Concurrency)
	defer intelligenceSvc.Stop()
	embedSvc := embedsvc.NewService(db, intelligenceSvc)
	embedSvc.UpdateRuntimeConfig(cfg.Embed.WithDefaults())
	intelligenceSvc.SetOnPublicDataChanged(embedSvc.InvalidateSnapshots)

	var ipLocator ipgeo.Locator = ipgeo.NopLocator{}
	geoCfg := cfg.GeoIP
	if geoSvc, err := ipgeo.New(ipgeo.Options{
		Enabled:  geoCfg.Enabled,
		IPv4Path: geoCfg.IPv4Path,
		IPv6Path: geoCfg.IPv6Path,
	}); err != nil {
		log.Warn("init ipgeo service failed, continuing without ip attribution", "err", err)
	} else {
		ipLocator = geoSvc
		defer func() { _ = geoSvc.Close() }()
	}

	siteOpsSvc, siteOpsStore := siteops.NewDefaultService(
		db,
		cipher,
		cfg.SiteOps.WithDefaults(),
		cfg.Proxy,
		cfg.Upstream.WithDefaults(),
		authSvc != nil,
		log,
	)
	siteOpsStore.SetReadDB(readDB)
	siteOpsSvc.SetNotifier(dispatcher)
	siteOpsSvc.SetIPLocator(ipLocator)
	siteOpsSvc.SetUsageAuditRetention(cfg.Scheduler.Retention.SiteOpsUsageAuditDays)
	if err := siteOpsSvc.Start(); err != nil {
		log.Error("start siteops service failed", "err", err)
		os.Exit(1)
	}
	defer siteOpsSvc.Stop()

	schedulerFactory := func(scfg config.SchedulerConfig, pcfg config.ProxyConfig) *scheduler.Scheduler {
		s := scheduler.New(scfg, monitorSvc, monLogs, rates, notifies, announcements, captchas, cipher, gatewaySvc, pcfg, log)
		s.SetIntelligenceRepos(intelligenceSvc.Liveness, intelligenceSvc.Runs)
		s.SetSiteOpsStore(siteOpsStore)
		return s
	}
	sch := schedulerFactory(cfg.Scheduler, cfg.Proxy)
	if err := sch.Start(); err != nil {
		log.Error("start scheduler failed", "err", err)
		os.Exit(1)
	}

	runtimeMgr := runtimeconfig.New(
		resolvedConfigPath,
		cfg.Security.AppSecret,
		log,
		dispatcher,
		channelSvc,
		gatewaySvc,
		authSvc,
		sch,
		cfg.Proxy,
		cfg.Upstream,
		cfg.Gateway,
		schedulerFactory,
	)
	defer runtimeMgr.Stop()
	runtimeMgr.SetIntelligenceService(intelligenceSvc)
	runtimeMgr.SetEmbedService(embedSvc)
	runtimeMgr.SetSiteOpsService(siteOpsSvc)
	runtimeMgr.SetRequireSecureAuth(cfg.Server.RequireSecureAuth)

	router, err := newRouter(cfg.Server)
	if err != nil {
		log.Error("init http router failed", "err", err)
		os.Exit(1)
	}

	// 仅在嵌入了真实前端产物时挂载静态 handler。
	// 本地 `go run` 跑出来的二进制 dist 是空占位，此时由 vite dev server 接管 :3010。
	var frontendFS fs.FS
	if web.HasFrontend() {
		frontendFS = web.DistFS()
		log.Info("frontend embedded, serving SPA on /")
	} else {
		log.Info("no embedded frontend, run vite dev server separately for UI")
	}

	api.Register(router, &api.Deps{
		DB:            db,
		ReadDB:        readDB,
		Cipher:        cipher,
		Runtime:       runtimeMgr,
		Channels:      channels,
		Sessions:      authSessions,
		Captchas:      captchas,
		Notifies:      notifies,
		Announcements: announcements,
		Rates:         rates,
		MonLogs:       monLogs,
		ChannelSvc:    channelSvc,
		Monitor:       monitorSvc,
		Dispatcher:    dispatcher,
		Gateway:       gatewaySvc,
		GatewayGroups: gatewayGroups,
		GatewayKeys:   gatewayKeys,
		GatewayUsage:  gatewayUsage,
		ModelPrices:   modelPrices,
		Intelligence:  intelligenceSvc,
		Embed:         embedSvc,
		SiteOps:       siteOpsSvc,
		IPGeo:         ipLocator,
		Log:           log,
		Frontend:      frontendFS,
	})

	srv := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Server.Port),
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http server error", "err", err)
			os.Exit(1)
		}
	}()
	log.Info("http server listening", "addr", srv.Addr)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	log.Info("shutdown signal received")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Error("http shutdown error", "err", err)
	}
	log.Info("bye")
}

func newRouter(cfg config.ServerConfig) (*gin.Engine, error) {
	if strings.TrimSpace(cfg.Mode) != "" {
		gin.SetMode(cfg.Mode)
	}
	router := gin.New()
	router.Use(gin.Recovery())
	router.TrustedPlatform = ""
	if len(cfg.TrustedProxies) == 0 {
		router.ForwardedByClientIP = false
		if err := router.SetTrustedProxies(nil); err != nil {
			return nil, fmt.Errorf("disable trusted proxies: %w", err)
		}
		return router, nil
	}
	proxies, err := config.ValidateTrustedProxies(cfg.TrustedProxies)
	if err != nil {
		return nil, err
	}
	router.ForwardedByClientIP = true
	router.RemoteIPHeaders = []string{"X-Forwarded-For"}
	if err := router.SetTrustedProxies(proxies); err != nil {
		return nil, fmt.Errorf("set trusted proxies: %w", err)
	}
	return router, nil
}
