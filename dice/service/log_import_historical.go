package service

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"

	"sealdice-core/model"
	"sealdice-core/utils/constant"
	engine2 "sealdice-core/utils/dboperator/engine"
)

const MaxHistoricalLogImportItems = 20000

type HistoricalMessageRef struct {
	Platform string `json:"platform" jsbind:"platform"`
	ID       string `json:"id" jsbind:"id"`
}

type HistoricalMessageOrigin struct {
	SourceGroupID string                `json:"sourceGroupId" jsbind:"sourceGroupId"`
	Container     *HistoricalMessageRef `json:"container,omitempty" jsbind:"container"`
	PayloadIndex  int                   `json:"payloadIndex" jsbind:"payloadIndex"`
	NodePath      []int                 `json:"nodePath,omitempty" jsbind:"nodePath"`
}

// HistoricalLogImportItem is the stable input accepted by the historical log
// importer. RawMsgID is optional and must only contain an actual platform
// message ID that is meaningful in the target group. Origin is independent
// from RawMsgID and is used to derive FLog/import idempotency keys.
type HistoricalLogImportItem struct {
	Nickname    string      `json:"nickname" jsbind:"nickname"`
	IMUserID    string      `json:"IMUserId" jsbind:"imUserId"`
	UniformID   string      `json:"uniformId" jsbind:"uniformId"`
	Time        int64       `json:"time" jsbind:"time"`
	Message     string      `json:"message" jsbind:"message"`
	IsDice      bool        `json:"isDice" jsbind:"isDice"`
	CommandID   int64       `json:"commandId" jsbind:"commandId"`
	CommandInfo interface{} `json:"commandInfo" jsbind:"commandInfo"`
	RawMsgID    string      `json:"rawMsgId,omitempty" jsbind:"rawMsgId"`

	MessageRef *HistoricalMessageRef   `json:"messageRef,omitempty" jsbind:"messageRef"`
	Origin     HistoricalMessageOrigin `json:"origin" jsbind:"origin"`

	MessageSeq      int64  `json:"messageSeq" jsbind:"messageSeq"`
	SourceMessageID string `json:"sourceMessageId" jsbind:"sourceMessageId"`
	NodeOrder       int64  `json:"nodeOrder" jsbind:"nodeOrder"`
	RATextOnly      bool   `json:"raTextOnly" jsbind:"raTextOnly"`
	SourceIndex     int    `json:"sourceIndex" jsbind:"sourceIndex"`
}

type HistoricalLogImportOptions struct {
	RequestID             string `json:"requestId" jsbind:"requestId"`
	SessionID             string `json:"sessionId" jsbind:"sessionId"`
	SkipDuplicates        bool   `json:"skipDuplicates" jsbind:"skipDuplicates"`
	AutoResolvedConflicts int    `json:"autoResolvedConflicts" jsbind:"autoResolvedConflicts"`
}

type HistoricalLogImportResult struct {
	Success               bool     `json:"success" jsbind:"success"`
	BatchID               string   `json:"batchId" jsbind:"batchId"`
	RequestID             string   `json:"requestId" jsbind:"requestId"`
	Idempotent            bool     `json:"idempotent" jsbind:"idempotent"`
	Inserted              int      `json:"inserted" jsbind:"inserted"`
	Duplicates            int      `json:"duplicates" jsbind:"duplicates"`
	Invalid               int      `json:"invalid" jsbind:"invalid"`
	RACommandInfoCount    int      `json:"raCommandInfoCount" jsbind:"raCommandInfoCount"`
	AutoResolvedConflicts int      `json:"autoResolvedConflicts" jsbind:"autoResolvedConflicts"`
	FirstTime             int64    `json:"firstTime" jsbind:"firstTime"`
	LastTime              int64    `json:"lastTime" jsbind:"lastTime"`
	TotalLines            int64    `json:"totalLines" jsbind:"totalLines"`
	DuplicateRawMsgIDs    []string `json:"duplicateRawMsgIds" jsbind:"duplicateRawMsgIds"`
	InsertedIDs           []uint64 `json:"insertedIds" jsbind:"insertedIds"`
}

type HistoricalLogUndoResult struct {
	Success        bool   `json:"success" jsbind:"success"`
	BatchID        string `json:"batchId" jsbind:"batchId"`
	Deleted        int64  `json:"deleted" jsbind:"deleted"`
	RemainingLines int64  `json:"remainingLines" jsbind:"remainingLines"`
	AlreadyUndone  bool   `json:"alreadyUndone" jsbind:"alreadyUndone"`
}

