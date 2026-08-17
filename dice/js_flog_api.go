package dice

import (
	"errors"
	"fmt"
	"strings"

	"github.com/dop251/goja"

	"sealdice-core/dice/service"
)

const (
	fLogMinPrivilege    = 50
	fLogMasterPrivilege = 100
)

func registerJSFLogAPI(vm *goja.Runtime, seal *goja.Object, d *Dice) {
	if err := service.InitFLogSessionStore(d.BaseConfig.DataDir); err != nil {
		d.Logger.Warnf("FLog 会话恢复存在问题: %v", err)
	}

	api := vm.NewObject()
	_ = api.Set("beginSession", func(ctx *MsgContext, logName string, createNew bool, minutes int64) (*service.FLogSessionView, error) {
		if err := validateJSFLogPrivilegedContext(ctx, d); err != nil {
			return nil, err
		}
		logName = strings.TrimSpace(logName)
		if err := validateJSFLogName(logName); err != nil {
			return nil, err
		}
		session, err := service.CreateFLogSession(d.DBOperator, service.FLogSessionCreateOptions{
			GroupID: ctx.Group.GroupID, LogName: logName, CreateNew: createNew,
			OwnerUniformID: ctx.Player.UserID, WindowMinutes: minutes,
		})
		if err != nil {
			return nil, err
		}
		setFLogNativeLogOff(ctx.Group, d, session.LogID, session.LogName)
		return session, nil
	})
	_ = api.Set("getOpenSession", func(ctx *MsgContext) (*service.FLogSessionView, error) {
		if err := validateJSFLogGroupContext(ctx, d); err != nil {
			return nil, err
		}
		return service.GetOpenFLogSessionByGroup(ctx.Group.GroupID)
	})
	_ = api.Set("getSession", func(ctx *MsgContext, sessionID string) (*service.FLogSessionView, error) {
		return validateJSFLogSessionGroup(ctx, d, sessionID)
	})
	_ = api.Set("addSubmitter", func(ctx *MsgContext, sessionID, qq string) (*service.FLogSessionView, error) {
		if err := validateJSFLogPrivilegedContext(ctx, d); err != nil {
			return nil, err
		}
		if _, err := validateJSFLogSessionGroup(ctx, d, sessionID); err != nil {
			return nil, err
		}
		return service.AddFLogSubmitter(sessionID, ctx.Player.UserID, int(ctx.PrivilegeLevel), qq)
	})
	_ = api.Set("canSubmit", func(ctx *MsgContext, sessionID string) bool {
		if _, err := validateJSFLogSessionGroup(ctx, d, sessionID); err != nil {
			return false
		}
		return service.FLogCanSubmit(sessionID, ctx.Player.UserID)
	})
	_ = api.Set("stageSource", func(ctx *MsgContext, sessionID string, generation uint64, input service.FLogSourceInput) (*service.FLogSessionView, error) {
		if _, err := validateJSFLogSessionGroup(ctx, d, sessionID); err != nil {
			return nil, err
		}
		input.Submitter = ctx.Player.UserID
		return service.StageFLogSource(d.DBOperator, sessionID, generation, input)
	})
	_ = api.Set("resetTime", func(ctx *MsgContext, sessionID string, minutes int64) (*service.FLogSessionView, error) {
		if err := validateJSFLogPrivilegedContext(ctx, d); err != nil {
			return nil, err
		}
		if _, err := validateJSFLogSessionGroup(ctx, d, sessionID); err != nil {
			return nil, err
		}
		return service.ResetFLogIngestWindow(sessionID, ctx.Player.UserID, int(ctx.PrivilegeLevel), minutes)
	})
	_ = api.Set("resetStaging", func(ctx *MsgContext, sessionID string) (*service.FLogSessionView, error) {
		if err := validateJSFLogPrivilegedContext(ctx, d); err != nil {
			return nil, err
		}
		if _, err := validateJSFLogSessionGroup(ctx, d, sessionID); err != nil {
			return nil, err
		}
		return service.ResetFLogStaging(sessionID, ctx.Player.UserID, int(ctx.PrivilegeLevel))
	})
	_ = api.Set("commitSession", func(ctx *MsgContext, sessionID string) (service.HistoricalLogImportResult, error) {
		if err := validateJSFLogPrivilegedContext(ctx, d); err != nil {
			return service.HistoricalLogImportResult{}, err
		}
		session, err := validateJSFLogSessionGroup(ctx, d, sessionID)
		if err != nil {
			return service.HistoricalLogImportResult{}, err
		}
		if service.NormalizeFLogUniformID(ctx.Player.UserID) != session.OwnerUniformID && ctx.PrivilegeLevel < fLogMasterPrivilege {
			return service.HistoricalLogImportResult{}, errors.New("只有会话开启者或骰主可以提交")
		}
		result, err := service.CommitFLogSession(d.DBOperator, sessionID)
		if err != nil {
			return result, err
		}
		setFLogNativeLogOff(ctx.Group, d, session.LogID, session.LogName)
		return result, nil
	})
	_ = api.Set("discardSession", func(ctx *MsgContext, sessionID string) (*service.FLogSessionView, error) {
		if err := validateJSFLogPrivilegedContext(ctx, d); err != nil {
			return nil, err
		}
		session, err := validateJSFLogSessionGroup(ctx, d, sessionID)
		if err != nil {
			return nil, err
		}
		out, err := service.DiscardFLogSession(sessionID, ctx.Player.UserID, int(ctx.PrivilegeLevel))
		if err != nil {
			return nil, err
		}
		setFLogNativeLogOff(ctx.Group, d, session.LogID, session.LogName)
		return out, nil
	})
	_ = api.Set("history", func(ctx *MsgContext, limit int) ([]service.HistoricalLogBatchInfo, error) {
		if err := validateJSFLogPrivilegedContext(ctx, d); err != nil {
			return nil, err
		}
		return service.LogListHistoricalBatches(d.DBOperator, ctx.Group.GroupID, limit)
	})
	_ = api.Set("undo", func(ctx *MsgContext, batchID string) (service.HistoricalLogUndoResult, error) {
		if err := validateJSFLogPrivilegedContext(ctx, d); err != nil {
			return service.HistoricalLogUndoResult{}, err
		}
		return service.LogUndoHistoricalBatchForGroup(d.DBOperator, batchID, ctx.Group.GroupID)
	})
	_ = api.Set("webUIPath", func(sessionID string) string {
		return "/flog/#/session/" + strings.TrimSpace(sessionID)
	})

	_ = seal.Set("flog", api)
}

