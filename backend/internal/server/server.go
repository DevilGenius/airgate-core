// Package server 提供 HTTP 服务器初始化和生命周期管理
package server

import (
	"context"
	stdsql "database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"github.com/DevilGenius/airgate-core/ent"
	"github.com/DevilGenius/airgate-core/internal/adminevents"
	appmonitor "github.com/DevilGenius/airgate-core/internal/app/monitor"
	appsettings "github.com/DevilGenius/airgate-core/internal/app/settings"
	"github.com/DevilGenius/airgate-core/internal/attempt"
	"github.com/DevilGenius/airgate-core/internal/auth"
	"github.com/DevilGenius/airgate-core/internal/billing"
	"github.com/DevilGenius/airgate-core/internal/bootstrap"
	"github.com/DevilGenius/airgate-core/internal/config"
	"github.com/DevilGenius/airgate-core/internal/httpguard"
	"github.com/DevilGenius/airgate-core/internal/infra/store"
	"github.com/DevilGenius/airgate-core/internal/infra/store/catalog"
	"github.com/DevilGenius/airgate-core/internal/infra/store/ledger"
	"github.com/DevilGenius/airgate-core/internal/plugin"
	"github.com/DevilGenius/airgate-core/internal/routegraph"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-core/internal/runtimefeatures"
	"github.com/DevilGenius/airgate-core/internal/safego"
	"github.com/DevilGenius/airgate-core/internal/scheduler"
)

// Server HTTP 服务器
type Server struct {
	cfg        *config.Config
	db         *ent.Client
	rdb        *redis.Client
	jwtMgr     *auth.JWTManager
	engine     *gin.Engine
	srv        *http.Server
	httpCancel context.CancelFunc

	// 插件系统组件
	pluginMgr      *plugin.Manager
	marketplace    *plugin.Marketplace
	extensionProxy *plugin.ExtensionProxy

	// 核心服务组件
	scheduler       *scheduler.Scheduler
	concurrency     *scheduler.ConcurrencyManager
	capacityQueue   *scheduler.CapacityQueue
	calculator      *billing.Calculator
	recorder        *billing.Recorder
	monitor         *appmonitor.Service
	runtime         *appmonitor.RuntimeSampler
	runtimeFeatures *runtimefeatures.Controller
	events          *adminevents.Service
	handlers        *bootstrap.HTTPHandlers
	// Optional in-process predicate; set before serving. Must be concurrency-safe and nonblocking.
	UpstreamFilter     func(attempt.UpstreamFacts) bool
	routingCatalog     *catalog.Repository
	executionJournal   attempt.DurableJournal
	reconciliation     billing.Reconciliation
	adjustmentFailures atomic.Uint64
	routingRuntime     *routingbundle.Runtime
	routingPublisher   *routingbundle.Publisher

	pluginStartCancel context.CancelFunc
}

