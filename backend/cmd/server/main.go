package main

import (
	"context"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"entgo.io/ent/dialect"
	"entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/schema"
	"github.com/gin-gonic/gin"
	_ "github.com/lib/pq"
	"github.com/redis/go-redis/v9"

	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"

	"github.com/DevilGenius/airgate-core/ent"
	"github.com/DevilGenius/airgate-core/ent/migrate"
	"github.com/DevilGenius/airgate-core/internal/billing"
	"github.com/DevilGenius/airgate-core/internal/bootstrap"
	"github.com/DevilGenius/airgate-core/internal/config"
	"github.com/DevilGenius/airgate-core/internal/i18n"
	"github.com/DevilGenius/airgate-core/internal/infra/store"
	"github.com/DevilGenius/airgate-core/internal/redisconfig"
	"github.com/DevilGenius/airgate-core/internal/safego"
	"github.com/DevilGenius/airgate-core/internal/server"
	"github.com/DevilGenius/airgate-core/internal/setup"
	"github.com/DevilGenius/airgate-core/internal/usageprojection"
	"github.com/DevilGenius/airgate-core/internal/version"
	webfs "github.com/DevilGenius/airgate-core/internal/web"
)

func main() {
	// CLI flags ------------------------------------------------------------
	// 仅声明少量必要 flag，避免 cobra 之类的额外依赖；其余配置项继续走
	// 配置文件 + 环境变量两条腿。
	var (
		showVersion         bool
		configPath          string
		requeueBillingEvent string
	)
	flag.BoolVar(&showVersion, "version", false, "打印版本号并退出")
	flag.StringVar(&configPath, "config", "", "配置文件路径，默认为环境变量 CONFIG_PATH 或 ./config.yaml")
	flag.StringVar(&requeueBillingEvent, "billing-journal-requeue", "", "修复原因后将指定 billing_event_id 的死信重新入队并退出")
	flag.Parse()

	if showVersion {
		fmt.Printf("airgate-core %s %s/%s\n", version.Version, runtime.GOOS, runtime.GOARCH)
		return
	}

	// 如果 --config 提供了路径，把它写回环境变量，让后续 config.ConfigPath() 看到
	if configPath != "" {
		_ = os.Setenv("CONFIG_PATH", configPath)
	}

	// 默认初始化日志（配置加载前先用默认值）
	sdk.InitLogger("core", "info", "text")
	slog.Info("AirGate Core 启动中...", "version", version.Version, "sdk_version", sdk.SDKVersion)

	// 加载国际化（翻译文件已 //go:embed 进二进制）
	_ = i18n.LoadEmbedded()

	// 检查是否需要安装
	if setup.NeedsSetup() {
		if requeueBillingEvent != "" {
			slog.Error("billing_requeue_requires_config")
			os.Exit(1)
		}
		slog.Info("系统未安装，启动安装向导...")
		startSetupServer()
		// 安装完成后继续往下执行，启动正常服务
		slog.Info("安装完成，启动主服务...")
	}

	// 加载配置
	cfgPath := config.ConfigPath()
	cfg, err := config.Load(cfgPath)
	if err != nil {
		slog.Error("config_load_failed", "path", cfgPath, "error", err)
		os.Exit(1)
	}

	// 用配置值重新初始化日志（应用配置文件中的 level/format）
	sdk.InitLogger("core", cfg.Log.Level, cfg.Log.Format)
	if err := cfg.ValidateProduction(); err != nil {
		slog.Error("config_validate_failed", "path", cfgPath, "error", err)
		os.Exit(1)
	}
	slog.Info("config_loaded", "path", cfgPath, "log_level", cfg.Log.Level, "log_format", cfg.Log.Format)
	if requeueBillingEvent != "" {
		journal, err := billing.OpenJournal(billing.JournalDirectory(cfg.Plugins.Dir, cfg.Server.BillingJournalDir))
		if err == nil {
			err = journal.Requeue(requeueBillingEvent)
		}
		if err != nil {
			slog.Error("billing_requeue_failed", "error", err)
			os.Exit(1)
		}
		slog.Info("billing_event_requeued", "billing_event_id", requeueBillingEvent)
		return
	}

	// Flush after startMainServer's deferred database and Redis cleanup logs.
	defer sdk.FlushLogs()
	startMainServer(cfg)
}

