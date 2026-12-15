package database

import (
	"database/sql"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pressly/goose/v3"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Config describes the database connection. Driver "sqlite" (default) uses a
// local file, driver "postgres" connects to a PostgreSQL server and applies
// the goose migrations from the "postgres" subdirectory of MigrationsDir.
//
// AutoMigrate applies pending migrations on open. Several processes sharing one
// SQLite file each ran goose on startup, so bot, adminbot and vkbot could apply
// the same migration concurrently; a busy timeout serialises the writes but not
// the version bookkeeping, and the loser fails on the statements the winner
// already committed. Deployments turn it off and run the migrations once in the
// dedicated migrate service instead.
type Config struct {
	Driver        string
	File          string
	MigrationsDir string
	Host          string
	Port          string
	User          string
	Password      string
	Name          string
	SSLMode       string
	AutoMigrate   bool
}

// migrationsDir returns the configured migrations directory, or "" when
// migrations are disabled.
func (c Config) migrationsDir() string {
	if !c.AutoMigrate {
		return ""
	}
	return c.MigrationsDir
}

func Open(cfg Config) (*gorm.DB, error) {
	switch strings.ToLower(cfg.Driver) {
	case "postgres", "pg", "postgresql":
		return openPostgres(cfg)
	default:
		return openSQLite(cfg)
	}
}

func openPostgres(cfg Config) (*gorm.DB, error) {
	db, err := gorm.Open(postgres.Open(postgresDSN(cfg)), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("failed to get database handle: %w", err)
	}
	// Several processes (bot, adminbot, vkbot) share one server; cap each
	// pool so the sum stays well under the server's max_connections and idle
	// connections do not pile up across restarts.
	sqlDB.SetMaxOpenConns(10)
	sqlDB.SetMaxIdleConns(5)
	sqlDB.SetConnMaxLifetime(30 * time.Minute)
	sqlDB.SetConnMaxIdleTime(5 * time.Minute)
	if err := sqlDB.Ping(); err != nil {
		return nil, fmt.Errorf("failed to ping database: %w", err)
	}

	if dir := cfg.migrationsDir(); dir != "" {
		if err := migrate(sqlDB, dir, "postgres"); err != nil {
			return nil, err
		}
	}

	return db, nil
}

func openSQLite(cfg Config) (*gorm.DB, error) {
	if _, err := os.Stat(cfg.File); err != nil {
		dir := filepath.Dir(cfg.File)
		if err := os.MkdirAll(dir, os.ModePerm); err != nil {
			return nil, fmt.Errorf("failed to create database directory %s: %w", cfg.File, err)
		}
	}

	db, err := gorm.Open(sqlite.Open(sqliteDSN(cfg.File)), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("failed to get database handle: %w", err)
	}
	if err := sqlDB.Ping(); err != nil {
		return nil, fmt.Errorf("failed to ping database: %w", err)
	}

	if dir := cfg.migrationsDir(); dir != "" {
		if err := migrate(sqlDB, dir, "sqlite3"); err != nil {
			return nil, err
		}
	}

	return db, nil
}

func migrate(db *sql.DB, migrationsDir, dialect string) error {
	goose.SetDialect(dialect)
	goose.SetBaseFS(os.DirFS(migrationsDir))
	goose.SetLogger(goose.NopLogger())

	// goose applies the SQL nodes found in the target FSM base. Sqlite
	// migrations live at the root of migrationsDir ("."), postgres ones in the
	// "postgres" subdirectory. Unrelated directories are ignored.
	target := "."
	if dialect == "postgres" {
		target = "postgres"
	}
	if err := goose.Up(db, target); err != nil {
		return fmt.Errorf("failed to apply migrations: %w", err)
	}
	return nil
}

// postgresDSN builds a pgx URL DSN. Building it from parts escapes values
// that a keyword/value DSN would break on (passwords with spaces or slashes),
// and keeps an empty sslmode from producing a dangling "sslmode=" parameter.
func postgresDSN(cfg Config) string {
	host := cfg.Host
	if cfg.Port != "" {
		host = net.JoinHostPort(cfg.Host, cfg.Port)
	}
	sslmode := cfg.SSLMode
	if sslmode == "" {
		sslmode = "disable"
	}
	u := &url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(cfg.User, cfg.Password),
		Host:   host,
		Path:   "/" + cfg.Name,
	}
	q := u.Query()
	q.Set("sslmode", sslmode)
	u.RawQuery = q.Encode()
	return u.String()
}

// sqliteDSN appends connection pragmas to a sqlite file path so a second
// process (e.g. the admin bot) waits for the migration lock instead of failing
// with an immediate SQLITE_BUSY, and both processes read more smoothly under
// WAL. Paths that already carry query parameters are used as-is.
func sqliteDSN(file string) string {
	if strings.Contains(file, "?") {
		return file
	}
	return file + "?_busy_timeout=10000&_journal_mode=WAL"
}
