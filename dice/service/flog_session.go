package service

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"

	engine2 "sealdice-core/utils/dboperator/engine"
)

const (
	FLogPhaseActive    = "active"
	FLogPhaseReview    = "review"
	FLogPhaseCommitted = "committed"

	FLogSessionSchemaVersion = 1
	FLogSessionRetention     = 24 * time.Hour
	MaxFLogSessionMessages   = 20000
	MaxFLogSessionRawBytes   = 64 << 20
)

var (
	ErrFLogSessionNotFound = errors.New("FLog 会话不存在")
	ErrFLogSessionClosed   = errors.New("FLog 会话已经提交")
	ErrFLogIngestExpired   = errors.New("FLog 接收窗口已过期")
	ErrFLogStaleGeneration = errors.New("FLog 会话已被重置，请重新发送该合并转发")
)

type FLogRawPayload struct {
	Kind string `json:"kind" jsbind:"kind"`
	Ref  string `json:"ref" jsbind:"ref"`
	Body string `json:"body" jsbind:"body"`
}

type FLogForwardError struct {
	SourceIndex int    `json:"sourceIndex" jsbind:"sourceIndex"`
	NestedPath  string `json:"nestedPath" jsbind:"nestedPath"`
	ForwardID   string `json:"forwardId" jsbind:"forwardId"`
	Stage       string `json:"stage" jsbind:"stage"`
	Error       string `json:"error" jsbind:"error"`
}

type FLogSourceInput struct {
	OuterRef    HistoricalMessageRef      `json:"outerRef" jsbind:"outerRef"`
	Submitter   string                    `json:"submitter" jsbind:"submitter"`
	Complete    bool                      `json:"complete" jsbind:"complete"`
	RawPayloads []FLogRawPayload          `json:"rawPayloads" jsbind:"rawPayloads"`
	Items       []HistoricalLogImportItem `json:"items" jsbind:"items"`
	Errors      []FLogForwardError        `json:"errors" jsbind:"errors"`
}

type FLogSource struct {
	Index       int                  `json:"index" jsbind:"index"`
	OuterRef    HistoricalMessageRef `json:"outerRef" jsbind:"outerRef"`
	Submitter   string               `json:"submitter" jsbind:"submitter"`
	Complete    bool                 `json:"complete" jsbind:"complete"`
	RawPayloads []FLogRawPayload     `json:"rawPayloads,omitempty" jsbind:"rawPayloads"`
	ItemCount   int                  `json:"itemCount" jsbind:"itemCount"`
	Errors      []FLogForwardError   `json:"errors" jsbind:"errors"`
	CreatedAt   int64                `json:"createdAt" jsbind:"createdAt"`
}

type FLogStagedItem struct {
	Index              int                     `json:"index" jsbind:"index"`
	Item               HistoricalLogImportItem `json:"item" jsbind:"item"`
	OriginalNickname   string                  `json:"originalNickname" jsbind:"originalNickname"`
	ResolvedNickname   string                  `json:"resolvedNickname" jsbind:"resolvedNickname"`
	IdentityKey        string                  `json:"identityKey" jsbind:"identityKey"`
	IdentityStatus     string                  `json:"identityStatus" jsbind:"identityStatus"`
	IdentitySource     string                  `json:"identitySource" jsbind:"identitySource"`
	ExactDuplicate     bool                    `json:"exactDuplicate" jsbind:"exactDuplicate"`
	SuspectedDuplicate bool                    `json:"suspectedDuplicate" jsbind:"suspectedDuplicate"`
	Excluded           bool                    `json:"excluded" jsbind:"excluded"`
}