// startSetupServer 启动安装向导服务器，安装完成后自动关闭
func startSetupServer() {
	r := gin.Default()
	if err := r.SetTrustedProxies(nil); err != nil {
		slog.Error("setup_server_trusted_proxy_config_failed", sdk.LogFieldError, err)
		os.Exit(1)
	}

	// 用于通知安装完成
	done := make(chan struct{})
	setup.RegisterRoutesWithCallback(r, func() {
		close(done)
	})

	// 静态文件服务（前端 SPA 来自嵌入资源）
	distFS, err := webfs.FS()
	if err != nil {
		slog.Error("加载嵌入前端失败，安装向导无法启动", "error", err)
		os.Exit(1)
	}
	indexHTML, _ := webfs.IndexHTML()
	assetsFS, err := fs.Sub(distFS, "assets")
	if err != nil {
		slog.Error("嵌入前端缺少 assets 子目录", "error", err)
		os.Exit(1)
	}
	r.StaticFS("/assets", http.FS(assetsFS))
	serveIndexHTML := func(c *gin.Context) {
		webfs.SetIndexHTMLCacheHeaders(c.Writer.Header())
		c.Data(http.StatusOK, "text/html; charset=utf-8", indexHTML)
	}
	r.GET("/", func(c *gin.Context) {
		serveIndexHTML(c)
	})
	r.NoRoute(func(c *gin.Context) {
		serveIndexHTML(c)
	})

	host := config.GetHost()
	port := config.GetPort()
	srv := &http.Server{Addr: fmt.Sprintf("%s:%d", host, port), Handler: r}

	slog.Info("安装向导服务器启动", "host", host, "port", port)
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("安装向导启动失败", "error", err)
			os.Exit(1)
		}
	}()

	// 等待安装完成
	<-done
	slog.Info("安装完成，关闭安装向导服务器...")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

