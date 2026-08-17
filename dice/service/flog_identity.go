package service

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"sealdice-core/model"
	"sealdice-core/utils/constant"
	engine2 "sealdice-core/utils/dboperator/engine"
)

type fLogIdentityPoint struct {
	Nickname string
	Time     int64
}

type fLogManualIdentityResolution struct {
	Nickname string
	Source   string
}

var fLogRoleStatusSuffixRE = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_])((?:HP|SAN|DEX|MP|MOV|DB|BUILD|生命值?|生命|理智值?|理智|敏捷)\s*[:：=]?\s*[+\-＋－]?\d)`)

func NormalizeFLogRoleName(value string) string {
	original := strings.TrimSpace(value)
	if original == "" {
		return ""
	}
	indexes := fLogRoleStatusSuffixRE.FindStringSubmatchIndex(original)
	if len(indexes) < 6 || indexes[4] <= 0 {
		return original
	}
	base := strings.TrimSpace(original[:indexes[4]])
	base = strings.TrimRightFunc(base, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("|｜,，;；/／:：【[（(", r)
	})
	if base == "" {
		return original
	}
	return base
}

func NormalizeFLogUniformID(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToUpper(value), "QQ:") {
		digits := strings.TrimSpace(value[3:])
		if !isDecimalDigits(digits) {
			return ""
		}
		return "QQ:" + digits
	}
	if digits := fLogTrailingDigits(value); digits != "" && digits == value {
		return "QQ:" + digits
	}
	return value
}

func fLogTrailingDigits(value string) string {
	value = strings.TrimSpace(value)
	i := len(value)
	for i > 0 && value[i-1] >= '0' && value[i-1] <= '9' {
		i--
	}
	if i == len(value) {
		return ""
	}
	return value[i:]
}

func fLogIdentityKey(item HistoricalLogImportItem) string {
	if id := NormalizeFLogUniformID(item.UniformID); id != "" {
		return id
	}
	return NormalizeFLogUniformID(item.IMUserID)
}

func rebuildFLogAnalysis(operator engine2.DatabaseOperator, session *FLogSession) error {
	manual := make(map[int]fLogManualIdentityResolution)
	for i := range session.Items {
		if fLogIsManualIdentitySource(session.Items[i].IdentitySource) {
			manual[i] = fLogManualIdentityResolution{
				Nickname: session.Items[i].ResolvedNickname,
				Source:   session.Items[i].IdentitySource,
			}
		}
	}
	for i := range session.Items {
		item := &session.Items[i]
		item.ExactDuplicate = false
		item.SuspectedDuplicate = false
		item.IdentityStatus = "unchanged"
		item.IdentitySource = ""
		item.ResolvedNickname = NormalizeFLogRoleName(item.OriginalNickname)
	}
	session.Conflicts = []FLogIdentityConflict{}

	db := operator.GetLogDB(constant.READ)
	rawIDs := make([]string, 0, len(session.Items))
	identityKeys := map[string]bool{}
	importItems := make([]HistoricalLogImportItem, 0, len(session.Items))
	for _, staged := range session.Items {
		if staged.Item.RawMsgID != "" {
			rawIDs = append(rawIDs, staged.Item.RawMsgID)
		}
		if staged.IdentityKey != "" {
			identityKeys[staged.IdentityKey] = true
		}
		importItems = append(importItems, staged.Item)
	}

	seenRaw := map[string]bool{}
	seenImportKey := map[string]bool{}
	for i := range session.Items {
		staged := &session.Items[i]
		if id := strings.TrimSpace(staged.Item.RawMsgID); id != "" {
			if seenRaw[id] {
				staged.ExactDuplicate = true
			}
			seenRaw[id] = true
		}
		if key := HistoricalImportKey(session.GroupID, staged.Item); key != "" {
			if seenImportKey[key] {
				staged.ExactDuplicate = true
			}
			seenImportKey[key] = true
		}
	}

	if len(rawIDs) > 0 {
		var existing []string
		if err := db.Model(&model.LogOneItem{}).
			Where("log_id = ? AND raw_msg_id IN ?", session.LogID, uniqueNonEmptyStrings(rawIDs)).
			Pluck("raw_msg_id", &existing).Error; err != nil {
			return err
		}
		existingSet := make(map[string]bool, len(existing))
		for _, id := range existing {
			existingSet[id] = true
		}
		for i := range session.Items {
			if existingSet[session.Items[i].Item.RawMsgID] {
				session.Items[i].ExactDuplicate = true
			}
		}
	}
	existingImportKeys, err := existingHistoricalImportKeys(db, session.LogID, session.GroupID, importItems)
	if err != nil {
		return err
	}
	for i := range session.Items {
		if _, exists := existingImportKeys[HistoricalImportKey(session.GroupID, session.Items[i].Item)]; exists {
			session.Items[i].ExactDuplicate = true
		}
	}

	history, err := loadFLogIdentityHistory(operator, session.LogID, identityKeys)
	if err != nil {
		return err
	}
	historyByKey := map[string][]fLogIdentityPoint{}
	existingFingerprints := map[string]bool{}
	for _, item := range history {
		key := NormalizeFLogUniformID(item.UniformID)
		if key == "" {
			key = NormalizeFLogUniformID(item.IMUserID)
		}
		if key != "" && !item.IsDice {
			name := NormalizeFLogRoleName(item.Nickname)
			if name != "" {
				historyByKey[key] = append(historyByKey[key], fLogIdentityPoint{Nickname: name, Time: item.Time})
			}
		}
		existingFingerprints[fLogSoftFingerprint(item.Time, key, item.Message)] = true
	}

	incomingNames := map[string]map[string]bool{}
	for _, staged := range session.Items {
		if staged.ExactDuplicate || staged.Item.IsDice || staged.IdentityKey == "" {
			continue
		}
		if incomingNames[staged.IdentityKey] == nil {
			incomingNames[staged.IdentityKey] = map[string]bool{}
		}
		incomingNames[staged.IdentityKey][NormalizeFLogRoleName(staged.OriginalNickname)] = true
	}

	seenSoft := map[string]bool{}
	for i := range session.Items {
		staged := &session.Items[i]
		fingerprint := fLogSoftFingerprint(staged.Item.Time, staged.IdentityKey, staged.Item.Message)
		if (existingFingerprints[fingerprint] || seenSoft[fingerprint]) && staged.Item.RawMsgID == "" {
			staged.SuspectedDuplicate = true
		}
		seenSoft[fingerprint] = true
		if staged.ExactDuplicate || staged.Item.IsDice || staged.IdentityKey == "" {
			continue
		}
		points := historyByKey[staged.IdentityKey]
		if len(points) == 0 {
			continue
		}
		previous, next := fLogNeighborPoints(points, staged.Item.Time)
		resolved, status, source, candidates, conflict := decideFLogIdentity(
			staged.OriginalNickname, previous, next, fLogUniquePointNames(points), len(incomingNames[staged.IdentityKey]),
		)
		staged.ResolvedNickname = resolved
		staged.IdentityStatus = status
		staged.IdentitySource = source
		if conflict {
			session.Conflicts = append(session.Conflicts, FLogIdentityConflict{
				ConflictID: fLogConflictID(session.SessionID, i, staged.IdentityKey), ItemIndexes: []int{i},
				IdentityKey: staged.IdentityKey, UniformID: staged.Item.UniformID, IMUserID: staged.Item.IMUserID,
				CurrentNickname: resolved, Candidates: candidates,
				PreviousNickname: NormalizeFLogRoleName(previous.Nickname), PreviousTime: previous.Time,
				NextNickname: NormalizeFLogRoleName(next.Nickname), NextTime: next.Time,
				FromTime: staged.Item.Time, ToTime: staged.Item.Time,
			})
		}
	}

	for index, saved := range manual {
		if index < 0 || index >= len(session.Items) || session.Items[index].ExactDuplicate || session.Items[index].Excluded || session.Items[index].Item.IsDice {
			continue
		}
		session.Items[index].ResolvedNickname = saved.Nickname
		session.Items[index].IdentityStatus = "resolved"
		session.Items[index].IdentitySource = saved.Source
	}
	for i := range session.Conflicts {
		conflict := &session.Conflicts[i]
		resolved := true
		var action, name string
		for _, index := range conflict.ItemIndexes {
			saved, ok := manual[index]
			if !ok || index < 0 || index >= len(session.Items) || session.Items[index].ExactDuplicate || session.Items[index].Excluded {
				resolved = false
				break
			}
			action = strings.SplitN(saved.Source, ":", 2)[0]
			name = saved.Nickname
		}
		if resolved {
			conflict.Resolved = true
			conflict.ResolutionAction = action
			conflict.ResolutionName = name
		}
	}
	return nil
}

func loadFLogIdentityHistory(operator engine2.DatabaseOperator, logID uint64, keys map[string]bool) ([]model.LogOneItem, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	uniforms := make([]string, 0, len(keys))
	ims := make([]string, 0, len(keys))
	for key := range keys {
		uniforms = append(uniforms, key)
		if digits := fLogTrailingDigits(key); digits != "" {
			ims = append(ims, digits)
		}
	}
	var history []model.LogOneItem
	err := operator.GetLogDB(constant.READ).
		Where("log_id = ? AND removed IS NULL", logID).
		Where("user_uniform_id IN ? OR im_userid IN ?", uniforms, ims).
		Order("time ASC, id ASC").Find(&history).Error
	return history, err
}

func decideFLogIdentity(original string, previous, next fLogIdentityPoint, allExisting []string, distinctIncoming int) (resolved, status, source string, candidates []string, conflict bool) {
	current := NormalizeFLogRoleName(original)
	prev := NormalizeFLogRoleName(previous.Nickname)
	nextName := NormalizeFLogRoleName(next.Nickname)
	candidates = fLogUniqueNames([]string{prev, nextName})
	allExisting = fLogUniqueNames(allExisting)
	if containsFLogString(candidates, current) {
		if current != strings.TrimSpace(original) {
			return current, "resolved", "forward-base-name", candidates, false
		}
		return current, "matched", "forward-neighbor", candidates, false
	}
	if prev != "" && prev == nextName && distinctIncoming == 1 {
		return prev, "resolved", "existing-log-neighbor", candidates, false
	}
	if len(allExisting) == 1 && distinctIncoming == 1 {
		return allExisting[0], "resolved", "existing-log-single", candidates, false
	}
	if len(candidates) == 0 {
		candidates = allExisting
	}
	if len(candidates) > 0 {
		return current, "conflict", "", candidates, true
	}
	return current, "unchanged", "", candidates, false
}

func fLogNeighborPoints(points []fLogIdentityPoint, ts int64) (fLogIdentityPoint, fLogIdentityPoint) {
	index := sort.Search(len(points), func(i int) bool { return points[i].Time > ts })
	previous, next := fLogIdentityPoint{}, fLogIdentityPoint{}
	if index > 0 {
		previous = points[index-1]
	}
	if index < len(points) {
		next = points[index]
	}
	return previous, next
}

func fLogUniquePointNames(points []fLogIdentityPoint) []string {
	values := make([]string, 0, len(points))
	for _, point := range points {
		values = append(values, NormalizeFLogRoleName(point.Nickname))
	}
	return fLogUniqueNames(values)
}

func fLogUniqueNames(values []string) []string {
	seen := map[string]bool{}
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = NormalizeFLogRoleName(value)
		if value != "" && !seen[value] {
			seen[value] = true
			result = append(result, value)
		}
	}
	return result
}

func containsFLogString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func fLogSoftFingerprint(ts int64, key, message string) string {
	return fmt.Sprintf("%d\x00%s\x00%s", ts, key, message)
}

func fLogConflictID(sessionID string, index int, key string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%s", sessionID, index, key)))
	return "FLC-" + hex.EncodeToString(sum[:6])
}

func fLogIsManualIdentitySource(source string) bool {
	return strings.HasPrefix(source, "keep-forward:") || strings.HasPrefix(source, "use-existing:") || strings.HasPrefix(source, "custom:")
}

func normalizeFLogResolutionScope(scope string) string {
	switch strings.TrimSpace(scope) {
	case "identity-all":
		return "identity-all"
	case "segment":
		return "segment"
	default:
		return "current"
	}
}

func fLogResolutionTargets(session *FLogSession, conflict *FLogIdentityConflict, scope string) (map[int]bool, error) {
	if conflict == nil || len(conflict.ItemIndexes) == 0 {
		return nil, errors.New("身份冲突没有关联消息")
	}
	targets := map[int]bool{}
	scope = normalizeFLogResolutionScope(scope)
	if scope == "current" {
		for _, index := range conflict.ItemIndexes {
			targets[index] = true
		}
		return targets, nil
	}
	if scope == "identity-all" {
		for i := range session.Items {
			if session.Items[i].IdentityKey == conflict.IdentityKey && !session.Items[i].Item.IsDice {
				targets[i] = true
			}
		}
		return targets, nil
	}

	seed := conflict.ItemIndexes[0]
	if seed < 0 || seed >= len(session.Items) {
		return nil, errors.New("身份冲突消息索引无效")
	}
	ordered := make([]int, 0)
	for i := range session.Items {
		if session.Items[i].IdentityKey == conflict.IdentityKey && !session.Items[i].Item.IsDice {
			ordered = append(ordered, i)
		}
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		left, right := session.Items[ordered[i]].Item, session.Items[ordered[j]].Item
		if left.Time != right.Time {
			return left.Time < right.Time
		}
		if left.MessageSeq != right.MessageSeq {
			return left.MessageSeq < right.MessageSeq
		}
		return compareHistoricalMessageID(left.SourceMessageID, right.SourceMessageID) < 0
	})
	position := -1
	for i, index := range ordered {
		if index == seed {
			position = i
			break
		}
	}
	if position < 0 {
		return nil, errors.New("无法定位身份冲突时间段")
	}
	name := NormalizeFLogRoleName(session.Items[seed].OriginalNickname)
	left, right := position, position
	for left > 0 && NormalizeFLogRoleName(session.Items[ordered[left-1]].OriginalNickname) == name {
		left--
	}
	for right+1 < len(ordered) && NormalizeFLogRoleName(session.Items[ordered[right+1]].OriginalNickname) == name {
		right++
	}
	for i := left; i <= right; i++ {
		targets[ordered[i]] = true
	}
	return targets, nil
}

func autoResolveRemainingFLogConflicts(session *FLogSession) int {
	resolved := 0
	for i := range session.Conflicts {
		conflict := &session.Conflicts[i]
		if !fLogConflictIsActive(session, conflict) || conflict.Resolved {
			continue
		}
		for _, index := range conflict.ItemIndexes {
			if index < 0 || index >= len(session.Items) {
				continue
			}
			item := &session.Items[index]
			if item.Excluded || item.ExactDuplicate {
				continue
			}
			item.ResolvedNickname = NormalizeFLogRoleName(item.OriginalNickname)
			item.IdentityStatus = "resolved"
			item.IdentitySource = "auto-keep-forward:current"
		}
		conflict.Resolved = true
		conflict.ResolutionAction = "auto-keep-forward"
		conflict.ResolutionName = NormalizeFLogRoleName(conflict.CurrentNickname)
		resolved++
	}
	return resolved
}

func fLogConflictIsActive(session *FLogSession, conflict *FLogIdentityConflict) bool {
	if conflict == nil {
		return false
	}
	for _, index := range conflict.ItemIndexes {
		if index >= 0 && index < len(session.Items) && !session.Items[index].Excluded && !session.Items[index].ExactDuplicate {
			return true
		}
	}
	return false
}

func fLogAllActiveConflictItemsCovered(session *FLogSession, conflict *FLogIdentityConflict, targets map[int]bool) bool {
	active := false
	for _, index := range conflict.ItemIndexes {
		if index < 0 || index >= len(session.Items) || session.Items[index].Excluded || session.Items[index].ExactDuplicate {
			continue
		}
		active = true
		if !targets[index] {
			return false
		}
	}
	return active
}