type FLogIdentityConflict struct {
	ConflictID       string   `json:"conflictId" jsbind:"conflictId"`
	ItemIndexes      []int    `json:"itemIndexes" jsbind:"itemIndexes"`
	IdentityKey      string   `json:"identityKey" jsbind:"identityKey"`
	UniformID        string   `json:"uniformId" jsbind:"uniformId"`
	IMUserID         string   `json:"imUserId" jsbind:"imUserId"`
	CurrentNickname  string   `json:"currentNickname" jsbind:"currentNickname"`
	Candidates       []string `json:"candidates" jsbind:"candidates"`
	PreviousNickname string   `json:"previousNickname" jsbind:"previousNickname"`
	PreviousTime     int64    `json:"previousTime" jsbind:"previousTime"`
	NextNickname     string   `json:"nextNickname" jsbind:"nextNickname"`
	NextTime         int64    `json:"nextTime" jsbind:"nextTime"`
	FromTime         int64    `json:"fromTime" jsbind:"fromTime"`
	ToTime           int64    `json:"toTime" jsbind:"toTime"`
	Resolved         bool     `json:"resolved" jsbind:"resolved"`
	ResolutionAction string   `json:"resolutionAction" jsbind:"resolutionAction"`
	ResolutionName   string   `json:"resolutionName" jsbind:"resolutionName"`
}

type FLogSessionSummary struct {
	Sources                 int   `json:"sources" jsbind:"sources"`
	Messages                int   `json:"messages" jsbind:"messages"`
	ExpectedInsert          int   `json:"expectedInsert" jsbind:"expectedInsert"`
	ExactDuplicates         int   `json:"exactDuplicates" jsbind:"exactDuplicates"`
	SuspectedDuplicates     int   `json:"suspectedDuplicates" jsbind:"suspectedDuplicates"`
	IdentityConflicts       int   `json:"identityConflicts" jsbind:"identityConflicts"`
	UnresolvedConflicts     int   `json:"unresolvedConflicts" jsbind:"unresolvedConflicts"`
	ManualResolvedConflicts int   `json:"manualResolvedConflicts" jsbind:"manualResolvedConflicts"`
	AutoResolvedConflicts   int   `json:"autoResolvedConflicts" jsbind:"autoResolvedConflicts"`
	RAComplete              int   `json:"raComplete" jsbind:"raComplete"`
	RATextOnly              int   `json:"raTextOnly" jsbind:"raTextOnly"`
	ForwardErrors           int   `json:"forwardErrors" jsbind:"forwardErrors"`
	IncompleteSources       int   `json:"incompleteSources" jsbind:"incompleteSources"`
	FirstTime               int64 `json:"firstTime" jsbind:"firstTime"`
	LastTime                int64 `json:"lastTime" jsbind:"lastTime"`
}

// FLogSession stores only facts that must survive a restart. Phase and Summary
// are derived when a session is returned to callers.
type FLogSession struct {
	SessionID         string                 `json:"sessionId"`
	GroupID           string                 `json:"groupId"`
	LogID             uint64                 `json:"logId"`
	LogName           string                 `json:"logName"`
	OwnerUniformID    string                 `json:"ownerUniformId"`
	AllowedSubmitters []string               `json:"allowedSubmitters"`
	CreatedAt         int64                  `json:"createdAt"`
	UpdatedAt         int64                  `json:"updatedAt"`
	IngestExpiresAt   int64                  `json:"ingestExpiresAt"`
	CommittedAt       int64                  `json:"committedAt,omitempty"`
	LastBatchID       string                 `json:"lastBatchId,omitempty"`
	Generation        uint64                 `json:"generation"`
	Version           int64                  `json:"version"`
	Sources           []FLogSource           `json:"sources"`
	Items             []FLogStagedItem       `json:"items"`
	Conflicts         []FLogIdentityConflict `json:"conflicts"`
}

