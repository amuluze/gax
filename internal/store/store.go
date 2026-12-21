// Package store 实现 SQLite 会话持久化与内容寻址 Artifact 存储。
// schema v1（gax 起点，见 docs/plans/001-mvp-rewrite.md §5.4）；
// 消息 codec 为带 schemaVersion 的 JSON。
package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/amu/gax/internal/agent"

	_ "modernc.org/sqlite"
)

// SchemaVersion 是当前 schema 代数。
const SchemaVersion = 2

// ErrCorrupt 是存储损坏的统一错误（fail-closed：调用方不得回退空库）。
var ErrCorrupt = errors.New("store: corrupt")

// Store 是 SQLite + Artifact 存储。
type Store struct {
	db  *sql.DB
	dir string // artifacts 根目录
}

// Open 打开（或创建）数据库并执行迁移。
func Open(dbPath, artifactsDir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(artifactsDir, 0o700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("store: open: %w", err)
	}
	s := &Store{db: db, dir: artifactsDir}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close 关闭连接。
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	// 基线 DDL（新库直接建到最新代）。
	base := []string{
		`CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS sessions (
			id TEXT PRIMARY KEY,
			title TEXT NOT NULL DEFAULT '',
			workspace TEXT NOT NULL DEFAULT '',
			provider TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_updated ON sessions(updated_at DESC)`,
		`CREATE TABLE IF NOT EXISTS messages (
			id TEXT PRIMARY KEY,
			session_id TEXT NOT NULL REFERENCES sessions(id),
			seq INTEGER NOT NULL,
			content TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			UNIQUE(session_id, seq)
		)`,
		`CREATE TABLE IF NOT EXISTS artifacts (
			sha256 TEXT PRIMARY KEY,
			kind TEXT NOT NULL,
			size INTEGER NOT NULL,
			path TEXT NOT NULL,
			created_at INTEGER NOT NULL
		)`,
	}
	for _, q := range base {
		if _, err := s.db.Exec(q); err != nil {
			return fmt.Errorf("%w: migrate: %v", ErrCorrupt, err)
		}
	}
	// 读取现有代数，走迁移链（fail-closed：任何一步失败即拒开）。
	var v string
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key='schema_version'`).Scan(&v)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		v = "" // 新库：建齐 v2 增量后落版本
	case err != nil:
		return fmt.Errorf("%w: read version: %v", ErrCorrupt, err)
	}
	switch v {
	case "", "1":
		// v1 → v2：lineage（分支树）+ runtime manifest + 压缩检查点。
		v2 := []string{
			`ALTER TABLE sessions ADD COLUMN parent_session_id TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE sessions ADD COLUMN branch_kind TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE sessions ADD COLUMN manifest TEXT NOT NULL DEFAULT ''`,
			`CREATE TABLE IF NOT EXISTS checkpoints (
				id TEXT PRIMARY KEY,
				session_id TEXT NOT NULL REFERENCES sessions(id),
				summary TEXT NOT NULL,
				through_message_id TEXT NOT NULL,
				excluded_ids TEXT NOT NULL DEFAULT '[]',
				reason TEXT NOT NULL DEFAULT '',
				tokens_after INTEGER NOT NULL DEFAULT 0,
				bytes_after INTEGER NOT NULL DEFAULT 0,
				summary_hash TEXT NOT NULL,
				created_at INTEGER NOT NULL
			)`,
			`CREATE INDEX IF NOT EXISTS idx_checkpoints_session ON checkpoints(session_id, created_at)`,
		}
		for _, q := range v2 {
			if _, err := s.db.Exec(q); err != nil {
				// 重复 ADD COLUMN（v2 库被误标 v1）容忍；其余失败拒绝。
				if !strings.Contains(err.Error(), "duplicate column name") {
					return fmt.Errorf("%w: v2 migrate: %v", ErrCorrupt, err)
				}
			}
		}
	case "2":
		// 当前代。
	default:
		return fmt.Errorf("%w: db schema v%s, binary expects v%d (降级打开被拒绝)",
			ErrCorrupt, v, SchemaVersion)
	}
	if v != fmt.Sprint(SchemaVersion) {
		if _, err := s.db.Exec(`INSERT INTO meta(key,value) VALUES('schema_version',?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
			fmt.Sprint(SchemaVersion)); err != nil {
			return fmt.Errorf("%w: set version: %v", ErrCorrupt, err)
		}
	}
	return nil
}