// NewServer 创建 HTTP 服务器
func NewServer(cfg *config.Config, db *ent.Client, rdb *redis.Client, sqlDBOpt ...*stdsql.DB) (*Server, error) {
	if cfg.Server.Mode == "release" {
		gin.SetMode(gin.ReleaseMode)
	}

	jwtMgr := auth.NewJWTManager(cfg.JWT.Secret, cfg.JWT.ExpireHour)

	// 核心服务组件
	events := adminevents.NewService(0)
	monitorSettingsStore := store.NewSettingsStore(db)
	monitorSettingsService := appsettings.NewService(monitorSettingsStore)
	familyBackoffPolicy, err := scheduler.LoadOrInitializeFamilyTransientBackoffPolicy(context.Background(), monitorSettingsService)
	if err != nil {
		return nil, fmt.Errorf("初始化家族退避设置失败: %w", err)
	}
	sched := scheduler.NewScheduler(db, rdb)
	sched.SetFamilyTransientBackoffPolicy(familyBackoffPolicy)
	if err := sched.LoadPluginRouting(context.Background(), monitorSettingsService); err != nil {
		return nil, fmt.Errorf("初始化插件路由设置失败: %w", err)
	}
	sched.SetAccountEventPublisher(events)
	concurrency := scheduler.NewConcurrencyManager(rdb)
	concurrency.SetCapacityEventPublisher(events)
	capacityQueue := scheduler.NewCapacityQueue(64, 1024)
	calculator := billing.NewCalculator()
	recorder := billing.NewRecorder(db, 0, rdb)
	var sqlDB *stdsql.DB
	if len(sqlDBOpt) > 0 {
		sqlDB = sqlDBOpt[0]
	}
	monitorStore := store.NewMonitorStore(db)
	runtimeFeatureState, err := runtimefeatures.LoadOrInitialize(context.Background(), monitorSettingsService)
	if err != nil {
		return nil, fmt.Errorf("初始化运行时功能设置失败: %w", err)
	}
	monitorService := appmonitor.NewService(
		monitorStore,
		appmonitor.WithRedis(rdb),
		appmonitor.WithMonitorChangeBroadcaster(events),
		appmonitor.WithRequestTrace(runtimeFeatureState.RequestTraceEnabled),
	)
	if runtimeFeatureState.RequestTraceEnabled {
		slog.Warn("monitor_request_trace_enabled", "retention", "permanent", "raw_request_bodies", true, "source", "system_settings")
	}
	runtimeSampler := appmonitor.NewRuntimeSampler(sqlDB, rdb, sched, concurrency, recorder, monitorService)
	sched.SetMonitorRecorder(monitorService)
	if err := routegraph.RefreshSync(context.Background(), db); err != nil {
		slog.Warn("routegraph_init_failed", "error", err)
	}

	// 插件系统组件
	pluginDir := cfg.Plugins.Dir
	if pluginDir == "" {
		pluginDir = "data/plugins"
	}
	journalDir := billing.JournalDirectory(pluginDir, cfg.Server.BillingJournalDir)
	if err := recorder.EnableJournal(journalDir); err != nil {
		return nil, fmt.Errorf("初始化持久计费日志失败: %w", err)
	}
	pluginMgr := plugin.NewManager(pluginDir, cfg.Log.Level, cfg.Database.DSN(), db)
	if err := pluginMgr.SetRuntimeHashState(context.Background(), plugin.RuntimeHashState{
		TextEnabled:  runtimeFeatureState.TextHashEnabled,
		ImageEnabled: runtimeFeatureState.ImageHashEnabled,
	}); err != nil {
		return nil, fmt.Errorf("初始化插件运行时 Hash 失败: %w", err)
	}
	runtimeSampler.SetRuntimeCacheStatsReader(pluginMgr)
	// HostService 通过 hashicorp/go-plugin GRPCBroker 暴露给所有插件子进程，
	// 替代旧的 admin HTTP API + admin_api_key 模式。必须在加载任何插件之前注入。
	host := plugin.NewHostService(db, pluginMgr, sched, concurrency, calculator, recorder)
	runtimeFeatureController := runtimefeatures.NewController(
		monitorSettingsService,
		newRuntimeFeatureApplier(monitorService, pluginMgr),
		runtimeFeatureState,
	)

	marketOpts := []plugin.MarketplaceOption{
		plugin.WithGithubToken(cfg.Plugins.Marketplace.GithubToken),
		plugin.WithRefreshInterval(cfg.Plugins.Marketplace.RefreshInterval),
	}
	if entries := convertMarketEntries(cfg.Plugins.Marketplace.Plugins); len(entries) > 0 {
		marketOpts = append(marketOpts, plugin.WithEntries(entries))
	}
	marketplace := plugin.NewMarketplace(pluginDir, marketOpts...)
	extensionProxy := plugin.NewExtensionProxy(pluginMgr)

	engine := gin.New()
	if err := configureTrustedProxies(engine, cfg.Server.TrustedProxies); err != nil {
		return nil, err
	}

	s := &Server{
		cfg:    cfg,
		db:     db,
		rdb:    rdb,
		jwtMgr: jwtMgr,
		// gin.New 不挂默认 Logger/Recovery，由我们的中间件接管以便接入结构化日志
		engine:          engine,
		pluginMgr:       pluginMgr,
		marketplace:     marketplace,
		extensionProxy:  extensionProxy,
		scheduler:       sched,
		concurrency:     concurrency,
		capacityQueue:   capacityQueue,
		calculator:      calculator,
		recorder:        recorder,
		monitor:         monitorService,
		runtime:         runtimeSampler,
		runtimeFeatures: runtimeFeatureController,
		events:          events,
	}

	if sqlDB != nil {
		s.routingCatalog = catalog.New(sqlDB)
		journalStore := ledger.New(sqlDB)
		s.executionJournal = attempt.DurableJournal{Store: journalStore, Recorder: recorder}
		s.reconciliation = billing.Reconciliation{Store: journalStore, Recorder: recorder}
		s.initRoutingRuntime()
	}
	host.BeginGeneration = s.beginHostGeneration
	pluginMgr.SetHostService(host)
	s.handlers = bootstrap.NewHTTPHandlers(bootstrap.HTTPDependencies{
		Config:      cfg,
		DB:          db,
		Redis:       rdb,
		JWTMgr:      jwtMgr,
		PluginMgr:   pluginMgr,
		Marketplace: marketplace,
		Concurrency: concurrency,
		Scheduler:   sched,
		Monitor:     monitorService,
		Runtime:     runtimeSampler,
		Events:      events,
		Recorder:    recorder,
	})
	if s.handlers.Monitor != nil {
		s.handlers.Monitor.SetRuntimeFeatures(runtimeFeatureController)
	}
	if s.handlers.Settings != nil {
		s.handlers.Settings.SetUpdateHook(sched)
	}
	if s.handlers.AccountService != nil {
		s.handlers.AccountService.SetMonitorRecorder(monitorService)
		if s.routingCatalog != nil {
			s.handlers.AccountService.SetPublishedModels(s.routingCatalog)
		}
	}

	// 注册路由
	s.registerRoutes()

	s.srv = httpguard.NewServer(fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port), s.engine, cfg.Server.MaxInFlightRequests, cfg.Server.MaxBufferedBodyBytes)
	httpCtx, httpCancel := context.WithCancel(context.Background())
	s.httpCancel = httpCancel
	s.srv.BaseContext = func(net.Listener) context.Context { return httpCtx }

	return s, nil
}

