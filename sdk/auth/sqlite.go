package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const (
	// CredentialDBFilename is the encrypted SQLite database stored in the gax
	// data directory.
	CredentialDBFilename = "gax.db"
	// CredentialKeyFilename stores the 32-byte AES-256 master key next to the
	// database with owner-only permissions.
	CredentialKeyFilename = "gax.db.key"
	credentialKeyBytes    = 32
)

// SQLiteStore is an encrypted credential Store backed by a SQLite database in
// the gax data directory (<DataDir>/gax.db). Each credential value is sealed
// with AES-256-GCM using a random nonce and the credential label as additional
// authenticated data; the master key lives in <DataDir>/gax.db.key (0600).
// Opening is lazy so callers that never touch credentials create no files.
type SQLiteStore struct {
	mu     sync.Mutex
	dir    string
	db     *sql.DB
	key    []byte
	closed bool
}

var _ Store = (*SQLiteStore)(nil)

// OpenSQLiteStore prepares a lazy encrypted credential store rooted at
// dataDir. The directory is created with owner-only permissions if needed.
func OpenSQLiteStore(dataDir string) (*SQLiteStore, error) {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		return nil, fmt.Errorf("%w: empty data directory", ErrStoreUnavailable)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return &SQLiteStore{dir: abs}, nil
}

// Dir reports the data directory containing the credential database.
func (s *SQLiteStore) Dir() string { return s.dir }

// Close releases the database handle and zeroes the in-memory master key.
func (s *SQLiteStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.db != nil {
		err := s.db.Close()
		s.db = nil
		for i := range s.key {
			s.key[i] = 0
		}
		s.key = nil
		return err
	}
	for i := range s.key {
		s.key[i] = 0
	}
	s.key = nil
	return nil
}

func (s *SQLiteStore) ensureLocked(ctx context.Context) error {
	if s.closed {
		return ErrStoreUnavailable
	}
	if s.db != nil {
		return nil
	}
	key, err := loadOrCreateCredentialKey(filepath.Join(s.dir, CredentialKeyFilename))
	if err != nil {
		return err
	}
	dbPath := filepath.Join(s.dir, CredentialDBFilename)
	if err := touchOwnerFile(dbPath); err != nil {
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `PRAGMA busy_timeout = 5000`); err != nil {
		_ = db.Close()
		return fmt.Errorf("%w: initialize credential database: %v", ErrStoreUnavailable, err)
	}
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS credentials (
		label TEXT PRIMARY KEY,
		nonce BLOB NOT NULL,
		ciphertext BLOB NOT NULL,
		updated_at INTEGER NOT NULL
	)`); err != nil {
		_ = db.Close()
		return fmt.Errorf("%w: initialize credential database: %v", ErrStoreUnavailable, err)
	}
	if err := os.Chmod(dbPath, 0o600); err != nil {
		_ = db.Close()
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	s.db = db
	s.key = key
	return nil
}

// Get implements Store. It returns ErrNotFound when no credential row exists;
// decryption or database failures return ErrStoreUnavailable without exposing
// stored ciphertext or plaintext.
func (s *SQLiteStore) Get(ctx context.Context, label string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(label) == "" {
		return "", ErrNotFound
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureLocked(ctx); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", err
	}
	var nonce, ciphertext []byte
	err := s.db.QueryRowContext(ctx, `SELECT nonce, ciphertext FROM credentials WHERE label = ?`, label).Scan(&nonce, &ciphertext)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", ErrStoreUnavailable
	}
	block, err := aes.NewCipher(s.key)
	if err != nil {
		return "", ErrStoreUnavailable
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil || len(nonce) != gcm.NonceSize() {
		return "", ErrStoreUnavailable
	}
	plain, err := gcm.Open(nil, nonce, ciphertext, []byte(label))
	if err != nil {
		return "", ErrStoreUnavailable
	}
	return string(plain), nil
}

// Set implements Store. It encrypts value with a fresh random nonce and
// upserts the credential row by label.
func (s *SQLiteStore) Set(ctx context.Context, label, value string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(label) == "" {
		return ErrStoreUnavailable
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureLocked(ctx); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	block, err := aes.NewCipher(s.key)
	if err != nil {
		return ErrStoreUnavailable
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return ErrStoreUnavailable
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return ErrStoreUnavailable
	}
	ciphertext := gcm.Seal(nil, nonce, []byte(value), []byte(label))
	_, err = s.db.ExecContext(ctx, `INSERT INTO credentials(label, nonce, ciphertext, updated_at)
		VALUES(?, ?, ?, ?)
		ON CONFLICT(label) DO UPDATE SET
			nonce = excluded.nonce,
			ciphertext = excluded.ciphertext,
			updated_at = excluded.updated_at`,
		label, nonce, ciphertext, time.Now().Unix())
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrStoreUnavailable
	}
	return nil
}

func touchOwnerFile(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func loadOrCreateCredentialKey(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		if len(data) != credentialKeyBytes {
			return nil, fmt.Errorf("%w: invalid credential key length", ErrStoreUnavailable)
		}
		if err := os.Chmod(path, 0o600); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		return data, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	key := make([]byte, credentialKeyBytes)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return loadOrCreateCredentialKey(path)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if _, err := f.Write(key); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return key, nil
}