type HistoricalLogBatchInfo struct {
	BatchID               string `json:"batchId" jsbind:"batchId"`
	RequestID             string `json:"requestId" jsbind:"requestId"`
	SessionID             string `json:"sessionId" jsbind:"sessionId"`
	GroupID               string `json:"groupId" jsbind:"groupId"`
	LogID                 uint64 `json:"logId" jsbind:"logId"`
	LogName               string `json:"logName" jsbind:"logName"`
	Inserted              int    `json:"inserted" jsbind:"inserted"`
	Duplicates            int    `json:"duplicates" jsbind:"duplicates"`
	Invalid               int    `json:"invalid" jsbind:"invalid"`
	RACommandInfoCount    int    `json:"raCommandInfoCount" jsbind:"raCommandInfoCount"`
	AutoResolvedConflicts int    `json:"autoResolvedConflicts" jsbind:"autoResolvedConflicts"`
	TotalLines            int64  `json:"totalLines" jsbind:"totalLines"`
	CreatedAt             int64  `json:"createdAt" jsbind:"createdAt"`
	UndoneAt              int64  `json:"undoneAt" jsbind:"undoneAt"`
}

type historicalLogBatchRecord struct {
	ID                    uint64 `gorm:"primaryKey;autoIncrement;column:id"`
	BatchID               string `gorm:"column:batch_id;uniqueIndex;size:80"`
	RequestID             string `gorm:"column:request_id;uniqueIndex;size:160"`
	SessionID             string `gorm:"column:session_id;index;size:100"`
	GroupID               string `gorm:"column:group_id;index;size:160"`
	LogID                 uint64 `gorm:"column:log_id;index"`
	LogName               string `gorm:"column:log_name;size:255"`
	Inserted              int    `gorm:"column:inserted"`
	Duplicates            int    `gorm:"column:duplicates"`
	Invalid               int    `gorm:"column:invalid"`
	RACommandInfoCount    int    `gorm:"column:ra_command_info_count"`
	AutoResolvedConflicts int    `gorm:"column:auto_resolved_conflicts"`
	FirstTime             int64  `gorm:"column:first_time"`
	LastTime              int64  `gorm:"column:last_time"`
	TotalLines            int64  `gorm:"column:total_lines"`
	CreatedAt             int64  `gorm:"column:created_at;index"`
	UndoneAt              int64  `gorm:"column:undone_at;index"`
}

func (*historicalLogBatchRecord) TableName() string { return "log_import_batches" }

type historicalLogImportRecord struct {
	ID        uint64  `gorm:"primaryKey;autoIncrement;column:id"`
	BatchID   string  `gorm:"column:batch_id;index;size:80"`
	LogID     uint64  `gorm:"column:log_id;uniqueIndex:idx_log_import_key,priority:1"`
	LogItemID uint64  `gorm:"column:log_item_id;uniqueIndex"`
	ImportKey *string `gorm:"column:import_key;size:64;uniqueIndex:idx_log_import_key,priority:2"`
}

func (*historicalLogImportRecord) TableName() string { return "log_import_records" }

func ensureHistoricalImportSchema(db *gorm.DB) error {
	return db.AutoMigrate(&historicalLogBatchRecord{}, &historicalLogImportRecord{})
}

func EnsureHistoricalImportSchema(operator engine2.DatabaseOperator) error {
	return ensureHistoricalImportSchema(operator.GetLogDB(constant.WRITE))
}

func normalizeHistoricalTimestamp(value int64) int64 {
	if value >= 1_000_000_000_000 {
		return value / 1000
	}
	return value
}

func LogNameExists(operator engine2.DatabaseOperator, groupID, logName string) (bool, uint64, error) {
	groupID = strings.TrimSpace(groupID)
	logName = strings.TrimSpace(logName)
	if groupID == "" || logName == "" {
		return false, 0, errors.New("群ID和日志名不能为空")
	}
	id, err := getIDByGroupIDAndName(operator.GetLogDB(constant.READ), groupID, logName)
	if err != nil {
		if errors.Is(err, ErrLogNotFound) {
			return false, 0, nil
		}
		return false, 0, err
	}
	return true, id, nil
}

