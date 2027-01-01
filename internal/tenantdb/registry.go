// Package tenantdb owns per-tenant database lifecycle. It is intentionally
// small: it does not own schema migrations or business queries. Callers still
// need to pass the selected DB into services; the registry only guarantees
// safe usernames, one pooled DB per tenant, and a stable master connection.
package tenantdb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite" // pure-Go SQLite driver (no CGO)

	"github.com/huangchengsir/pipewright/internal/store"
)

var (
	ErrInvalidUsername = errors.New("tenantdb: invalid username")
	ErrUnknownDriver   = errors.New("tenantdb: unsupported driver")
)

// SQLite/MySQL/Postgres all accept a compact name. Keep the conservative
// subset so the same identifier can be used as a file name and database name.
var usernamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

type keyType struct{}

// Store is the request-level database selector. Username is empty for the
// master/global database.
type Store struct {
	registry *Registry
	username string
}

func NewStore(registry *Registry, username string) Store {
	return Store{registry: registry, username: username}
}

func (s Store) Username() string { return s.username }

func (s Store) DB(ctx context.Context) (*sql.DB, error) {
	if s.registry == nil {
		return nil, errors.New("tenantdb: registry is not configured")
	}
	return s.registry.DB(ctx, s.username)
}

func WithStore(ctx context.Context, store Store) context.Context {
	return context.WithValue(ctx, keyType{}, store)
}

func FromContext(ctx context.Context) (Store, bool) {
	store, ok := ctx.Value(keyType{}).(Store)
	return store, ok
}

// Select resolves the per-tenant database for ctx and falls back to master
// when ctx carries no tenant store (background jobs, legacy single-
// administrator sessions) or the tenant database cannot be opened. The
// registry caches one *sql.DB per username, so repeated Select calls within
// one request return the same pointer — required by configstate transaction
// binding identity.
func Select(ctx context.Context, master *sql.DB) *sql.DB {
	store, ok := FromContext(ctx)
	if !ok {
		return master
	}
	db, err := store.DB(ctx)
	if err != nil || db == nil {
		return master
	}
	return db
}

// Registry owns the master connection and lazily opened tenant connections.
type Registry struct {
	mu        sync.RWMutex
	driver    string
	master    *sql.DB
	masterDSN string
	dbs       map[string]*sql.DB
}

func New(driver, masterDSN string, master *sql.DB) (*Registry, error) {
	switch driver {
	case "sqlite", "mysql", "postgres":
	default:
		return nil, fmt.Errorf("%w: %s", ErrUnknownDriver, driver)
	}
	if master == nil {
		return nil, errors.New("tenantdb: master db is required")
	}
	return &Registry{driver: driver, masterDSN: masterDSN, master: master, dbs: map[string]*sql.DB{}}, nil
}

func (r *Registry) Master() *sql.DB {
	if r == nil {
		return nil
	}
	return r.master
}