type FLogSessionView struct {
	SessionID         string             `json:"sessionId" jsbind:"sessionId"`
	GroupID           string             `json:"groupId" jsbind:"groupId"`
	LogID             uint64             `json:"logId" jsbind:"logId"`
	LogName           string             `json:"logName" jsbind:"logName"`
	OwnerUniformID    string             `json:"ownerUniformId" jsbind:"ownerUniformId"`
	AllowedSubmitters []string           `json:"allowedSubmitters" jsbind:"allowedSubmitters"`
	CreatedAt         int64              `json:"createdAt" jsbind:"createdAt"`
	UpdatedAt         int64              `json:"updatedAt" jsbind:"updatedAt"`
	IngestExpiresAt   int64              `json:"ingestExpiresAt" jsbind:"ingestExpiresAt"`
	CommittedAt       int64              `json:"committedAt" jsbind:"committedAt"`
	LastBatchID       string             `json:"lastBatchId" jsbind:"lastBatchId"`
	Generation        uint64             `json:"generation" jsbind:"generation"`
	Version           int64              `json:"version" jsbind:"version"`
	Phase             string             `json:"phase" jsbind:"phase"`
	Summary           FLogSessionSummary `json:"summary" jsbind:"summary"`
}

type FLogSessionCreateOptions struct {
	GroupID        string
	LogName        string
	CreateNew      bool
	OwnerUniformID string
	WindowMinutes  int64
}

type FLogConflictResolution struct {
	ConflictID string `json:"conflictId" jsbind:"conflictId"`
	Action     string `json:"action" jsbind:"action"`
	Nickname   string `json:"nickname" jsbind:"nickname"`
	Scope      string `json:"scope" jsbind:"scope"`
	Version    int64  `json:"version" jsbind:"version"`
}

func CreateFLogSession(operator engine2.DatabaseOperator, options FLogSessionCreateOptions) (*FLogSessionView, error) {
	options.GroupID = strings.TrimSpace(options.GroupID)
	options.LogName = strings.TrimSpace(options.LogName)
	options.OwnerUniformID = NormalizeFLogUniformID(options.OwnerUniformID)
	if options.GroupID == "" || options.LogName == "" || options.OwnerUniformID == "" {
		return nil, errors.New("群ID、日志名和开启者不能为空")
	}
	if options.WindowMinutes < 1 || options.WindowMinutes > 1440 {
		return nil, errors.New("补录窗口必须在 1-1440 分钟之间")
	}

	exists, logID, err := LogNameExists(operator, options.GroupID, options.LogName)
	if err != nil {
		return nil, err
	}
	if options.CreateNew {
		if exists {
			return nil, fmt.Errorf("日志 %s 已存在，请使用 .flog on %s", options.LogName, options.LogName)
		}
		logID, err = LogGetOrCreate(operator, options.GroupID, options.LogName)
		if err != nil {
			return nil, err
		}
	} else if !exists {
		return nil, fmt.Errorf("日志 %s 不存在", options.LogName)
	}

	now := time.Now().UnixMilli()
	session := &FLogSession{
		SessionID:         newFLogSessionID(),
		GroupID:           options.GroupID,
		LogID:             logID,
		LogName:           options.LogName,
		OwnerUniformID:    options.OwnerUniformID,
		AllowedSubmitters: []string{options.OwnerUniformID},
		CreatedAt:         now,
		UpdatedAt:         now,
		IngestExpiresAt:   now + options.WindowMinutes*int64(time.Minute/time.Millisecond),
		Generation:        1,
		Version:           1,
		Sources:           []FLogSource{},
		Items:             []FLogStagedItem{},
		Conflicts:         []FLogIdentityConflict{},
	}

	fLogSessions.Lock()
	defer fLogSessions.Unlock()
	if err := requireFLogStoreReadyLocked(); err != nil {
		return nil, err
	}
	cleanupFLogSessionsLocked(now)
	if previousID := fLogSessions.byGroupID[options.GroupID]; previousID != "" {
		return nil, fmt.Errorf("当前群已有未提交的 FLog 会话：%s", previousID)
	}
	if err := persistFLogSessionLocked(session); err != nil {
		return nil, err
	}
	fLogSessions.byID[session.SessionID] = session
	fLogSessions.byGroupID[session.GroupID] = session.SessionID
	return buildFLogSessionView(session, now), nil
}