// SetFLogNativeLogOff is shared by the JS and authenticated WebUI commit paths.
// Historical import and live logging are separate actions; FLog never turns the
// native logger on implicitly.
func SetFLogNativeLogOff(d *Dice, groupID string, logID uint64, logName string) error {
	group, ok := d.ImSession.ServiceAtNew.Load(strings.TrimSpace(groupID))
	if !ok || group == nil {
		return errors.New("目标群状态不存在")
	}
	setFLogNativeLogOff(group, d, logID, logName)
	return nil
}

func setFLogNativeLogOff(group *GroupInfo, d *Dice, logID uint64, logName string) {
	if group == nil {
		return
	}
	group.SetLogState(logID, strings.TrimSpace(logName), false)
	group.MarkDirty(d)
}

func validateJSFLogGroupContext(ctx *MsgContext, d *Dice) error {
	if ctx == nil || ctx.Dice == nil || ctx.Dice != d {
		return errors.New("无效的 SealDice 消息上下文")
	}
	if ctx.IsPrivate || ctx.Group == nil {
		return errors.New("FLog 只能在群聊中使用")
	}
	return nil
}

func validateJSFLogSessionGroup(ctx *MsgContext, d *Dice, sessionID string) (*service.FLogSessionView, error) {
	if err := validateJSFLogGroupContext(ctx, d); err != nil {
		return nil, err
	}
	session, err := service.GetFLogSession(sessionID)
	if err != nil {
		return nil, err
	}
	if session.GroupID != ctx.Group.GroupID {
		return nil, errors.New("FLog 会话不属于当前群")
	}
	return session, nil
}

func validateJSFLogPrivilegedContext(ctx *MsgContext, d *Dice) error {
	if err := validateJSFLogGroupContext(ctx, d); err != nil {
		return err
	}
	if ctx.PrivilegeLevel < fLogMinPrivilege {
		return errors.New("权限不足，需要群管理、群主或骰主权限")
	}
	return nil
}

func validateJSFLogName(logName string) error {
	if logName == "" {
		return errors.New("日志名不能为空")
	}
	if len([]rune(logName)) > 100 {
		return errors.New("日志名过长")
	}
	for _, r := range logName {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("日志名包含控制字符 U+%04X", r)
		}
	}
	return nil
}
