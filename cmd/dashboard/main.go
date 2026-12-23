package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/azzimoda/raspishika-gx/internal/dashboard"
	"github.com/azzimoda/raspishika-gx/internal/repository"
	"github.com/azzimoda/raspishika-gx/internal/service"
	"github.com/azzimoda/raspishika-gx/pkg/config"
	"github.com/azzimoda/raspishika-gx/pkg/database"
	"github.com/azzimoda/raspishika-gx/pkg/logger"

	"github.com/rs/zerolog/log"
	"github.com/spf13/viper"
)

// shutdownTimeout bounds the whole graceful shutdown of the dashboard server.
const shutdownTimeout = 30 * time.Second

func main() {
	config.Init()
	logger.Init(viper.GetString(config.KeyLogLevel), viper.GetString(config.KeyLogDir))

	adminID := viper.GetInt64(config.KeyAdminID)
	if adminID == 0 || viper.GetString(config.KeyAdminBotToken) == "" {
		log.Fatal().Msg("ADMIN_ID and ADMIN_BOT_TOKEN are required to run the dashboard")
	}

	db, err := database.Open(config.DBConfig())
	if err != nil {
		log.Fatal().Err(err).Msg("Failed to open database")
	}

	container := repository.NewContainer(db, "")
	statsService := service.NewStatsService(container.Log, container.Chat)

	token := viper.GetString(config.KeyDashboardToken)
	if token == "" {
		log.Fatal().Msg("DASHBOARD_TOKEN is required to run the dashboard")
	}

	srv := dashboard.NewServer(statsService, token)

	log.Info().Msg("Starting dashboard...")
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	go func() {
		if err := srv.Run(ctx); err != nil && err != context.Canceled {
			log.Fatal().Err(err).Msg("Dashboard server exited with error")
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error().Err(err).Msg("Dashboard shutdown error")
	}

	sqlDB, err := db.DB()
	if err != nil {
		log.Fatal().Err(err).Msg("Failed to get database handle")
	}
	if err := sqlDB.Close(); err != nil {
		log.Error().Err(err).Msg("Failed to close database")
	}

	fmt.Println("Dashboard stopped")
}