// startMainServer 启动主服务器
func startMainServer(cfg *config.Config) {
	bootStart := time.Now()

	// 初始化数据库连接（Ent Client）
	dsn := cfg.Database.DSN()
	drv, err := sql.Open(dialect.Postgres, dsn)
	if err != nil {
		slog.Error("db_open_failed", "dsn", store.RedactDSN(dsn), sdk.LogFieldError, err)
		os.Exit(1)
	}
	slog.Info("db_connected",
		"driver", "postgres",
		"host", cfg.Database.Host,
		"port", cfg.Database.Port,
		"db", cfg.Database.DBName,
		"dsn", store.RedactDSN(dsn))

	// 配置连接池：不限制时 Go 会无限开连接，高并发下 Postgres "too many clients already"
	maxOpen := cfg.Database.MaxOpenConns
	if maxOpen <= 0 {
		maxOpen = 50
	}
	maxIdle := cfg.Database.MaxIdleConns
	if maxIdle <= 0 {
		maxIdle = 25
	}
	lifeMin := cfg.Database.ConnMaxLifetimeMinutes
	if lifeMin <= 0 {
		lifeMin = 30
	}
	drv.DB().SetMaxOpenConns(maxOpen)
	drv.DB().SetMaxIdleConns(maxIdle)
	drv.DB().SetConnMaxLifetime(time.Duration(lifeMin) * time.Minute)
	slog.Info("db_pool_configured",
		"max_open", maxOpen, "max_idle", maxIdle, "lifetime_min", lifeMin)

	pingCtx, pingCancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := drv.DB().PingContext(pingCtx); err != nil {
		pingCancel()
		slog.Error("db_ping_failed", sdk.LogFieldError, err)
		os.Exit(1)
	}
	pingCancel()

	// 注入 slog 桥接，让 ent 内部 debug/error 日志走结构化通道
	db := ent.NewClient(ent.Driver(drv), store.EntSlogLogger())
	slog.Info("ent_client_initialized",
		"driver", "postgres",
		"max_open_conns", maxOpen,
		"max_idle_conns", maxIdle,
		"lifetime_min", lifeMin)
	defer func() {
		if err := db.Close(); err != nil {
			slog.Warn("db_close_failed", sdk.LogFieldError, err)
		}
	}()

	// 启动时执行非破坏性迁移，补齐缺失表和字段，避免升级后因 schema 落后导致接口报错。
	migrationCtx, migrationCancel := context.WithTimeout(context.Background(), 60*time.Second)
	if err := db.Schema.Create(migrationCtx, migrate.WithDropIndex(false), migrate.WithDropColumn(false), schema.WithHooks(bootstrap.DeferUsageIndexes)); err != nil {
		migrationCancel()
		slog.Error("db_migration_failed", sdk.LogFieldError, err)
		os.Exit(1)
	}
	migrationCancel()

	// 执行版本化系统升级 SQL。
	upgradeCtx, stopUpgrade := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	upgradeErr := bootstrap.RunSystemUpgrades(upgradeCtx, drv)
	upgradeCanceled := upgradeCtx.Err()
	stopUpgrade()
	if upgradeCanceled != nil {
		slog.Info("system_upgrade_canceled")
		return
	}
	if upgradeErr != nil {
		slog.Error("system_upgrade_failed", sdk.LogFieldError, upgradeErr)
		os.Exit(1)
	}

	// 初始化 Redis
	rdb := redis.NewClient(redisconfig.Options(cfg.Redis))
	redisCtx, redisCancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := rdb.Ping(redisCtx).Err(); err != nil {
		redisCancel()
		slog.Error("redis_ping_failed",
			"host", cfg.Redis.Host,
			"port", cfg.Redis.Port,
			sdk.LogFieldError, err)
		os.Exit(1)
	}
	redisCancel()
	slog.Info("redis_connected",
		"host", cfg.Redis.Host,
		"port", cfg.Redis.Port,
		"db", cfg.Redis.DB,
		"tls", cfg.Redis.TLS)
	defer func() {
		if err := rdb.Close(); err != nil {
			slog.Warn("redis_close_failed", sdk.LogFieldError, err)
		}
	}()

	slog.Info("bootstrap_completed", "duration_ms", time.Since(bootStart).Milliseconds())

	// 创建并启动 HTTP 服务器
	srv, err := server.NewServer(cfg, db, rdb, drv.DB())
	if err != nil {
		slog.Error("server_init_failed", sdk.LogFieldError, err)
		os.Exit(1)
	}

	// Keep startup failures synchronous (os.Exit skips defers). Once serving,
	// never wait for redirected stdout on the request path.
	sdk.InitAsyncLogger("core", cfg.Log.Level, cfg.Log.Format)

	// 启动插件系统（非阻塞，失败不影响核心服务）
	srv.StartPlugins(context.Background())

	// 优雅关闭
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		if err := srv.Start(); err != nil {
			slog.Error("服务器退出", "error", err)
		}
	}()

	maintenanceCtx, stopMaintenance := context.WithCancel(context.Background())
	defer stopMaintenance()
	safego.Go("usage-maintenance", func() {
		if err := bootstrap.RunUsageMaintenance(maintenanceCtx, drv.DB()); err != nil && maintenanceCtx.Err() == nil {
			slog.Warn("usage_maintenance_failed", "error", err)
		}
		usageprojection.StartMaintenance(maintenanceCtx, drv.DB())
	})
	<-quit
	stopMaintenance()
	slog.Info("收到关闭信号，开始优雅关闭...")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		slog.Error("服务器关闭失败", "error", err)
	}
	slog.Info("服务器已关闭")
}