func GetFLogSession(sessionID string) (*FLogSessionView, error) {
	fLogSessions.Lock()
	defer fLogSessions.Unlock()
	cleanupFLogSessionsLocked(time.Now().UnixMilli())
	session := fLogSessions.byID[strings.TrimSpace(sessionID)]
	if session == nil {
		return nil, ErrFLogSessionNotFound
	}
	return buildFLogSessionView(session, time.Now().UnixMilli()), nil
}

func GetOpenFLogSessionByGroup(groupID string) (*FLogSessionView, error) {
	fLogSessions.Lock()
	defer fLogSessions.Unlock()
	now := time.Now().UnixMilli()
	cleanupFLogSessionsLocked(now)
	session := fLogSessions.byID[fLogSessions.byGroupID[strings.TrimSpace(groupID)]]
	if session == nil || phaseOfFLogSession(session, now) == FLogPhaseCommitted {
		return nil, ErrFLogSessionNotFound
	}
	return buildFLogSessionView(session, now), nil
}

func HasOpenFLogSession(groupID string) bool {
	fLogSessions.Lock()
	defer fLogSessions.Unlock()
	cleanupFLogSessionsLocked(time.Now().UnixMilli())
	session := fLogSessions.byID[fLogSessions.byGroupID[strings.TrimSpace(groupID)]]
	return session != nil && session.CommittedAt == 0
}

func ListFLogSessions() []*FLogSessionView {
	fLogSessions.Lock()
	defer fLogSessions.Unlock()
	now := time.Now().UnixMilli()
	cleanupFLogSessionsLocked(now)
	result := make([]*FLogSessionView, 0, len(fLogSessions.byID))
	for _, session := range fLogSessions.byID {
		result = append(result, buildFLogSessionView(session, now))
	}
	sort.Slice(result, func(i, j int) bool { return result[i].UpdatedAt > result[j].UpdatedAt })
	return result
}

func FLogCanSubmit(sessionID, submitter string) bool {
	fLogSessions.Lock()
	defer fLogSessions.Unlock()
	cleanupFLogSessionsLocked(time.Now().UnixMilli())
	session := fLogSessions.byID[strings.TrimSpace(sessionID)]
	if session == nil || session.CommittedAt != 0 {
		return false
	}
	submitter = NormalizeFLogUniformID(submitter)
	return containsFLogSubmitter(session.AllowedSubmitters, submitter)
}

func AddFLogSubmitter(sessionID, operatorID string, privilege int, qq string) (*FLogSessionView, error) {
	qq = strings.TrimSpace(qq)
	if qq == "" {
		return nil, errors.New("QQ号不能为空")
	}
	return mutateFLogSession(sessionID, func(session *FLogSession) error {
		if err := requireFLogManager(session, operatorID, privilege); err != nil {
			return err
		}
		if session.CommittedAt != 0 {
			return ErrFLogSessionClosed
		}
		id := NormalizeFLogUniformID(qq)
		if id == "" {
			return errors.New("QQ号格式不正确")
		}
		if !containsFLogSubmitter(session.AllowedSubmitters, id) {
			session.AllowedSubmitters = append(session.AllowedSubmitters, id)
			sort.Strings(session.AllowedSubmitters)
		}
		return nil
	})
}