// Session 是会话元数据（v2 含分支 lineage 与 runtime manifest）。
type Session struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Workspace string `json:"workspace"`
	Provider  string `json:"provider"`
	Model     string `json:"model"`
	// ParentID 为空 = 根会话；BranchKind ∈ ''|branch|retry|continue。
	ParentID   string    `json:"parentId,omitempty"`
	BranchKind string    `json:"branchKind,omitempty"`
	Manifest   string    `json:"manifest,omitempty"` // runtime manifest JSON
	CreatedAt  time.Time `json:"createdAt"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

// CreateSession 建会话。
func (s *Store) CreateSession(sess Session) error {
	if sess.ID == "" {
		return errors.New("store: empty session id")
	}
	now := time.Now()
	if sess.CreatedAt.IsZero() {
		sess.CreatedAt = now
	}
	sess.UpdatedAt = now
	_, err := s.db.Exec(
		`INSERT INTO sessions(id, title, workspace, provider, model, parent_session_id, branch_kind, manifest, created_at, updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?)`,
		sess.ID, sess.Title, sess.Workspace, sess.Provider, sess.Model,
		sess.ParentID, sess.BranchKind, sess.Manifest,
		sess.CreatedAt.Unix(), sess.UpdatedAt.Unix())
	if err != nil {
		return fmt.Errorf("store: create session: %w", err)
	}
	return nil
}

// TouchSession 更新标题与时间戳。
func (s *Store) TouchSession(id, title string) error {
	_, err := s.db.Exec(`UPDATE sessions SET title=COALESCE(NULLIF(?,''), title), updated_at=? WHERE id=?`,
		title, time.Now().Unix(), id)
	return err
}

// ListSessions 按最近更新排序。
func (s *Store) ListSessions(limit int) ([]Session, error) {
	rows, err := s.db.Query(
		`SELECT id, title, workspace, provider, model, parent_session_id, branch_kind, manifest, created_at, updated_at
		 FROM sessions ORDER BY updated_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		var sess Session
		var created, updated int64
		if err := rows.Scan(&sess.ID, &sess.Title, &sess.Workspace, &sess.Provider, &sess.Model,
			&sess.ParentID, &sess.BranchKind, &sess.Manifest, &created, &updated); err != nil {
			return nil, err
		}
		sess.CreatedAt = time.Unix(created, 0)
		sess.UpdatedAt = time.Unix(updated, 0)
		out = append(out, sess)
	}
	return out, rows.Err()
}

// AppendMessage 追加消息（seq 单调）。
func (s *Store) AppendMessage(sessionID string, m agent.Message) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("store: encode message: %w", err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var maxSeq sql.NullInt64
	if err := tx.QueryRow(`SELECT MAX(seq) FROM messages WHERE session_id=?`, sessionID).Scan(&maxSeq); err != nil {
		return err
	}
	seq := maxSeq.Int64 + 1
	if _, err := tx.Exec(
		`INSERT INTO messages(id, session_id, seq, content, created_at) VALUES(?,?,?,?,?)`,
		m.ID, sessionID, seq, string(raw), time.Now().Unix()); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE sessions SET updated_at=? WHERE id=?`, time.Now().Unix(), sessionID); err != nil {
		return err
	}
	return tx.Commit()
}

// ListMessages 按序取出会话全部消息。
func (s *Store) ListMessages(sessionID string) ([]agent.Message, error) {
	rows, err := s.db.Query(`SELECT content FROM messages WHERE session_id=? ORDER BY seq`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []agent.Message
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var m agent.Message
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			return nil, fmt.Errorf("%w: message decode: %v", ErrCorrupt, err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// SaveArtifact 内容寻址写入 Artifact，返回引用。
func (s *Store) SaveArtifact(kind, content string) (*agent.ArtifactRef, error) {
	sum := sha256.Sum256([]byte(content))
	sha := hex.EncodeToString(sum[:])
	path := filepath.Join(s.dir, sha[:2], sha+".bin")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		// 原子写。
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
			return nil, err
		}
		if err := os.Rename(tmp, path); err != nil {
			os.Remove(tmp)
			return nil, err
		}
	}
	if _, err := s.db.Exec(
		`INSERT OR IGNORE INTO artifacts(sha256, kind, size, path, created_at) VALUES(?,?,?,?,?)`,
		sha, kind, len(content), path, time.Now().Unix()); err != nil {
		return nil, err
	}
	return &agent.ArtifactRef{SHA256: sha, Kind: kind, Path: path, Size: int64(len(content))}, nil
}

// ReadArtifact 按 SHA-256 读取并校验内容。
func (s *Store) ReadArtifact(ref *agent.ArtifactRef) (string, error) {
	if ref == nil || ref.SHA256 == "" {
		return "", errors.New("store: empty artifact ref")
	}
	raw, err := os.ReadFile(ref.Path)
	if err != nil {
		return "", fmt.Errorf("store: read artifact: %w", err)
	}
	sum := sha256.Sum256(raw)
	if got := hex.EncodeToString(sum[:]); got != ref.SHA256 {
		return "", fmt.Errorf("%w: artifact sha mismatch", ErrCorrupt)
	}
	return string(raw), nil
}