// HistoricalImportKey returns a stable key for the origin of a historical
// message. It never reuses or fabricates RawMsgID.
func HistoricalImportKey(targetGroupID string, item HistoricalLogImportItem) string {
	material := struct {
		TargetGroupID string                `json:"targetGroupId"`
		SourceGroupID string                `json:"sourceGroupId"`
		MessageRef    *HistoricalMessageRef `json:"messageRef,omitempty"`
		Container     *HistoricalMessageRef `json:"container,omitempty"`
		NodePath      []int                 `json:"nodePath,omitempty"`
	}{
		TargetGroupID: strings.TrimSpace(targetGroupID),
		SourceGroupID: strings.TrimSpace(item.Origin.SourceGroupID),
		MessageRef:    normalizedHistoricalRef(item.MessageRef),
		Container:     normalizedHistoricalRef(item.Origin.Container),
		NodePath:      append([]int(nil), item.Origin.NodePath...),
	}
	if material.MessageRef == nil && material.Container == nil {
		return ""
	}
	data, err := json.Marshal(material)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func normalizedHistoricalRef(ref *HistoricalMessageRef) *HistoricalMessageRef {
	if ref == nil {
		return nil
	}
	platform := strings.TrimSpace(ref.Platform)
	id := strings.TrimSpace(ref.ID)
	if platform == "" || id == "" {
		return nil
	}
	return &HistoricalMessageRef{Platform: platform, ID: id}
}

func LogImportHistoricalBatch(operator engine2.DatabaseOperator, groupID, logName string, items []HistoricalLogImportItem, options HistoricalLogImportOptions) (HistoricalLogImportResult, error) {
	result := HistoricalLogImportResult{DuplicateRawMsgIDs: []string{}, InsertedIDs: []uint64{}}
	groupID = strings.TrimSpace(groupID)
	logName = strings.TrimSpace(logName)
	options.RequestID = strings.TrimSpace(options.RequestID)
	options.SessionID = strings.TrimSpace(options.SessionID)
	if groupID == "" || logName == "" {
		return result, errors.New("群ID和日志名不能为空")
	}
	if options.RequestID == "" {
		return result, errors.New("requestId 不能为空")
	}
	if len(items) == 0 {
		return result, errors.New("没有可导入的日志条目")
	}
	if len(items) > MaxHistoricalLogImportItems {
		return result, fmt.Errorf("单次最多导入 %d 条，当前为 %d 条", MaxHistoricalLogImportItems, len(items))
	}

	validItems := normalizeHistoricalItems(groupID, items, &result)
	if len(validItems) == 0 {
		return result, errors.New("所有待导入条目均无效或重复")
	}
	sortHistoricalItems(validItems)
	result.AutoResolvedConflicts = options.AutoResolvedConflicts

	db := operator.GetLogDB(constant.WRITE)
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := ensureHistoricalImportSchema(tx); err != nil {
			return err
		}
		if found, err := loadHistoricalBatchByRequest(tx, options.RequestID, &result); err != nil {
			return err
		} else if found {
			return nil
		}

		logID, err := getIDByGroupIDAndName(tx, groupID, logName)
		if err != nil {
			return err
		}
		existingRawIDs, err := existingHistoricalRawIDs(tx, logID, validItems)
		if err != nil {
			return err
		}
		existingImportKeys, err := existingHistoricalImportKeys(tx, logID, groupID, validItems)
		if err != nil {
			return err
		}

		dbItems := make([]model.LogOneItem, 0, len(validItems))
		importKeys := make([]string, 0, len(validItems))
		for _, item := range validItems {
			importKey := HistoricalImportKey(groupID, item)
			if item.RawMsgID != "" {
				if _, exists := existingRawIDs[item.RawMsgID]; exists {
					if !options.SkipDuplicates {
						return fmt.Errorf("目标日志中已存在 raw_msg_id=%s", item.RawMsgID)
					}
					result.Duplicates++
					result.DuplicateRawMsgIDs = append(result.DuplicateRawMsgIDs, item.RawMsgID)
					continue
				}
			}
			if importKey != "" {
				if _, exists := existingImportKeys[importKey]; exists {
					if !options.SkipDuplicates {
						return errors.New("目标日志中已存在相同历史消息来源")
					}
					result.Duplicates++
					continue
				}
			}

			dbItem := model.LogOneItem{
				LogID:       logID,
				GroupID:     groupID,
				Nickname:    item.Nickname,
				IMUserID:    item.IMUserID,
				UniformID:   item.UniformID,
				Time:        item.Time,
				Message:     item.Message,
				IsDice:      item.IsDice,
				CommandID:   item.CommandID,
				CommandInfo: item.CommandInfo,
			}
			if item.RawMsgID != "" {
				dbItem.RawMsgID = item.RawMsgID
			}
			dbItems = append(dbItems, dbItem)
			importKeys = append(importKeys, importKey)
			if item.CommandInfo != nil {
				result.RACommandInfoCount++
			}
		}

		if len(dbItems) > 0 {
			if err := tx.CreateInBatches(&dbItems, 200).Error; err != nil {
				return err
			}
			result.Inserted = len(dbItems)
			result.FirstTime = dbItems[0].Time
			result.LastTime = dbItems[len(dbItems)-1].Time
			for _, item := range dbItems {
				result.InsertedIDs = append(result.InsertedIDs, item.ID)
			}
		}

		batchID := newHistoricalBatchID()
		if len(dbItems) > 0 {
			records := make([]historicalLogImportRecord, 0, len(dbItems))
			for i := range dbItems {
				var importKey *string
				if importKeys[i] != "" {
					key := importKeys[i]
					importKey = &key
				}
				records = append(records, historicalLogImportRecord{
					BatchID: batchID, LogID: logID, LogItemID: dbItems[i].ID, ImportKey: importKey,
				})
			}
			if err := tx.CreateInBatches(&records, 200).Error; err != nil {
				return err
			}
		}

		totalLines, err := countHistoricalLogLines(tx, logID)
		if err != nil {
			return err
		}
		now := time.Now().Unix()
		batch := historicalLogBatchRecord{
			BatchID: batchID, RequestID: options.RequestID, SessionID: options.SessionID,
			GroupID: groupID, LogID: logID, LogName: logName,
			Inserted: result.Inserted, Duplicates: result.Duplicates, Invalid: result.Invalid,
			RACommandInfoCount: result.RACommandInfoCount, AutoResolvedConflicts: options.AutoResolvedConflicts,
			FirstTime: result.FirstTime, LastTime: result.LastTime, TotalLines: totalLines, CreatedAt: now,
		}
		if err := tx.Create(&batch).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.LogInfo{}).Where("id = ?", logID).Update("updated_at", now).Error; err != nil {
			return err
		}
		result.BatchID = batchID
		result.RequestID = options.RequestID
		result.TotalLines = totalLines
		return nil
	})
	if err != nil {
		return result, err
	}
	sort.Strings(result.DuplicateRawMsgIDs)
	result.Success = true
	return result, nil
}