func configureTrustedProxies(engine *gin.Engine, proxies []string) error {
	trusted := make([]string, 0, len(proxies))
	for _, proxy := range proxies {
		if proxy = strings.TrimSpace(proxy); proxy != "" {
			trusted = append(trusted, proxy)
		}
	}
	if len(trusted) == 0 {
		trusted = nil
	}
	if err := engine.SetTrustedProxies(trusted); err != nil {
		return fmt.Errorf("invalid server.trusted_proxies: %w", err)
	}
	return nil
}

// convertMarketEntries 把 config 层 MarketEntry 转换为 plugin 层 MarketplacePlugin
func convertMarketEntries(entries []config.MarketEntry) []plugin.MarketplacePlugin {
	if len(entries) == 0 {
		return nil
	}
	out := make([]plugin.MarketplacePlugin, 0, len(entries))
	for _, e := range entries {
		out = append(out, plugin.MarketplacePlugin{
			Name:        e.Name,
			Description: e.Description,
			Author:      e.Author,
			Type:        e.Type,
			GithubRepo:  e.GithubRepo,
		})
	}
	return out
}

// Start 启动 HTTP 服务器（阻塞）
func (s *Server) Start() error {
	slog.Info("server_listening", "host", s.cfg.Server.Host, "port", s.cfg.Server.Port, "addr", s.srv.Addr)
	if err := s.srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		slog.Error("server_listen_failed", "addr", s.srv.Addr, "error", err)
		return err
	}
	return nil
}

