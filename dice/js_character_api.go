package dice

import (
	"strings"
	"time"
	"unicode/utf8"
)

const jsCharacterNameMaxBytes = 90

// JsCharacterEnsureBindResult is intentionally small: JavaScript can choose a
// name, but cannot choose an owner, group, character ID, or sheet type.
type JsCharacterEnsureBindResult struct {
	OK      bool   `jsbind:"ok"`
	Created bool   `jsbind:"created"`
	CardID  string `jsbind:"cardId"`
	Name    string `jsbind:"name"`
	Error   string `jsbind:"error"`
}

func jsCharacterEnsureBindError(message string) *JsCharacterEnsureBindResult {
	return &JsCharacterEnsureBindResult{Error: message}
}

func normalizeJsCharacterName(raw string) (string, string) {
	if !utf8.ValidString(raw) {
		return "", "角色名不是有效的 UTF-8 文本"
	}

	name := strings.TrimSpace(raw)
	name = strings.ReplaceAll(name, "\r", "")
	name = strings.ReplaceAll(name, "\n", "")
	name = strings.TrimSpace(name)
	if name == "" {
		return "", "角色名不能为空"
	}
	if strings.ContainsRune(name, '\x00') {
		return "", "角色名不能包含 NUL 字符"
	}

	// .pc 的现有名字入口使用 90-byte 上限。这里保持同一上限，但在 UTF-8
	// rune 边界处回退，避免把多字节中文截成非法字符串。
	if len(name) > jsCharacterNameMaxBytes {
		end := jsCharacterNameMaxBytes
		for end > 0 && !utf8.ValidString(name[:end]) {
			end--
		}
		name = name[:end]
	}
	return name, ""
}

// JsCharacterEnsureAndBind reuses SealDice's current character service path:
// lookup by current owner + exact name, create when absent, then bind to the
// current group/session. It deliberately does not add stronger concurrency or
// uniqueness semantics than the built-in character management flow.
func (d *Dice) JsCharacterEnsureAndBind(ctx *MsgContext, rawName string) *JsCharacterEnsureBindResult {
	if d == nil || d.AttrsManager == nil {
		return jsCharacterEnsureBindError("人物卡管理器尚未初始化")
	}
	if ctx == nil || ctx.Dice == nil || ctx.Dice != d {
		return jsCharacterEnsureBindError("消息上下文无效或不属于当前骰子实例")
	}
	if ctx.Player == nil || ctx.Group == nil {
		return jsCharacterEnsureBindError("当前上下文缺少玩家或群组信息")
	}
	if strings.TrimSpace(ctx.Player.UserID) == "" {
		return jsCharacterEnsureBindError("当前上下文缺少玩家 ID")
	}
	if strings.TrimSpace(ctx.Group.GroupID) == "" {
		return jsCharacterEnsureBindError("当前上下文缺少群组/会话 ID")
	}

	name, validationError := normalizeJsCharacterName(rawName)
	if validationError != "" {
		return jsCharacterEnsureBindError(validationError)
	}

	ownerID := ctx.Player.UserID
	groupID := ctx.Group.GroupID
	cardID, err := d.AttrsManager.CharIdGetByName(ownerID, name)
	if err != nil {
		return jsCharacterEnsureBindError("查询人物卡失败: " + err.Error())
	}

	created := false
	if cardID == "" {
		item, createErr := d.AttrsManager.CharNew(ownerID, name, ctx.Group.System)
		if createErr != nil {
			return jsCharacterEnsureBindError("创建人物卡失败: " + createErr.Error())
		}
		if item == nil || item.Id == "" {
			return jsCharacterEnsureBindError("创建人物卡失败: 未返回有效人物卡 ID")
		}
		cardID = item.Id
		created = true
	}

	if err = d.AttrsManager.CharBind(cardID, groupID, ownerID); err != nil {
		return jsCharacterEnsureBindError("绑定人物卡失败: " + err.Error())
	}

	// Keep current-player state identical to .pc new/tag after a successful bind.
	ctx.Player.Name = name
	ctx.Player.UpdatedAtTime = time.Now().Unix()
	ctx.Group.MarkDirty(ctx.Dice)

	return &JsCharacterEnsureBindResult{
		OK:      true,
		Created: created,
		CardID:  cardID,
		Name:    name,
	}
}