func StageFLogSource(operator engine2.DatabaseOperator, sessionID string, generation uint64, input FLogSourceInput) (*FLogSessionView, error) {
	return mutateFLogSession(sessionID, func(session *FLogSession) error {
		now := time.Now().UnixMilli()
		if phaseOfFLogSession(session, now) != FLogPhaseActive {
			return ErrFLogIngestExpired
		}
		if generation != session.Generation {
			return ErrFLogStaleGeneration
		}
		input.Submitter = NormalizeFLogUniformID(input.Submitter)
		if !containsFLogSubmitter(session.AllowedSubmitters, input.Submitter) {
			return errors.New("提交者不在当前 FLog 会话允许列表中")
		}
		input.OuterRef.Platform = strings.TrimSpace(input.OuterRef.Platform)
		input.OuterRef.ID = strings.TrimSpace(input.OuterRef.ID)
		if input.OuterRef.Platform == "" || input.OuterRef.ID == "" {
			return errors.New("合并转发外层 MessageRef 不完整")
		}
		for _, source := range session.Sources {
			if source.OuterRef.Platform == input.OuterRef.Platform && source.OuterRef.ID == input.OuterRef.ID {
				return errors.New("该合并转发已经解析过")
			}
		}
		if len(session.Items)+len(input.Items) > MaxFLogSessionMessages {
			return fmt.Errorf("当前会话最多暂存 %d 条消息", MaxFLogSessionMessages)
		}
		if fLogRawBytes(session)+rawPayloadBytes(input.RawPayloads) > MaxFLogSessionRawBytes {
			return fmt.Errorf("当前会话 RAW 数据超过 %d MiB 上限", MaxFLogSessionRawBytes>>20)
		}

		sourceIndex := len(session.Sources) + 1
		for i := range input.Errors {
			input.Errors[i].SourceIndex = sourceIndex
		}
		for i := range input.Items {
			input.Items[i].SourceIndex = sourceIndex
			input.Items[i].Nickname = strings.TrimSpace(input.Items[i].Nickname)
			input.Items[i].IMUserID = strings.TrimSpace(input.Items[i].IMUserID)
			input.Items[i].UniformID = NormalizeFLogUniformID(input.Items[i].UniformID)
		}
		session.Sources = append(session.Sources, FLogSource{
			Index: sourceIndex, OuterRef: input.OuterRef, Submitter: input.Submitter,
			Complete: input.Complete, RawPayloads: cloneFLogRawPayloads(input.RawPayloads),
			ItemCount: len(input.Items), Errors: append([]FLogForwardError(nil), input.Errors...), CreatedAt: now,
		})
		for _, item := range input.Items {
			nickname := NormalizeFLogRoleName(item.Nickname)
			session.Items = append(session.Items, FLogStagedItem{
				Index: len(session.Items), Item: item, OriginalNickname: item.Nickname,
				ResolvedNickname: nickname, IdentityKey: fLogIdentityKey(item), IdentityStatus: "unchanged",
			})
		}
		return rebuildFLogAnalysis(operator, session)
	})
}

func ResetFLogIngestWindow(sessionID, operatorID string, privilege int, minutes int64) (*FLogSessionView, error) {
	if minutes < 1 || minutes > 1440 {
		return nil, errors.New("补录窗口必须在 1-1440 分钟之间")
	}
	return mutateFLogSession(sessionID, func(session *FLogSession) error {
		if err := requireFLogManager(session, operatorID, privilege); err != nil {
			return err
		}
		if session.CommittedAt != 0 {
			return ErrFLogSessionClosed
		}
		session.IngestExpiresAt = time.Now().UnixMilli() + minutes*int64(time.Minute/time.Millisecond)
		return nil
	})
}

func ResetFLogStaging(sessionID, operatorID string, privilege int) (*FLogSessionView, error) {
	return mutateFLogSession(sessionID, func(session *FLogSession) error {
		if err := requireFLogManager(session, operatorID, privilege); err != nil {
			return err
		}
		if session.CommittedAt != 0 {
			return ErrFLogSessionClosed
		}
		session.Sources = []FLogSource{}
		session.Items = []FLogStagedItem{}
		session.Conflicts = []FLogIdentityConflict{}
		session.Generation++
		return nil
	})
}

