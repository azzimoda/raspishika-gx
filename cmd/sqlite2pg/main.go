// Command sqlite2pg copies the bot database from a SQLite file into
// PostgreSQL, preserving ids, and verifies the result table by table.
//
// The target schema must already exist (the migrate service applies the
// PostgreSQL migrations); -migrate applies them first for rehearsals.
// Target connection settings come from the DB_* environment variables, like
// every other binary; the source is selected with -sqlite.
//
// Typical cutover (writers stopped):
//
//	sqlite2pg -sqlite storage/database/data.db
//
// Rehearsal against a scratch database:
//
//	sqlite2pg -sqlite /tmp/prod-copy.db -migrate -truncate
package main

import (
	"flag"
	"fmt"

	"github.com/azzimoda/raspishika-gx/pkg/config"
	"github.com/azzimoda/raspishika-gx/pkg/database"
	"github.com/azzimoda/raspishika-gx/pkg/logger"

	"github.com/rs/zerolog/log"
	"github.com/spf13/viper"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	gormlogger "gorm.io/gorm/logger"
)

func main() {
	sqliteFile := flag.String("sqlite", "", "path to the source SQLite database file (required)")
	batch := flag.Int("batch", 500, "rows per insert batch")
	truncate := flag.Bool("truncate", false, "truncate target tables before copying (rehearsals only)")
	migrateSchema := flag.Bool("migrate", false, "apply PostgreSQL migrations to the target before copying")
	verifyCopy := flag.Bool("verify", true, "compare counts/max ids after copying")
	flag.Parse()

	if *sqliteFile == "" {
		log.Fatal().Msg("-sqlite is required")
	}

	config.Init()
	logger.Init(viper.GetString(config.KeyLogLevel), viper.GetString(config.KeyLogDir))

	src, err := gorm.Open(sqlite.Open("file:"+*sqliteFile+"?mode=ro"), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		log.Fatal().Err(err).Str("file", *sqliteFile).Msg("Failed to open source SQLite database")
	}

	cfg := config.DBConfig()
	cfg.Driver = "postgres"
	cfg.AutoMigrate = *migrateSchema

	dst, err := database.Open(cfg)
	if err != nil {
		log.Fatal().Err(err).Msg("Failed to open target PostgreSQL database")
	}

	log.Info().
		Str("source", *sqliteFile).
		Str("host", cfg.Host).
		Str("port", cfg.Port).
		Str("dbname", cfg.Name).
		Int("batch", *batch).
		Bool("truncate", *truncate).
		Msg("Copying SQLite database to PostgreSQL")

	if err := copyDatabase(src, dst, options{batch: *batch, truncate: *truncate}); err != nil {
		log.Fatal().Err(err).Msg("Failed to copy database")
	}
	log.Info().Msg("Database copied")

	if *verifyCopy {
		if err := verify(src, dst); err != nil {
			log.Fatal().Err(err).Msg("Copy verification failed")
		}
		log.Info().Msg("Copy verified")
	}

	if err := closeDB(dst); err != nil {
		log.Fatal().Err(err).Msg("Failed to close target database")
	}
}

func closeDB(db *gorm.DB) error {
	sqlDB, err := db.DB()
	if err != nil {
		return fmt.Errorf("failed to get database handle: %w", err)
	}
	return sqlDB.Close()
}