func normalizeHistoricalItems(groupID string, items []HistoricalLogImportItem, result *HistoricalLogImportResult) []HistoricalLogImportItem {
	valid := make([]HistoricalLogImportItem, 0, len(items))
	seenRaw := make(map[string]struct{}, len(items))
	seenImport := make(map[string]struct{}, len(items))
	for _, item := range items {
		item.Nickname = strings.TrimSpace(item.Nickname)
		item.IMUserID = strings.TrimSpace(item.IMUserID)
		item.UniformID = strings.TrimSpace(item.UniformID)
		item.RawMsgID = strings.TrimSpace(item.RawMsgID)
		item.SourceMessageID = strings.TrimSpace(item.SourceMessageID)
		item.Time = normalizeHistoricalTimestamp(item.Time)
		item.MessageRef = normalizedHistoricalRef(item.MessageRef)
		item.Origin.Container = normalizedHistoricalRef(item.Origin.Container)
		item.Origin.SourceGroupID = strings.TrimSpace(item.Origin.SourceGroupID)
		if item.Time <= 0 || strings.TrimSpace(item.Message) == "" {
			result.Invalid++
			continue
		}
		if item.RawMsgID != "" {
			if _, exists := seenRaw[item.RawMsgID]; exists {
				result.Duplicates++
				result.DuplicateRawMsgIDs = append(result.DuplicateRawMsgIDs, item.RawMsgID)
				continue
			}
			seenRaw[item.RawMsgID] = struct{}{}
		}
		if key := HistoricalImportKey(groupID, item); key != "" {
			if _, exists := seenImport[key]; exists {
				result.Duplicates++
				continue
			}
			seenImport[key] = struct{}{}
		}
		valid = append(valid, item)
	}
	return valid
}

