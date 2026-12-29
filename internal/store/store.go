package store

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	"github.com/UseTrace-SI/trace-cli/internal/platform"
	_ "modernc.org/sqlite"
)

type DB struct{ *sql.DB }

// OpenReadOnly opens an existing history, including uncheckpointed WAL
// entries, without creating or migrating a database. Don't use immutable=1
// here: the recorder may be writing while a client reads.
func OpenReadOnly(path string) (*DB, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolving database path: %w", err)
	}
	parameters := url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(3000)"}}
	db, err := sql.Open("sqlite", platform.FileURI(absolute, parameters.Encode()))
	if err != nil {
		return nil, fmt.Errorf("opening history for reading: %w", err)
	}
	db.SetMaxOpenConns(8)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("reading history: %w", err)
	}
	return &DB{db}, nil
}

func Open(path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, fmt.Errorf("creating database directory: %w", err)
	}
	// Reserve the writer before a transaction reads, so another process cannot
	// invalidate its WAL snapshot before a later write. Apply connection-local
	// pragmas through the DSN as well, including on replacement connections.
	parameters := url.Values{
		"_txlock": {"immediate"},
		"_pragma": {"busy_timeout(30000)", "foreign_keys(1)", "journal_mode(WAL)"},
	}
	dsn := path + "?" + parameters.Encode()
	if path != "" && path != ":memory:" {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return nil, fmt.Errorf("resolving database path: %w", err)
		}
		dsn = platform.FileURI(absolute, parameters.Encode())
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("opening database: %w", err)
	}
	// WAL allows concurrent readers alongside one writer. Keep a small pool
	// for file-backed databases so read queries (blame, MCP, dashboard, brief)
	// never block behind another reader, while IMMEDIATE transactions serialize
	// writes. In-memory databases are per-connection and must stay single.
	if path == "" || path == ":memory:" {
		db.SetMaxOpenConns(1)
	} else {
		db.SetMaxOpenConns(8)
		db.SetMaxIdleConns(4)
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return &DB{db}, nil
}
