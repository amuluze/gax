package auth

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amu/gax/sdk/model"
)

func TestSQLiteStoreEncryptsCredentialsInDataDir(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenSQLiteStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	secret := "sk-sqlite-secret-value-778899"
	if err := store.Set(ctx, "env:MINIMAX_API_KEY", secret); err != nil {
		t.Fatalf("Set: %v", err)
	}
	got, err := store.Get(ctx, "env:MINIMAX_API_KEY")
	if err != nil || got != secret {
		t.Fatalf("Get = %q, %v", got, err)
	}
	if _, err := store.Get(ctx, "env:MISSING"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing Get err = %v", err)
	}

	dbPath := filepath.Join(dir, CredentialDBFilename)
	keyPath := filepath.Join(dir, CredentialKeyFilename)
	for _, p := range []string{dbPath, keyPath} {
		st, err := os.Stat(p)
		if err != nil {
			t.Fatalf("stat %s: %v", p, err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %o, want 600", p, st.Mode().Perm())
		}
	}
	raw, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw, []byte("SQLite format 3\x00")) {
		t.Fatalf("database is not SQLite: %q", raw[:min(20, len(raw))])
	}
	if bytes.Contains(raw, []byte(secret)) || strings.Contains(string(raw), secret) {
		t.Fatal("plaintext API key found in SQLite database")
	}
	tableCheck, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	var nonce, ciphertext []byte
	if err := tableCheck.QueryRowContext(ctx, `SELECT nonce, ciphertext FROM credentials WHERE label = ?`, "env:MINIMAX_API_KEY").Scan(&nonce, &ciphertext); err != nil {
		t.Fatalf("read stored row: %v", err)
	}
	if len(nonce) == 0 || len(ciphertext) == 0 || bytes.Contains(ciphertext, []byte(secret)) {
		t.Fatalf("stored row is not encrypted: nonce=%d ciphertext=%d", len(nonce), len(ciphertext))
	}
	// Additional authenticated data binds ciphertext to its label: moving the
	// ciphertext to another credential label must fail decryption.
	if _, err := tableCheck.ExecContext(ctx, `INSERT INTO credentials(label, nonce, ciphertext, updated_at) VALUES(?,?,?,0)`, "env:COPIED_KEY", nonce, ciphertext); err != nil {
		t.Fatalf("insert copied row: %v", err)
	}
	_ = tableCheck.Close()
	if _, err := store.Get(ctx, "env:COPIED_KEY"); !errors.Is(err, ErrStoreUnavailable) {
		t.Fatalf("label-bound ciphertext decrypt err = %v", err)
	}

	// Upsert with fresh nonce.
	next := "sk-sqlite-secret-value-updated"
	if err := store.Set(ctx, "env:MINIMAX_API_KEY", next); err != nil {
		t.Fatal(err)
	}
	// Reopen from disk in a new resolver/store (restart persistence).
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store2, err := OpenSQLiteStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store2.Close()
	resolver := New(Options{Store: store2})
	t.Setenv("MINIMAX_API_KEY", "env-must-not-be-read")
	cred, err := resolver.Resolve(ctx, model.TargetDescriptor{CredentialSource: "env:MINIMAX_API_KEY"})
	if err != nil || cred.Value != next || cred.Source != "env:MINIMAX_API_KEY" || cred.Kind != "api-key" {
		t.Fatalf("resolved after reopen = %+v, %v", cred, err)
	}
	if got2, err := store2.Get(ctx, "env:MINIMAX_API_KEY"); err != nil || got2 != next {
		t.Fatalf("Get after reopen = %q, %v", got2, err)
	}
	// Close is idempotent and future access fails cleanly.
	if err := store2.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store2.Get(ctx, "env:MINIMAX_API_KEY"); !errors.Is(err, ErrStoreUnavailable) {
		t.Fatalf("Get after close err = %v", err)
	}
}

func TestSQLiteStoreKeyFileValidation(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, CredentialKeyFilename), []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSQLiteStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.Get(t.Context(), "env:KEY"); !errors.Is(err, ErrStoreUnavailable) {
		t.Fatalf("bad master key err = %v", err)
	}
}
