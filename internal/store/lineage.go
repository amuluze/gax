package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/amu/gax/internal/agent"
)

// 本文件对齐 axiom session/tree.ts（分支树）、runtime manifest、
// 压缩检查点落库与完整性校验。

// 分支类型（axiom branchSessionTitle：分支 / 重试 · 继续沿用前缀复制模型）。
const (
	BranchKindBranch   = "branch"
	BranchKindRetry    = "retry"
	BranchKindContinue = "continue"
)

// BranchTitleSuffix 对齐 axiom branchSessionTitle（分支/重试标题后缀）。
func BranchTitleSuffix(kind string) string {
	switch kind {
	case BranchKindRetry:
		return " · 重试"
	case BranchKindBranch:
		return " · 分支"
	default:
		return ""
	}
}

// BranchSession 从父会话的给定历史前缀创建分支会话：复制消息（seq 重排）、
// 标记 lineage、标题加后缀。前缀不得拆散 ToolCall/ToolResult 组（fail-closed）。
func (s *Store) BranchSession(parent Session, kind string, prefix []agent.Message) (Session, error) {
	if parent.ID == "" {
		return Session{}, errors.New("store: empty parent id")
	}
	child := Session{
		ID:         agent.NewID("sess"),
		Title:      parent.Title + BranchTitleSuffix(kind),
		Workspace:  parent.Workspace,
		Provider:   parent.Provider,
		Model:      parent.Model,
		ParentID:   parent.ID,
		BranchKind: kind,
		Manifest:   parent.Manifest,
	}
	if err := s.CreateSession(child); err != nil {
		return Session{}, err
	}
	for i, m := range prefix {
		// messages.id 全局唯一（PK）——复制必须重发 ID；工具调用/结果的
		// 关联在消息内容内（Call ID），不受影响。
		m.ID = agent.NewID("msg")
		if err := s.AppendMessageAt(child.ID, i, m); err != nil {
			return Session{}, err
		}
	}
	_ = s.TouchSession(child.ID, child.Title)
	return child, nil
}

// AppendMessageAt 以指定 seq 写入（分支复制用）；冲突报错不静默覆盖。
func (s *Store) AppendMessageAt(sessionID string, seq int, m agent.Message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("store: encode message: %w", err)
	}
	res, err := s.db.Exec(
		`INSERT INTO messages(id, session_id, seq, content, created_at) VALUES(?,?,?,?,?)
		 ON CONFLICT(session_id, seq) DO NOTHING`,
		m.ID, sessionID, seq, string(b), time.Now().Unix())
	if err != nil {
		return fmt.Errorf("store: copy message: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: copy conflict at seq %d", ErrCorrupt, seq)
	}
	return nil
}

// SessionNode 是分支树的一行（depth 由树计算；孤儿/环归位为根，
// 对齐 axiom flattenSessionTree 的 validParentById 兜底）。
type SessionNode struct {
	Session
	Depth int
}

// SessionTree 按分支树展开（updated_at 序）。
func (s *Store) SessionTree(limit int) ([]SessionNode, error) {
	sessions, err := s.ListSessions(limit)
	if err != nil {
		return nil, err
	}
	byID := map[string]Session{}
	for _, sess := range sessions {
		byID[sess.ID] = sess
	}
	// 有效性（对齐 axiom flattenSessionTree）：父不存在 / 父=自身 /
	// 沿父链走查回到自身或成环 → 视为根。
	parentOf := map[string]string{}
	for _, sess := range sessions {
		parentOf[sess.ID] = sess.ParentID
	}
	validParent := map[string]string{}
	for _, sess := range sessions {
		p := sess.ParentID
		if p == "" || p == sess.ID {
			validParent[sess.ID] = ""
			continue
		}
		chain := map[string]bool{sess.ID: true}
		cur := p
		broken := false
		for {
			if cur == "" {
				break // 链完整走到根
			}
			if cur == sess.ID || chain[cur] {
				broken = true // 环：归位为根
				break
			}
			if _, ok := byID[cur]; !ok {
				broken = true // 祖先缺失：孤儿 → 根
				break
			}
			chain[cur] = true
			cur = parentOf[cur]
		}
		if broken {
			validParent[sess.ID] = ""
		} else {
			validParent[sess.ID] = p
		}
	}
	depthOf := map[string]int{}
	var depth func(id string) int
	depth = func(id string) int {
		if d, ok := depthOf[id]; ok {
			return d
		}
		p := validParent[id]
		if p == "" {
			depthOf[id] = 0
			return 0
		}
		d := depth(p) + 1
		depthOf[id] = d
		return d
	}
	out := make([]SessionNode, 0, len(sessions))
	for _, sess := range sessions {
		out = append(out, SessionNode{Session: sess, Depth: depth(sess.ID)})
	}
	return out, nil
}

// ---- runtime manifest ----

// Manifest 是会话运行态快照（对齐 axiom runtime manifest 的校验用途）。
type Manifest struct {
	Provider      string              `json:"provider"`
	Model         string              `json:"model"`
	Limits        agent.Limits        `json:"limits"`
	ContextPolicy agent.ContextPolicy `json:"contextPolicy"`
	Workspace     string              `json:"workspace"`
	SavedAt       time.Time           `json:"savedAt"`
}

// SaveManifest 覆写会话 manifest。
func (s *Store) SaveManifest(sessionID string, m Manifest) error {
	b, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("store: encode manifest: %w", err)
	}
	res, err := s.db.Exec(`UPDATE sessions SET manifest=? WHERE id=?`, string(b), sessionID)
	if err != nil {
		return fmt.Errorf("store: save manifest: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: session %s missing", ErrCorrupt, sessionID)
	}
	return nil
}

