package siteapp

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/internal/serviceconfig"
	"github.com/QuantumNous/new-api/internal/sharedrelay"
	"github.com/QuantumNous/new-api/internal/update"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

func RunRelay() error {
	return serviceconfig.Launch(domain.Relay, runRelay)
}

func runRelay() error {
	common.InitEnv()
	common.RedisEnabled, common.MemoryCacheEnabled = false, false
	for _, key := range []string{"SQL_DSN", "ORG_SQL_DSN", "LOG_SQL_DSN", "REDIS_CONN_STRING",
		"PLATFORM_SQL_DSN", "RETAIL_SQL_DSN", "ENTERPRISE_SQL_DSN"} {
		if os.Getenv(key) != "" {
			return errors.New("relay does not accept database or cache credentials")
		}
	}
	if common.TLSInsecureSkipVerify || common.DebugEnabled {
		return errors.New("relay requires certificate verification and debug logging off")
	}
	gin.SetMode(gin.ReleaseMode)
	logger.SetupLogger()
	ratio_setting.InitRatioSettings()
	service.InitHttpClient()
	if err := i18n.Init(); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	publication.ValidateRoute = sharedrelay.ValidateRoute
	mux := http.NewServeMux()
	controller.RegisterChannelOperations(mux)
	controller.RegisterServiceConfiguration(mux)
	if err := publication.Register(mux); err != nil {
		return err
	}
	if err := sharedrelay.Register(ctx, mux, os.Getenv("RELAY_STATE_DIR"), publication.Current); err != nil {
		return err
	}
	listener, err := mesh.Listen()
	if err != nil {
		return err
	}
	defer listener.Close()
	if err := update.WaitForStack(ctx, domain.Relay); err != nil {
		return err
	}
	if err := serviceconfig.Ready(); err != nil {
		return err
	}
	go service.RunRelayCodexRefresh(ctx, sharedrelay.ChannelAllowed)
	if update.Managed {
		if err := update.Ready(); err != nil {
			return err
		}
	}
	if err := mesh.Serve(ctx, mux, listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