func ResolveFLogConflict(sessionID string, resolution FLogConflictResolution) (*FLogSessionView, error) {
	return mutateFLogSession(sessionID, func(session *FLogSession) error {
		if session.CommittedAt != 0 {
			return ErrFLogSessionClosed
		}
		if resolution.Version != 0 && resolution.Version != session.Version {
			return errors.New("会话已变化，请刷新后重新操作")
		}
		var conflict *FLogIdentityConflict
		for i := range session.Conflicts {
			if session.Conflicts[i].ConflictID == strings.TrimSpace(resolution.ConflictID) {
				conflict = &session.Conflicts[i]
				break
			}
		}
		if conflict == nil {
			return gorm.ErrRecordNotFound
		}
		targets, err := fLogResolutionTargets(session, conflict, resolution.Scope)
		if err != nil {
			return err
		}
		action := strings.TrimSpace(resolution.Action)
		var name string
		switch action {
		case "keep-forward":
			for index := range targets {
				name = NormalizeFLogRoleName(session.Items[index].OriginalNickname)
				session.Items[index].ResolvedNickname = name
				session.Items[index].IdentityStatus = "resolved"
				session.Items[index].IdentitySource = action + ":" + normalizeFLogResolutionScope(resolution.Scope)
			}
		case "use-existing":
			name = NormalizeFLogRoleName(resolution.Nickname)
			if name == "" || !containsFLogString(conflict.Candidates, name) {
				return errors.New("请选择候选中的现有角色名")
			}
			for index := range targets {
				session.Items[index].ResolvedNickname = name
				session.Items[index].IdentityStatus = "resolved"
				session.Items[index].IdentitySource = action + ":" + normalizeFLogResolutionScope(resolution.Scope)
			}
		case "custom":
			name = NormalizeFLogRoleName(resolution.Nickname)
			if name == "" {
				return errors.New("自定义角色名不能为空")
			}
			for index := range targets {
				session.Items[index].ResolvedNickname = name
				session.Items[index].IdentityStatus = "resolved"
				session.Items[index].IdentitySource = action + ":" + normalizeFLogResolutionScope(resolution.Scope)
			}
		default:
			return errors.New("不支持的身份冲突处理方式")
		}
		if fLogAllActiveConflictItemsCovered(session, conflict, targets) {
			conflict.Resolved = true
			conflict.ResolutionAction = action
			conflict.ResolutionName = name
		}
		return nil
	})
}

func SetFLogItemExcluded(sessionID string, itemIndex int, excluded bool, version int64) (*FLogSessionView, error) {
	return mutateFLogSession(sessionID, func(session *FLogSession) error {
		if session.CommittedAt != 0 {
			return ErrFLogSessionClosed
		}
		if version != 0 && version != session.Version {
			return errors.New("会话已变化，请刷新后重新操作")
		}
		if itemIndex < 0 || itemIndex >= len(session.Items) {
			return errors.New("消息索引无效")
		}
		session.Items[itemIndex].Excluded = excluded
		return nil
	})
}