// LoadManifest 读回 manifest；缺失（未写过）返回零值与 false；损坏拒绝。
func (s *Store) LoadManifest(sessionID string) (Manifest, bool, error) {
	var raw string
	err := s.db.QueryRow(`SELECT manifest FROM sessions WHERE id=?`, sessionID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Manifest{}, false, fmt.Errorf("%w: session %s missing", ErrCorrupt, sessionID)
	}
	if err != nil {
		return Manifest{}, false, err
	}
	if strings.TrimSpace(raw) == "" {
		return Manifest{}, false, nil
	}
	var m Manifest
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return Manifest{}, false, fmt.Errorf("%w: manifest: %v", ErrCorrupt, err)
	}
	return m, true, nil
}

// ValidateManifest 恢复会话时校验运行态一致性（provider/model/workspace）。
func ValidateManifest(m Manifest, cur Manifest) error {
	if m.Provider != cur.Provider {
		return fmt.Errorf("manifest: provider 变更 %s → %s", m.Provider, cur.Provider)
	}
	if m.Model != "" && cur.Model != "" && m.Model != cur.Model {
		return fmt.Errorf("manifest: model 变更 %s → %s", m.Model, cur.Model)
	}
	if m.Workspace != "" && cur.Workspace != "" && m.Workspace != cur.Workspace {
		return fmt.Errorf("manifest: workspace 变更 %s → %s", m.Workspace, cur.Workspace)
	}
	return nil
}

// ---- 压缩检查点 ----

// CheckpointRecord 是落库的压缩检查点。
type CheckpointRecord struct {
	ID               string
	SessionID        string
	Summary          string
	ThroughMessageID string
	ExcludedIDs      []string
	Reason           string
	TokensAfter      int64
	BytesAfter       int64
	SummaryHash      string
	CreatedAt        time.Time
}

// CheckpointFromAgent 把 agent.Checkpoint 转为记录（补 sessionID）。
func CheckpointFromAgent(sessionID string, cp agent.Checkpoint) CheckpointRecord {
	return CheckpointRecord{
		ID: cp.ID, SessionID: sessionID, Summary: cp.Summary,
		ThroughMessageID: cp.ThroughMessageID, ExcludedIDs: cp.ExcludedMessageIDs,
		Reason: string(cp.Reason), TokensAfter: cp.EstimatedTokensAfter,
		BytesAfter: cp.RequestBytesAfter, SummaryHash: cp.SummaryHash, CreatedAt: cp.CreatedAt,
	}
}

// ToAgent 还原 agent.Checkpoint（不校验；校验用 Verify）。
func (r CheckpointRecord) ToAgent() agent.Checkpoint {
	return agent.Checkpoint{
		ID: r.ID, Summary: r.Summary, ThroughMessageID: r.ThroughMessageID,
		ExcludedMessageIDs: r.ExcludedIDs, Reason: agent.CompactionReason(r.Reason),
		EstimatedTokensAfter: r.TokensAfter, RequestBytesAfter: r.BytesAfter,
		SummaryHash: r.SummaryHash, CreatedAt: r.CreatedAt,
	}
}

// SaveCheckpoint 落库检查点；summaryHash 必须与 summary 一致才收（完整性入闸）。
func (s *Store) SaveCheckpoint(r CheckpointRecord) error {
	if agent.HashContextSummary(r.Summary) != r.SummaryHash {
		return fmt.Errorf("%w: checkpoint %s summary hash mismatch", ErrCorrupt, r.ID)
	}
	excl, _ := json.Marshal(r.ExcludedIDs)
	_, err := s.db.Exec(
		`INSERT INTO checkpoints(id, session_id, summary, through_message_id, excluded_ids,
		   reason, tokens_after, bytes_after, summary_hash, created_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?)`,
		r.ID, r.SessionID, r.Summary, r.ThroughMessageID, string(excl),
		r.Reason, r.TokensAfter, r.BytesAfter, r.SummaryHash, r.CreatedAt.Unix())
	if err != nil {
		return fmt.Errorf("store: save checkpoint: %w", err)
	}
	return nil
}

// LatestCheckpoint 读回会话最新检查点并校验哈希（损坏拒绝，fail-closed）。
func (s *Store) LatestCheckpoint(sessionID string) (*CheckpointRecord, error) {
	var r CheckpointRecord
	var excl string
	var created int64
	err := s.db.QueryRow(
		`SELECT id, session_id, summary, through_message_id, excluded_ids, reason,
		        tokens_after, bytes_after, summary_hash, created_at
		 FROM checkpoints WHERE session_id=? ORDER BY created_at DESC, rowid DESC LIMIT 1`, sessionID).
		Scan(&r.ID, &r.SessionID, &r.Summary, &r.ThroughMessageID, &excl, &r.Reason,
			&r.TokensAfter, &r.BytesAfter, &r.SummaryHash, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil // 无检查点：正常路径
	}
	if err != nil {
		return nil, err
	}
	r.CreatedAt = time.Unix(created, 0)
	_ = json.Unmarshal([]byte(excl), &r.ExcludedIDs)
	if agent.HashContextSummary(r.Summary) != r.SummaryHash {
		return nil, fmt.Errorf("%w: checkpoint %s hash mismatch on read", ErrCorrupt, r.ID)
	}
	return &r, nil
}
