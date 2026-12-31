// Package siteapp starts one public API with an immutable storage owner.
// Note: .agents/notes/implemented/architecture/2026-12-30-domain-services.md
package siteapp

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/management"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/internal/serviceconfig"
	"github.com/QuantumNous/new-api/internal/update"
	"github.com/QuantumNous/new-api/internal/userdemo"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/oauth"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/router"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"golang.org/x/sync/errgroup"
)

func initialize(owner string) error {
	// No shared .env, Redis or batch writer. These commands use their own env,
	// PostgreSQL and local memory until distributed invalidation is available.
	if !common.SessionCookieSecure || len(common.SessionCookieTrustedURLs) != 1 || os.Getenv("SESSION_SECRET") == "" {
		return errors.New("one trusted HTTPS origin, secure cookies and SESSION_SECRET are required")
	}
	if common.BatchUpdateEnabled || common.TLSInsecureSkipVerify || os.Getenv("REDIS_CONN_STRING") != "" {
		return errors.New("batch updates, insecure TLS and shared Redis are disabled for domain services")
	}
	for _, name := range []string{"PLATFORM_SQL_DSN", "ENTERPRISE_SQL_DSN", "RETAIL_SQL_DSN"} {
		if os.Getenv(name) != "" {
			return errors.New("migration credentials must not be present in service processes")
		}
	}
	if err := mesh.Validate(); err != nil {
		return err
	}
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	common.WalletWriteReceipts = true
	ratio_setting.InitRatioSettings()
	logger.SetupLogger()
	kitutil.SetLogging(common.SysLog, func(message string) { logger.LogError(nil, message) })
	kitutil.SetSystemErrorLogging(common.SysError)
	service.InitHttpClient()
	if err := i18n.Init(); err != nil {
		return err
	}
	return model.InitDomainDB(owner)
}

func load(owner string) error {
	if err := model.InitRiskAudit(); err != nil {
		return err
	}
	if common.PasswordLoginEncryptionEnabled {
		if err := model.InitPasswordEncryption(); err != nil {
			return err
		}
	}
	if owner == domain.Platform {
		if err := authz.Init(model.DB); err != nil {
			return err
		}
		model.CheckSetup()
	} else {
		constant.Setup = true
	}
	model.InitOptionMap()
	if err := loadSiteSettings(owner); err != nil {
		return err
	}
	system_setting.ServerAddress = common.SessionCookieTrustedURLs[0]
	common.OptionMapRWMutex.Lock()
	common.OptionMap["ServerAddress"] = system_setting.ServerAddress
	common.OptionMapRWMutex.Unlock()
	i18n.SetUserLangLoader(model.GetUserLanguage)
	if owner == domain.Retail {
		if err := oauth.LoadCustomProviders(); err != nil {
			return err
		}
		if err := service.FreezeLegacyPermissions(model.DB); err != nil {
			return err
		}
		if err := model.InitializeRetailPricing(); err != nil {
			return err
		}
		if err := model.MigratePendingInvitationRewards(); err != nil {
			return err
		}
		return model.InitializeUserGrowth()
	}
	return nil
}

func Run(owner string, assets router.WebAssets) error {
	return serviceconfig.Launch(owner, func() error { return run(owner, assets) })
}

func run(owner string, assets router.WebAssets) error {
	common.InitEnv()
	gin.SetMode(gin.ReleaseMode)
	if err := initialize(owner); err != nil {
		return err
	}
	defer model.CloseDB()
	if err := load(owner); err != nil {
		return err
	}
	engine := gin.New()
	if err := middleware.ConfigureTrustedProxies(engine); err != nil {
		return err
	}
	middleware.SetUpPublicLogger(engine)
	engine.Use(middleware.PanicRecover(), middleware.RequestId(), middleware.Version(), middleware.I18n())
	rejected, err := middleware.PublicRejections()
	if err != nil {
		return err
	}
	if owner == domain.Platform {
		assets.IndexPage = analytics(assets.IndexPage)
	}
	public := router.DomainRouter(engine, owner, assets)
	mux := http.NewServeMux()
	if owner != domain.Platform {
		public = publication.Hold(public)
		mux.Handle(userdemo.Path, userdemo.Customer(owner, public))
		sub := http.NewServeMux()
		management.Register(sub)
		controller.RegisterServiceConfiguration(mux)
		mux.Handle("/management/", publication.Hold(sub))
		if err := publication.Register(mux); err != nil {
			return err
		}
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = strconv.Itoa(*common.Port)
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(os.Getenv("HOST"), port))
	if err != nil {
		return err
	}
	defer listener.Close()
	handlers := &httpAccountingDrain{handler: public, rejected: rejected}
	srv := &http.Server{Handler: handlers, ConnContext: func(ctx context.Context, conn net.Conn) context.Context {
		return context.WithValue(ctx, httpConnectionContextKey{}, conn)
	}, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	var internal net.Listener
	if owner != domain.Platform {
		internal, err = mesh.Listen()
		if err != nil {
			return err
		}
		defer internal.Close()
	}
	workers, ctx := errgroup.WithContext(ctx)
	workers.Go(func() error { return model.MonitorDomainWriter(ctx) })
	if update.Managed || update.StackHeld() {
		if err := model.PingDB(); err != nil {
			return err
		}
		if err := update.WaitForStack(ctx, owner); err != nil {
			return err
		}
		if err := update.Ready(); err != nil {
			return err
		}
	}
	if owner != domain.Platform {
		perfmetrics.Init()
	}
	if err := serviceconfig.Ready(); err != nil {
		return err
	}
	controller.RegisterScheduledSystemTasks()
	service.StartSystemTaskRunner()
	service.StartAuthArtifactCleanup()
	if owner == domain.Platform {
		workers.Go(func() error { return publication.Run(ctx) })
	} else {
		workers.Go(func() error { return mesh.Serve(ctx, mux, internal) })
		workers.Go(func() error { controller.RecoverSharedRelayReceipts(ctx); return nil })
		if owner == domain.Retail {
			service.StartUserGrowthMaintenance()
			service.StartSubscriptionQuotaResetTask()
		} else {
			workers.Go(func() error { return replay(ctx) })
		}
		stop := model.StartQuotaDataUpdater()
		defer func() {
			flush, done := context.WithTimeout(context.Background(), 5*time.Second)
			defer done()
			if err := stop(flush); err != nil {
				common.SysError(common.LogText("dashboard shutdown incomplete, recent statistics may be missing: %v", err))
			}
		}()
	}
	workers.Go(func() error {
		err := srv.Serve(listener)
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	})
	<-ctx.Done()
	stop, done := context.WithTimeout(context.Background(), time.Duration(common.GetEnvOrDefault("SHUTDOWN_TIMEOUT_SECONDS", 120))*time.Second)
	err = srv.Shutdown(stop)
	done()
	if err != nil {
		_ = srv.Close()
	}
	workerErr := workers.Wait()

	return errors.Join(err, workerErr, shutdownAccounting(accountingShutdown{
		drainHandlers: handlers.Drain, stopTasks: service.StopSystemTaskRunner,
		waitEmails: controller.WaitForAccountEmails, waitRefunds: common.WaitForBillingWorkers,
	}, 30*time.Second, 30*time.Second, 5*time.Second))
}

func replay(ctx context.Context) error {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		if _, err := model.ReplayOrganizationLogs(ctx); err != nil && ctx.Err() == nil {
			common.SysError(common.LogText("error settling billing: %s", err.Error()))
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}
