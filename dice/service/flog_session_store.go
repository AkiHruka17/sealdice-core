package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type persistedFLogSession struct {
	SchemaVersion int          `json:"schemaVersion"`
	Session       *FLogSession `json:"session"`
}

type fLogSessionStore struct {
	sync.RWMutex
	byID      map[string]*FLogSession
	byGroupID map[string]string
	dir       string
}

var fLogSessions = fLogSessionStore{
	byID:      map[string]*FLogSession{},
	byGroupID: map[string]string{},
}

func InitFLogSessionStore(dataDir string) error {
	dataDir = strings.TrimSpace(dataDir)
	if dataDir == "" {
		return errors.New("FLog 数据目录不能为空")
	}
	dir := filepath.Join(dataDir, "flog", "sessions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建 FLog 会话目录失败: %w", err)
	}

	fLogSessions.Lock()
	defer fLogSessions.Unlock()
	if fLogSessions.dir == dir {
		cleanupFLogSessionsLocked(time.Now().UnixMilli())
		return nil
	}

	loaded := make(map[string]*FLogSession)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("读取 FLog 会话目录失败: %w", err)
	}
	var firstLoadErr error
	now := time.Now().UnixMilli()
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		session, loadErr := loadFLogSessionFile(filepath.Join(dir, entry.Name()))
		if loadErr != nil {
			if firstLoadErr == nil {
				firstLoadErr = loadErr
			}
			continue
		}
		if shouldPurgeFLogSession(session, now) {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
			continue
		}
		loaded[session.SessionID] = session
	}

	fLogSessions.dir = dir
	fLogSessions.byID = loaded
	fLogSessions.byGroupID = make(map[string]string)
	for _, session := range loaded {
		if phaseOfFLogSession(session, now) == FLogPhaseCommitted {
			continue
		}
		previousID := fLogSessions.byGroupID[session.GroupID]
		previous := loaded[previousID]
		if previous == nil || previous.UpdatedAt < session.UpdatedAt {
			fLogSessions.byGroupID[session.GroupID] = session.SessionID
		}
	}
	return firstLoadErr
}

func requireFLogStoreReadyLocked() error {
	if fLogSessions.dir == "" {
		return errors.New("FLog 会话存储尚未初始化")
	}
	return nil
}

func persistFLogSessionLocked(session *FLogSession) error {
	if err := requireFLogStoreReadyLocked(); err != nil {
		return err
	}
	payload, err := json.MarshalIndent(persistedFLogSession{SchemaVersion: FLogSessionSchemaVersion, Session: session}, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化 FLog 会话失败: %w", err)
	}
	tmp, err := os.CreateTemp(fLogSessions.dir, ".flog-*.tmp")
	if err != nil {
		return fmt.Errorf("创建 FLog 临时文件失败: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("写入 FLog 临时文件失败: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("同步 FLog 临时文件失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("关闭 FLog 临时文件失败: %w", err)
	}
	target := fLogSessionPathLocked(session.SessionID)
	if err := os.Rename(tmpName, target); err == nil {
		return nil
	}
	// Windows cannot always replace an existing file with os.Rename. The
	// remove-and-rename branch exists only for that platform behavior.
	if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("替换 FLog 会话文件失败: %w", err)
	}
	if err := os.Rename(tmpName, target); err != nil {
		return fmt.Errorf("保存 FLog 会话文件失败: %w", err)
	}
	return nil
}

func loadFLogSessionFile(path string) (*FLogSession, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	const maxSessionFileBytes = MaxFLogSessionRawBytes + (16 << 20)
	if info.Size() > maxSessionFileBytes {
		return nil, fmt.Errorf("%s 超过 FLog session 文件上限", filepath.Base(path))
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var stored persistedFLogSession
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, fmt.Errorf("解析 %s 失败: %w", filepath.Base(path), err)
	}
	if stored.SchemaVersion != FLogSessionSchemaVersion || stored.Session == nil {
		return nil, fmt.Errorf("%s 使用不支持的 FLog session schema", filepath.Base(path))
	}
	session := stored.Session
	if !validFLogSessionID(session.SessionID) || strings.TrimSpace(session.GroupID) == "" || strings.TrimSpace(session.LogName) == "" {
		return nil, fmt.Errorf("%s 缺少必要会话字段或 sessionId 非法", filepath.Base(path))
	}
	if len(session.Items) > MaxFLogSessionMessages || fLogRawBytes(session) > MaxFLogSessionRawBytes {
		return nil, fmt.Errorf("%s 超过 FLog session 内容上限", filepath.Base(path))
	}
	if session.Generation == 0 {
		session.Generation = 1
	}
	sort.Strings(session.AllowedSubmitters)
	return session, nil
}

func validFLogSessionID(sessionID string) bool {
	sessionID = strings.TrimSpace(sessionID)
	if !strings.HasPrefix(sessionID, "FLS-") || len(sessionID) > 80 {
		return false
	}
	if strings.ContainsAny(sessionID, `/\\`) || strings.Contains(sessionID, "..") {
		return false
	}
	return true
}

func cleanupFLogSessionsLocked(now int64) {
	if fLogSessions.dir == "" {
		return
	}
	for id, session := range fLogSessions.byID {
		if !shouldPurgeFLogSession(session, now) {
			continue
		}
		_ = os.Remove(fLogSessionPathLocked(id))
		delete(fLogSessions.byID, id)
		if fLogSessions.byGroupID[session.GroupID] == id {
			delete(fLogSessions.byGroupID, session.GroupID)
		}
	}
}

func shouldPurgeFLogSession(session *FLogSession, now int64) bool {
	if session == nil || now-session.UpdatedAt < int64(FLogSessionRetention/time.Millisecond) {
		return false
	}
	return phaseOfFLogSession(session, now) != FLogPhaseActive
}

func fLogSessionPathLocked(sessionID string) string {
	return filepath.Join(fLogSessions.dir, strings.TrimSpace(sessionID)+".json")
}

func cloneFLogSession(session *FLogSession) *FLogSession {
	if session == nil {
		return nil
	}
	data, err := json.Marshal(session)
	if err != nil {
		panic(err)
	}
	var clone FLogSession
	if err := json.Unmarshal(data, &clone); err != nil {
		panic(err)
	}
	return &clone
}

func cloneFLogRawPayloads(values []FLogRawPayload) []FLogRawPayload {
	return append([]FLogRawPayload(nil), values...)
}

func cloneFLogSources(values []FLogSource) []FLogSource {
	data, _ := json.Marshal(values)
	var clone []FLogSource
	_ = json.Unmarshal(data, &clone)
	return clone
}

func cloneFLogConflicts(values []FLogIdentityConflict) []FLogIdentityConflict {
	data, _ := json.Marshal(values)
	var clone []FLogIdentityConflict
	_ = json.Unmarshal(data, &clone)
	return clone
}

func deleteFLogSessionFileLocked(sessionID string) error {
	if err := os.Remove(fLogSessionPathLocked(sessionID)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("删除 FLog 会话文件失败: %w", err)
	}
	return nil
}