func sortHistoricalItems(items []HistoricalLogImportItem) {
	sort.SliceStable(items, func(i, j int) bool {
		left, right := items[i], items[j]
		if left.Time != right.Time {
			return left.Time < right.Time
		}
		if left.MessageSeq != right.MessageSeq {
			return left.MessageSeq < right.MessageSeq
		}
		leftID := left.SourceMessageID
		rightID := right.SourceMessageID
		if left.MessageRef != nil && leftID == "" {
			leftID = left.MessageRef.ID
		}
		if right.MessageRef != nil && rightID == "" {
			rightID = right.MessageRef.ID
		}
		if cmp := compareHistoricalMessageID(leftID, rightID); cmp != 0 {
			return cmp < 0
		}
		return left.NodeOrder < right.NodeOrder
	})
}

func existingHistoricalRawIDs(db *gorm.DB, logID uint64, items []HistoricalLogImportItem) (map[string]struct{}, error) {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		if item.RawMsgID != "" {
			ids = append(ids, item.RawMsgID)
		}
	}
	ids = uniqueNonEmptyStrings(ids)
	result := make(map[string]struct{}, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	var existing []string
	if err := db.Model(&model.LogOneItem{}).Where("log_id = ? AND raw_msg_id IN ?", logID, ids).Pluck("raw_msg_id", &existing).Error; err != nil {
		return nil, err
	}
	for _, id := range existing {
		result[id] = struct{}{}
	}
	return result, nil
}

func existingHistoricalImportKeys(db *gorm.DB, logID uint64, groupID string, items []HistoricalLogImportItem) (map[string]struct{}, error) {
	keys := make([]string, 0, len(items))
	for _, item := range items {
		if key := HistoricalImportKey(groupID, item); key != "" {
			keys = append(keys, key)
		}
	}
	keys = uniqueNonEmptyStrings(keys)
	result := make(map[string]struct{}, len(keys))
	if len(keys) == 0 {
		return result, nil
	}
	var existing []string
	if err := db.Model(&historicalLogImportRecord{}).Where("log_id = ? AND import_key IN ?", logID, keys).Pluck("import_key", &existing).Error; err != nil {
		return nil, err
	}
	for _, key := range existing {
		result[key] = struct{}{}
	}
	return result, nil
}

func loadHistoricalBatchByRequest(db *gorm.DB, requestID string, result *HistoricalLogImportResult) (bool, error) {
	var batch historicalLogBatchRecord
	err := db.Where("request_id = ?", requestID).First(&batch).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	result.Success = true
	result.Idempotent = true
	result.BatchID = batch.BatchID
	result.RequestID = batch.RequestID
	result.Inserted = batch.Inserted
	result.Duplicates = batch.Duplicates
	result.Invalid = batch.Invalid
	result.RACommandInfoCount = batch.RACommandInfoCount
	result.AutoResolvedConflicts = batch.AutoResolvedConflicts
	result.FirstTime = batch.FirstTime
	result.LastTime = batch.LastTime
	result.TotalLines = batch.TotalLines
	if err := db.Model(&historicalLogImportRecord{}).Where("batch_id = ?", batch.BatchID).Pluck("log_item_id", &result.InsertedIDs).Error; err != nil {
		return false, err
	}
	return true, nil
}

func LogGetHistoricalBatchResultByRequest(operator engine2.DatabaseOperator, requestID string) (HistoricalLogImportResult, error) {
	result := HistoricalLogImportResult{DuplicateRawMsgIDs: []string{}, InsertedIDs: []uint64{}}
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return result, errors.New("requestId 不能为空")
	}
	db := operator.GetLogDB(constant.WRITE)
	if err := ensureHistoricalImportSchema(db); err != nil {
		return result, err
	}
	found, err := loadHistoricalBatchByRequest(db, requestID, &result)
	if err != nil {
		return result, err
	}
	if !found {
		return result, gorm.ErrRecordNotFound
	}
	return result, nil
}

func LogUndoHistoricalBatchForGroup(operator engine2.DatabaseOperator, batchID, expectedGroupID string) (HistoricalLogUndoResult, error) {
	return logUndoHistoricalBatch(operator, batchID, strings.TrimSpace(expectedGroupID))
}

func LogUndoHistoricalBatch(operator engine2.DatabaseOperator, batchID string) (HistoricalLogUndoResult, error) {
	return logUndoHistoricalBatch(operator, batchID, "")
}