// Usernames lists enabled tenant usernames from the master access_users table.
// Background schedulers (cron) and startup cleanup use it to enumerate the
// per-user databases without probing every tenant DB on each request.
func (r *Registry) Usernames(ctx context.Context) ([]string, error) {
	if r == nil || r.master == nil {
		return nil, errors.New("tenantdb: registry is not configured")
	}
	rows, err := r.master.QueryContext(ctx, `SELECT username FROM access_users WHERE enabled = 1 ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if ValidateUsername(name) == nil {
			out = append(out, name)
		}
	}
	return out, rows.Err()
}

// DB returns a pooled connection for username. An empty username returns the
// master/global connection. The caller must not close the returned DB.
func (r *Registry) DB(ctx context.Context, username string) (*sql.DB, error) {
	if r == nil {
		return nil, errors.New("tenantdb: registry is not configured")
	}
	if strings.TrimSpace(username) == "" {
		return r.master, nil
	}
	if err := ValidateUsername(username); err != nil {
		return nil, err
	}
	r.mu.RLock()
	db, ok := r.dbs[username]
	r.mu.RUnlock()
	if ok {
		return db, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if db, ok = r.dbs[username]; ok {
		return db, nil
	}
	db, err := r.open(ctx, username)
	if err != nil {
		return nil, err
	}
	r.dbs[username] = db
	return db, nil
}

func (r *Registry) open(ctx context.Context, username string) (*sql.DB, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch r.driver {
	case "sqlite":
		if strings.TrimSpace(r.masterDSN) == "" {
			return nil, errors.New("tenantdb: SQLite master path is required")
		}
		path := filepath.Join(filepath.Dir(r.masterDSN), username+".db")
		// foreign_keys stays OFF for tenant databases: user business rows may
		// reference credentials that live in the master database, and SQLite
		// cannot enforce cross-database references.
		db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(wal)&_pragma=foreign_keys(off)")
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(1)
		pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := db.PingContext(pingCtx); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("tenantdb: open sqlite %s: %w", username, err)
		}
		if err := migrateTenantDB(db); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("tenantdb: initialize sqlite %s: %w", username, err)
		}
		return db, nil
	case "mysql":
		name := tenantDatabaseName(username)
		if err := r.ensureMySQLDatabase(ctx, name); err != nil {
			return nil, err
		}
		cfg, err := mysql.ParseDSN(r.masterDSN)
		if err != nil {
			return nil, fmt.Errorf("tenantdb: parse mysql dsn: %w", err)
		}
		cfg.DBName = name
		cfg.ParseTime = true
		// User business rows may reference master-held credentials; MySQL
		// cannot enforce cross-database references either.
		if cfg.Params == nil {
			cfg.Params = map[string]string{}
		}
		cfg.Params["foreign_key_checks"] = "0"
		db, err := sql.Open("mysql", cfg.FormatDSN())
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(10)
		db.SetMaxIdleConns(10)
		db.SetConnMaxLifetime(5 * time.Minute)
		pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err := db.PingContext(pingCtx); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("tenantdb: open mysql %s: %w", name, err)
		}
		if err := migrateTenantDB(db); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("tenantdb: initialize mysql %s: %w", name, err)
		}
		if err := relaxCredentialFKsMySQL(ctx, db); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("tenantdb: relax credential foreign keys %s: %w", name, err)
		}
		return db, nil
	case "postgres":
		name := tenantDatabaseName(username)
		if err := r.ensurePostgresDatabase(ctx, name); err != nil {
			return nil, err
		}
		// Tenant database creation and migrations run here, not per request.
		cfg, err := pgx.ParseConfig(r.masterDSN)
		if err != nil {
			return nil, fmt.Errorf("tenantdb: parse postgres dsn: %w", err)
		}
		cfg.Database = name
		db := stdlib.OpenDB(*cfg)
		db.SetMaxOpenConns(10)
		db.SetMaxIdleConns(10)
		db.SetConnMaxLifetime(5 * time.Minute)
		pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err := db.PingContext(pingCtx); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("tenantdb: open postgres %s: %w", name, err)
		}
		if err := migrateTenantDB(db); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("tenantdb: initialize postgres %s: %w", name, err)
		}
		if err := relaxCredentialFKsPostgres(ctx, db); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("tenantdb: relax credential foreign keys %s: %w", name, err)
		}
		return db, nil
	default:
		return nil, ErrUnknownDriver
	}
}

func tenantDatabaseName(username string) string {
	return "pipewright_" + strings.ToLower(username)
}

// migrateTenantDB applies the embedded schema to a freshly opened tenant
// database. Migrations are idempotent and tracked via schema_migrations, so
// both new and existing tenant databases converge on the current schema.
func migrateTenantDB(db *sql.DB) error {
	st := &store.Store{DB: db, Dialect: store.DialectOf(db)}
	return st.Migrate()
}

// relaxCredentialFKs drops foreign keys that reference the credentials table.
// Credentials stay in the master database (OAuth and global services share
// them), while user business rows live in tenant databases; cross-database
// references cannot be enforced, so tenant databases must not carry those
// constraints.
func relaxCredentialFKsMySQL(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, `SELECT rc.TABLE_NAME, rc.CONSTRAINT_NAME FROM information_schema.REFERENTIAL_CONSTRAINTS rc
WHERE rc.CONSTRAINT_SCHEMA = DATABASE() AND rc.REFERENCED_TABLE_NAME = 'credentials'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type fk struct{ table, name string }
	var fks []fk
	for rows.Next() {
		var f fk
		if err := rows.Scan(&f.table, &f.name); err != nil {
			return err
		}
		fks = append(fks, f)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, f := range fks {
		if _, err := db.ExecContext(ctx, "ALTER TABLE `"+f.table+"` DROP FOREIGN KEY `"+f.name+"`"); err != nil {
			return err
		}
	}
	return nil
}

func relaxCredentialFKsPostgres(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, `SELECT t.relname, c.conname FROM pg_constraint c
JOIN pg_class t ON t.oid = c.conrelid
JOIN pg_class rt ON rt.oid = c.confrelid
WHERE c.contype = 'f' AND rt.relname = 'credentials'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type fk struct{ table, name string }
	var fks []fk
	for rows.Next() {
		var f fk
		if err := rows.Scan(&f.table, &f.name); err != nil {
			return err
		}
		fks = append(fks, f)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, f := range fks {
		if _, err := db.ExecContext(ctx, `ALTER TABLE "`+f.table+`" DROP CONSTRAINT IF EXISTS "`+f.name+`"`); err != nil {
			return err
		}
	}
	return nil
}

// ensureMySQLDatabase creates the tenant database on the master connection.
// The username pattern keeps the identifier safe to quote.
func (r *Registry) ensureMySQLDatabase(ctx context.Context, name string) error {
	_, err := r.master.ExecContext(ctx,
		"CREATE DATABASE IF NOT EXISTS `"+name+"` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci")
	if err != nil {
		return fmt.Errorf("tenantdb: create mysql database %s: %w", name, err)
	}
	return nil
}

// ensurePostgresDatabase creates the tenant database when missing.
// CREATE DATABASE cannot run inside a transaction; a plain Exec on the master
// pool is sufficient. Duplicate-creation races are tolerated.
func (r *Registry) ensurePostgresDatabase(ctx context.Context, name string) error {
	var exists bool
	if err := r.master.QueryRowContext(ctx,
		"SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", name).Scan(&exists); err != nil {
		return fmt.Errorf("tenantdb: check postgres database %s: %w", name, err)
	}
	if exists {
		return nil
	}
	if _, err := r.master.ExecContext(ctx, `CREATE DATABASE "`+name+`"`); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "42P04" { // duplicate_database
			return nil
		}
		return fmt.Errorf("tenantdb: create postgres database %s: %w", name, err)
	}
	return nil
}

func ValidateUsername(username string) error {
	if !usernamePattern.MatchString(username) || strings.Contains(username, "..") {
		return ErrInvalidUsername
	}
	return nil
}

func (r *Registry) Close() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var firstErr error
	for _, db := range r.dbs {
		if err := db.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	r.dbs = map[string]*sql.DB{}
	return firstErr
}
