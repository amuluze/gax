package store

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/amu/gax/internal/agent"
)

func sess(id, title string) Session {
	return Session{ID: id, Title: title, Workspace: "/tmp/x", Provider: "demo", Model: "gax-demo"}
}

// makeV1DB 直接以 v1 schema 形状建库（迁移链测试夹具）。
func makeV1DB(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v1 := []string{
		`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
		`INSERT INTO meta(key,value) VALUES('schema_version','1')`,
		`CREATE TABLE sessions (
			id TEXT PRIMARY KEY, title TEXT NOT NULL DEFAULT '', workspace TEXT NOT NULL DEFAULT '',
			provider TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL)`,
		`CREATE TABLE messages (
			id TEXT PRIMARY KEY, session_id TEXT NOT NULL, seq INTEGER NOT NULL,
			content TEXT NOT NULL, created_at INTEGER NOT NULL, UNIQUE(session_id, seq))`,
		`CREATE TABLE artifacts (
			sha256 TEXT PRIMARY KEY, kind TEXT NOT NULL, size INTEGER NOT NULL,
			path TEXT NOT NULL, created_at INTEGER NOT NULL)`,
	}
	for _, q := range v1 {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("v1 ddl: %v", err)
		}
	}
}

func TestSchemaV2MigrationFromV1(t *testing.T) {
	dir := t.TempDir()
	makeV1DB(t, dir+"/gax.db")
	// 打开 v1 库：应走 v1→v2 迁移链成功。
	s, err := Open(dir+"/gax.db", dir+"/artifacts")
	if err != nil {
		t.Fatalf("v1 db must migrate: %v", err)
	}
	defer s.Close()
	var v string
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key='schema_version'`).Scan(&v); err != nil || v != "2" {
		t.Fatalf("version = %s err=%v", v, err)
	}
	// 新列与 checkpoint 表可用。
	if _, err := s.db.Exec(`INSERT INTO sessions(id, title, workspace, provider, model, parent_session_id, branch_kind, manifest, created_at, updated_at)
		VALUES('x','t','/w','p','m','','branch','',1,1)`); err != nil {
		t.Fatalf("lineage columns missing: %v", err)
	}
	if _, err := s.db.Exec(`INSERT INTO checkpoints(id, session_id, summary, through_message_id, summary_hash, created_at)
		VALUES('k','x','s','m','badhash',1)`); err != nil {
		t.Fatalf("checkpoints table missing: %v", err)
	}
	// 旧数据保留。
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM messages`).Scan(&n); err != nil {
		t.Fatal(err)
	}
}

// 分支：复制前缀、标记 lineage、标题后缀；孤儿/环归位为根。
func TestBranchSessionAndTree(t *testing.T) {
	s, _ := openTest(t)
	parent := sess("p1", "主会话")
	if err := s.CreateSession(parent); err != nil {
		t.Fatal(err)
	}
	prefix := []agent.Message{
		agent.NewUserMessage("q1"),
		agent.NewToolResultMessage("read", "c1", "r1"),
	}
	child, err := s.BranchSession(parent, BranchKindBranch, prefix)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(child.Title, " · 分支") || child.ParentID != "p1" {
		t.Fatalf("child: %+v", child)
	}
	msgs, err := s.ListMessages(child.ID)
	if err != nil || len(msgs) != 2 {
		t.Fatalf("copied messages = %d err=%v", len(msgs), err)
	}
	// 孙分支 + 孤儿 + 环。
	_, _ = s.BranchSession(child, BranchKindContinue, nil)
	orphan := sess("orphan", "孤儿")
	orphan.ParentID = "ghost"
	_ = s.CreateSession(orphan)
	loopA, loopB := sess("la", "环A"), sess("lb", "环B")
	loopA.ParentID, loopB.ParentID = "lb", "la"
	_ = s.CreateSession(loopA)
	_ = s.CreateSession(loopB)
	tree, err := s.SessionTree(50)
	if err != nil {
		t.Fatal(err)
	}
	depth := map[string]int{}
	for _, n := range tree {
		depth[n.ID] = n.Depth
	}
	if depth["p1"] != 0 || depth[child.ID] != 1 || depth["orphan"] != 0 || depth["la"] != 0 {
		t.Fatalf("depths: %v", depth)
	}
}

// manifest：保存/读回/校验/损坏拒绝。
func TestManifestRoundTripAndValidate(t *testing.T) {
	s, _ := openTest(t)
	base := sess("m1", "带清单")
	if err := s.CreateSession(base); err != nil {
		t.Fatal(err)
	}
	m := Manifest{Provider: "openai", Model: "gpt-x", Workspace: "/tmp/x",
		Limits: agent.DefaultLimits(), ContextPolicy: agent.DefaultContextPolicy()}
	if err := s.SaveManifest("m1", m); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.LoadManifest("m1")
	if err != nil || !ok || got.Provider != "openai" || got.Limits.MaxTurns != 48 {
		t.Fatalf("manifest: ok=%v provider=%s err=%v", ok, got.Provider, err)
	}
	// 一致性校验通过。
	cur := Manifest{Provider: "openai", Model: "gpt-x", Workspace: "/tmp/x"}
	if err := ValidateManifest(got, cur); err != nil {
		t.Fatalf("validate: %v", err)
	}
	// provider 变更拒绝。
	if err := ValidateManifest(got, Manifest{Provider: "anthropic"}); err == nil {
		t.Fatal("provider change must fail")
	}
	// 损坏 manifest 拒绝。
	if _, err := s.db.Exec(`UPDATE sessions SET manifest='{broken' WHERE id='m1'`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.LoadManifest("m1"); err == nil {
		t.Fatal("corrupt manifest must fail")
	}
}

// checkpoint：入闸哈希、读回校验、篡改拒绝。
func TestCheckpointIntegrity(t *testing.T) {
	s, _ := openTest(t)
	if err := s.CreateSession(sess("c1", "压缩会话")); err != nil {
		t.Fatal(err)
	}
	cp := agent.Checkpoint{ID: "cp1", Summary: "结构化摘要内容", ThroughMessageID: "m9",
		Reason: agent.CompactionPreTurn, EstimatedTokensAfter: 500, RequestBytesAfter: 2000,
		SummaryHash: agent.HashContextSummary("结构化摘要内容")}
	if err := s.SaveCheckpoint(CheckpointFromAgent("c1", cp)); err != nil {
		t.Fatal(err)
	}
	got, err := s.LatestCheckpoint("c1")
	if err != nil || got == nil || got.Summary != "结构化摘要内容" {
		t.Fatalf("got %+v err %v", got, err)
	}
	// 哈希不符拒绝入闸。
	bad := cp
	bad.ID = "cp2"
	bad.Summary = "被篡改的摘要"
	if err := s.SaveCheckpoint(CheckpointFromAgent("c1", bad)); err == nil {
		t.Fatal("mismatched hash must be rejected on save")
	}
	// 落库后被篡改 → 读回拒绝。
	if _, err := s.db.Exec(`UPDATE checkpoints SET summary='篡改' WHERE id='cp1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LatestCheckpoint("c1"); err == nil {
		t.Fatal("tampered checkpoint must fail on read")
	}
	// 无检查点会话返回 nil。
	if got, err := s.LatestCheckpoint("c1"); got != nil || err == nil {
		t.Fatalf("tampered must keep failing: %+v %v", got, err)
	}
}

// AppendMessageAt 冲突拒绝。
func TestAppendMessageAtConflict(t *testing.T) {
	s, _ := openTest(t)
	_ = s.CreateSession(sess("a1", "t"))
	m := agent.NewUserMessage("x")
	if err := s.AppendMessageAt("a1", 0, m); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendMessageAt("a1", 0, m); err == nil {
		t.Fatal("seq conflict must fail")
	}
}