func GetFLogMessages(sessionID string, page, pageSize int) ([]FLogStagedItem, int, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 200 {
		pageSize = 50
	}
	fLogSessions.RLock()
	defer fLogSessions.RUnlock()
	session := fLogSessions.byID[strings.TrimSpace(sessionID)]
	if session == nil {
		return nil, 0, ErrFLogSessionNotFound
	}
	total := len(session.Items)
	start := (page - 1) * pageSize
	if start >= total {
		return []FLogStagedItem{}, total, nil
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	items := append([]FLogStagedItem(nil), session.Items[start:end]...)
	return items, total, nil
}

func GetFLogConflicts(sessionID string) ([]FLogIdentityConflict, error) {
	fLogSessions.RLock()
	defer fLogSessions.RUnlock()
	session := fLogSessions.byID[strings.TrimSpace(sessionID)]
	if session == nil {
		return nil, ErrFLogSessionNotFound
	}
	return cloneFLogConflicts(session.Conflicts), nil
}

func GetFLogSources(sessionID string) ([]FLogSource, error) {
	fLogSessions.RLock()
	defer fLogSessions.RUnlock()
	session := fLogSessions.byID[strings.TrimSpace(sessionID)]
	if session == nil {
		return nil, ErrFLogSessionNotFound
	}
	return cloneFLogSources(session.Sources), nil
}

func CommitFLogSession(operator engine2.DatabaseOperator, sessionID string) (HistoricalLogImportResult, error) {
	fLogSessions.Lock()
	defer fLogSessions.Unlock()
	if err := requireFLogStoreReadyLocked(); err != nil {
		return HistoricalLogImportResult{}, err
	}
	session := fLogSessions.byID[strings.TrimSpace(sessionID)]
	if session == nil {
		return HistoricalLogImportResult{}, ErrFLogSessionNotFound
	}
	if session.CommittedAt != 0 {
		return LogGetHistoricalBatchResultByRequest(operator, "flog:"+session.SessionID)
	}
	for _, source := range session.Sources {
		if !source.Complete {
			return HistoricalLogImportResult{}, fmt.Errorf("第 %d 个合并转发解析不完整，请审阅或重置 staging", source.Index)
		}
	}
	candidate := cloneFLogSession(session)
	autoResolved := autoResolveRemainingFLogConflicts(candidate)
	items := make([]HistoricalLogImportItem, 0, len(candidate.Items))
	for _, staged := range candidate.Items {
		if staged.Excluded || staged.ExactDuplicate {
			continue
		}
		item := staged.Item
		item.Nickname = staged.ResolvedNickname
		items = append(items, item)
	}
	if len(items) == 0 {
		return HistoricalLogImportResult{}, errors.New("没有可提交的新消息")
	}

	result, err := LogImportHistoricalBatch(operator, candidate.GroupID, candidate.LogName, items, HistoricalLogImportOptions{
		RequestID: "flog:" + candidate.SessionID, SessionID: candidate.SessionID,
		SkipDuplicates: true, AutoResolvedConflicts: autoResolved,
	})
	if err != nil {
		return result, err
	}
	candidate.CommittedAt = time.Now().UnixMilli()
	candidate.LastBatchID = result.BatchID
	candidate.UpdatedAt = candidate.CommittedAt
	candidate.Version++
	if err := persistFLogSessionLocked(candidate); err != nil {
		return result, fmt.Errorf("日志已提交，但 FLog 会话状态持久化失败；可重新执行 commit 进行幂等恢复: %w", err)
	}
	fLogSessions.byID[candidate.SessionID] = candidate
	delete(fLogSessions.byGroupID, candidate.GroupID)
	return result, nil
}

func DiscardFLogSession(sessionID, operatorID string, privilege int) (*FLogSessionView, error) {
	fLogSessions.Lock()
	defer fLogSessions.Unlock()
	if err := requireFLogStoreReadyLocked(); err != nil {
		return nil, err
	}
	session := fLogSessions.byID[strings.TrimSpace(sessionID)]
	if session == nil {
		return nil, ErrFLogSessionNotFound
	}
	if err := requireFLogManager(session, operatorID, privilege); err != nil {
		return nil, err
	}
	if session.CommittedAt != 0 {
		return nil, ErrFLogSessionClosed
	}
	view := buildFLogSessionView(session, time.Now().UnixMilli())
	if err := deleteFLogSessionFileLocked(session.SessionID); err != nil {
		return nil, err
	}
	delete(fLogSessions.byID, session.SessionID)
	if fLogSessions.byGroupID[session.GroupID] == session.SessionID {
		delete(fLogSessions.byGroupID, session.GroupID)
	}
	return view, nil
}

func mutateFLogSession(sessionID string, mutate func(*FLogSession) error) (*FLogSessionView, error) {
	fLogSessions.Lock()
	defer fLogSessions.Unlock()
	if err := requireFLogStoreReadyLocked(); err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	cleanupFLogSessionsLocked(now)
	current := fLogSessions.byID[strings.TrimSpace(sessionID)]
	if current == nil {
		return nil, ErrFLogSessionNotFound
	}
	candidate := cloneFLogSession(current)
	if err := mutate(candidate); err != nil {
		return nil, err
	}
	candidate.UpdatedAt = time.Now().UnixMilli()
	candidate.Version++
	if err := persistFLogSessionLocked(candidate); err != nil {
		return nil, err
	}
	fLogSessions.byID[candidate.SessionID] = candidate
	return buildFLogSessionView(candidate, candidate.UpdatedAt), nil
}

func phaseOfFLogSession(session *FLogSession, now int64) string {
	if session.CommittedAt > 0 {
		return FLogPhaseCommitted
	}
	if now < session.IngestExpiresAt {
		return FLogPhaseActive
	}
	return FLogPhaseReview
}

func buildFLogSessionView(session *FLogSession, now int64) *FLogSessionView {
	if session == nil {
		return nil
	}
	return &FLogSessionView{
		SessionID: session.SessionID, GroupID: session.GroupID, LogID: session.LogID, LogName: session.LogName,
		OwnerUniformID: session.OwnerUniformID, AllowedSubmitters: append([]string(nil), session.AllowedSubmitters...),
		CreatedAt: session.CreatedAt, UpdatedAt: session.UpdatedAt, IngestExpiresAt: session.IngestExpiresAt,
		CommittedAt: session.CommittedAt, LastBatchID: session.LastBatchID, Generation: session.Generation,
		Version: session.Version, Phase: phaseOfFLogSession(session, now), Summary: buildFLogSummary(session),
	}
}

func requireFLogManager(session *FLogSession, operatorID string, privilege int) error {
	if privilege >= 100 {
		return nil
	}
	if NormalizeFLogUniformID(operatorID) != session.OwnerUniformID {
		return errors.New("只有会话开启者或骰主可以执行该操作")
	}
	return nil
}

func containsFLogSubmitter(values []string, value string) bool {
	for _, current := range values {
		if current == value {
			return true
		}
	}
	return false
}

func rawPayloadBytes(payloads []FLogRawPayload) int {
	total := 0
	for _, payload := range payloads {
		total += len(payload.Body)
	}
	return total
}

func fLogRawBytes(session *FLogSession) int {
	total := 0
	for _, source := range session.Sources {
		total += rawPayloadBytes(source.RawPayloads)
	}
	return total
}

func buildFLogSummary(session *FLogSession) FLogSessionSummary {
	summary := FLogSessionSummary{Sources: len(session.Sources), Messages: len(session.Items)}
	for _, source := range session.Sources {
		summary.ForwardErrors += len(source.Errors)
		if !source.Complete {
			summary.IncompleteSources++
		}
	}
	for _, staged := range session.Items {
		if staged.ExactDuplicate {
			summary.ExactDuplicates++
		} else if !staged.Excluded {
			summary.ExpectedInsert++
		}
		if staged.SuspectedDuplicate {
			summary.SuspectedDuplicates++
		}
		if !staged.ExactDuplicate && !staged.Excluded {
			if staged.Item.CommandInfo != nil {
				summary.RAComplete++
			}
			if staged.Item.RATextOnly {
				summary.RATextOnly++
			}
		}
		if summary.FirstTime == 0 || staged.Item.Time < summary.FirstTime {
			summary.FirstTime = staged.Item.Time
		}
		if staged.Item.Time > summary.LastTime {
			summary.LastTime = staged.Item.Time
		}
	}
	for i := range session.Conflicts {
		conflict := &session.Conflicts[i]
		if !fLogConflictIsActive(session, conflict) {
			continue
		}
		summary.IdentityConflicts++
		if !conflict.Resolved {
			summary.UnresolvedConflicts++
		} else if strings.HasPrefix(conflict.ResolutionAction, "auto-") {
			summary.AutoResolvedConflicts++
		} else {
			summary.ManualResolvedConflicts++
		}
	}
	return summary
}

func newFLogSessionID() string {
	return fmt.Sprintf("FLS-%s-%s", time.Now().Format("20060102-150405"), randomFLogHex(4))
}

func randomFLogHex(size int) string {
	buf := make([]byte, size)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