func logUndoHistoricalBatch(operator engine2.DatabaseOperator, batchID, expectedGroupID string) (HistoricalLogUndoResult, error) {
	result := HistoricalLogUndoResult{BatchID: strings.TrimSpace(batchID)}
	if result.BatchID == "" {
		return result, errors.New("batchId 不能为空")
	}
	db := operator.GetLogDB(constant.WRITE)
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := ensureHistoricalImportSchema(tx); err != nil {
			return err
		}
		var batch historicalLogBatchRecord
		if err := tx.Where("batch_id = ?", result.BatchID).First(&batch).Error; err != nil {
			return err
		}
		if expectedGroupID != "" && batch.GroupID != expectedGroupID {
			return errors.New("该批次不属于当前群")
		}
		if batch.UndoneAt > 0 {
			remaining, err := countHistoricalLogLines(tx, batch.LogID)
			if err != nil {
				return err
			}
			result.Success = true
			result.AlreadyUndone = true
			result.RemainingLines = remaining
			return nil
		}

		var ids []uint64
		if err := tx.Model(&historicalLogImportRecord{}).Where("batch_id = ?", result.BatchID).Pluck("log_item_id", &ids).Error; err != nil {
			return err
		}
		if len(ids) > 0 {
			query := tx.Where("id IN ? AND log_id = ? AND group_id = ?", ids, batch.LogID, batch.GroupID).Delete(&model.LogOneItem{})
			if query.Error != nil {
				return query.Error
			}
			result.Deleted = query.RowsAffected
		}
		if err := tx.Where("batch_id = ?", result.BatchID).Delete(&historicalLogImportRecord{}).Error; err != nil {
			return err
		}
		remaining, err := countHistoricalLogLines(tx, batch.LogID)
		if err != nil {
			return err
		}
		now := time.Now().Unix()
		if err := tx.Model(&historicalLogBatchRecord{}).Where("batch_id = ?", result.BatchID).Update("undone_at", now).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.LogInfo{}).Where("id = ?", batch.LogID).Update("updated_at", now).Error; err != nil {
			return err
		}
		result.Success = true
		result.RemainingLines = remaining
		return nil
	})
	return result, err
}

func LogListHistoricalBatches(operator engine2.DatabaseOperator, groupID string, limit int) ([]HistoricalLogBatchInfo, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	db := operator.GetLogDB(constant.WRITE)
	if err := ensureHistoricalImportSchema(db); err != nil {
		return nil, err
	}
	var records []historicalLogBatchRecord
	query := db.Order("created_at DESC, id DESC").Limit(limit)
	if strings.TrimSpace(groupID) != "" {
		query = query.Where("group_id = ?", strings.TrimSpace(groupID))
	}
	if err := query.Find(&records).Error; err != nil {
		return nil, err
	}
	result := make([]HistoricalLogBatchInfo, 0, len(records))
	for _, record := range records {
		result = append(result, HistoricalLogBatchInfo{
			BatchID: record.BatchID, RequestID: record.RequestID, SessionID: record.SessionID,
			GroupID: record.GroupID, LogID: record.LogID, LogName: record.LogName,
			Inserted: record.Inserted, Duplicates: record.Duplicates, Invalid: record.Invalid,
			RACommandInfoCount: record.RACommandInfoCount, AutoResolvedConflicts: record.AutoResolvedConflicts,
			TotalLines: record.TotalLines, CreatedAt: record.CreatedAt, UndoneAt: record.UndoneAt,
		})
	}
	return result, nil
}

func countHistoricalLogLines(db *gorm.DB, logID uint64) (int64, error) {
	var count int64
	if err := db.Model(&model.LogOneItem{}).Where("log_id = ? AND removed IS NULL", logID).Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

func newHistoricalBatchID() string {
	buf := make([]byte, 4)
	_, _ = rand.Read(buf)
	return fmt.Sprintf("FLB-%s-%s", time.Now().Format("20060102-150405"), hex.EncodeToString(buf))
}

func compareHistoricalMessageID(left, right string) int {
	left = strings.TrimSpace(left)
	right = strings.TrimSpace(right)
	leftDigits := isDecimalDigits(left)
	rightDigits := isDecimalDigits(right)
	if leftDigits && rightDigits {
		leftNorm := strings.TrimLeft(left, "0")
		rightNorm := strings.TrimLeft(right, "0")
		if leftNorm == "" {
			leftNorm = "0"
		}
		if rightNorm == "" {
			rightNorm = "0"
		}
		if len(leftNorm) != len(rightNorm) {
			if len(leftNorm) < len(rightNorm) {
				return -1
			}
			return 1
		}
		if leftNorm < rightNorm {
			return -1
		}
		if leftNorm > rightNorm {
			return 1
		}
		return 0
	}
	if left < right {
		return -1
	}
	if left > right {
		return 1
	}
	return 0
}

func isDecimalDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func uniqueNonEmptyStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}