// StartPlugins 启动异步记录器和插件系统
func (s *Server) StartPlugins(ctx context.Context) {
	// 启动使用量异步记录器
	s.recorder.Start()

	pluginCtx, cancel := context.WithCancel(ctx)
	s.pluginStartCancel = cancel

	if s.executionJournal.Store != nil {
		safego.Go("execution_journal_retention", func() { s.executionJournal.RunRetention(pluginCtx) })
	}
	if s.events != nil {
		safego.Go("admin_event_service", func() { s.events.Run(pluginCtx) })
	}
	if s.scheduler != nil {
		safego.Go("account_model_success_rate_sync", func() { s.scheduler.StartModelSuccessRateSync(pluginCtx) })
	}
	safego.Go("asset_migration_loop", func() { plugin.StartAssetMigrationLoop(pluginCtx, s.db) })
	safego.Go("asset_cleanup_loop", func() { plugin.StartAssetCleanupLoop(pluginCtx, s.db) })
	safego.Go("monitor_aggregator_loop", func() { appmonitor.StartAggregatorLoop(pluginCtx, s.monitor) })
	safego.Go("monitor_worker_loop", func() { appmonitor.StartWorkerLoop(pluginCtx, s.monitor) })
	if s.monitor != nil {
		safego.Go("monitor_request_trace_loop", func() { appmonitor.StartRequestTraceLoop(pluginCtx, s.monitor) })
	}
	if s.runtime != nil {
		safego.Go("monitor_runtime_sampler", func() { s.runtime.Start(pluginCtx) })
	}

	s.pluginMgr.SetLoading(true)
	safego.Go("plugin_loader", func() {
		defer s.pluginMgr.SetLoading(false)

		// 加载已编译的插件。后台执行，避免坏插件阻塞 core 监听端口。
		if err := s.pluginMgr.LoadAll(pluginCtx); err != nil {
			slog.Error("加载插件失败（不影响核心服务）", "error", err)
		}
		if pluginCtx.Err() != nil {
			return
		}

		// 加载开发模式插件（go run 源码）
		for _, dev := range s.cfg.Plugins.Dev {
			if pluginCtx.Err() != nil {
				return
			}
			if err := s.pluginMgr.LoadDev(pluginCtx, dev.Name, dev.Path); err != nil {
				slog.Error("加载开发插件失败", "name", dev.Name, "path", dev.Path, "error", err)
			}
		}

		// 启动统一任务分发器
		if pluginCtx.Err() == nil {
			if s.routingPublisher != nil {
				// Do not report plugin loading complete before the initial route
				// validation. Coalesce the initial plugin activation events.
				changes := s.routingPublisher.ExecutionChanges
				select {
				case <-changes:
				default:
				}
				if err := s.routingPublisher.Reconcile(pluginCtx); err != nil && pluginCtx.Err() == nil {
					slog.Warn("routing_runtime_unready", "error", err)
				}
				catalogChanges := make(chan struct{}, 1)
				s.routingPublisher.CatalogChanges = catalogChanges
				safego.Go("routing_catalog_listener", func() {
					catalog.ListenChanges(pluginCtx, s.cfg.Database.DSN(), catalogChanges)
				})
				safego.Go("routing_active_reconciliation", func() {
					s.routingPublisher.Watch(pluginCtx, 30*time.Second, func(err error) {
						if pluginCtx.Err() == nil && !errors.Is(err, routingbundle.ErrNotReady) {
							slog.Warn("routing_runtime_unready", "error", err)
						}
					})
				})
			}
			s.pluginMgr.StartTaskDispatcher(pluginCtx)
		}

		if s.handlers != nil && s.handlers.AccountService != nil && pluginCtx.Err() == nil {
			s.handlers.AccountService.StartTokenRefreshLoop(pluginCtx)
		}

		// 启动插件市场后台同步（默认开启，配置 plugins.marketplace.disabled=true 可关闭）
		if !s.cfg.Plugins.Marketplace.Disabled && pluginCtx.Err() == nil {
			s.marketplace.Start(pluginCtx)
		}
	})
}

// Shutdown 优雅关闭服务器
func (s *Server) Shutdown(ctx context.Context) error {
	slog.Info("正在关闭服务器...")
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	s.recorder.StopAdmission()
	s.pluginMgr.StopTaskAdmission()
	deadline, _ := ctx.Deadline()
	grace := min(5*time.Second, time.Until(deadline)/3)
	if grace < 0 {
		grace = 0
	}
	httpGrace, cancelGrace := context.WithTimeout(ctx, grace)
	shutdownErr := s.srv.Shutdown(httpGrace)
	cancelGrace()
	if s.httpCancel != nil {
		s.httpCancel()
	}
	if shutdownErr != nil {
		_ = s.srv.Close()
		if errors.Is(shutdownErr, context.DeadlineExceeded) && ctx.Err() == nil {
			slog.Info("http_shutdown_forced_after_grace")
			shutdownErr = nil
		}
	}

	if s.pluginStartCancel != nil {
		s.pluginStartCancel()
	}

	// 停止插件市场后台同步
	var marketplaceErr error
	if !s.cfg.Plugins.Marketplace.Disabled {
		marketplaceErr = s.marketplace.StopContext(ctx)
	}

	// 停止所有插件
	taskErr := s.pluginMgr.StopTaskDispatcher(ctx)
	s.pluginMgr.StopAll(ctx)
	billingErr := s.recorder.StopContext(ctx)
	return errors.Join(shutdownErr, taskErr, billingErr, marketplaceErr)
}
