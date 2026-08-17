package api

import (
	"embed"
	"io/fs"
	"net/http"
	"strconv"
	"strings"

	"github.com/labstack/echo/v4"

	"sealdice-core/dice"
	"sealdice-core/dice/service"
)

//go:embed flog_ui/*
var fLogUI embed.FS

func bindFLogAPI(e *echo.Echo, prefix string) {
	if err := service.InitFLogSessionStore(myDice.BaseConfig.DataDir); err != nil {
		myDice.Logger.Warnf("FLog 会话恢复存在问题: %v", err)
	}
	if err := service.EnsureHistoricalImportSchema(myDice.DBOperator); err != nil {
		myDice.Logger.Warnf("FLog 历史导入表初始化失败: %v", err)
	}

	e.GET("/flog", serveFLogIndex)
	e.GET("/flog/", serveFLogIndex)
	e.GET("/flog/app.js", serveFLogAsset("app.js", "application/javascript; charset=utf-8"))
	e.GET("/flog/style.css", serveFLogAsset("style.css", "text/css; charset=utf-8"))

	e.GET(prefix+"/flog/sessions", func(c echo.Context) error {
		if !fLogRequireAuth(c) {
			return nil
		}
		return c.JSON(http.StatusOK, map[string]interface{}{"ok": true, "sessions": service.ListFLogSessions()})
	})
	e.GET(prefix+"/flog/session/:id", func(c echo.Context) error {
		if !fLogRequireAuth(c) {
			return nil
		}
		session, err := service.GetFLogSession(c.Param("id"))
		if err != nil {
			return fLogError(c, http.StatusNotFound, err)
		}
		return c.JSON(http.StatusOK, map[string]interface{}{"ok": true, "session": session})
	})
	e.GET(prefix+"/flog/session/:id/messages", func(c echo.Context) error {
		if !fLogRequireAuth(c) {
			return nil
		}
		page, _ := strconv.Atoi(c.QueryParam("page"))
		pageSize, _ := strconv.Atoi(c.QueryParam("pageSize"))
		items, total, err := service.GetFLogMessages(c.Param("id"), page, pageSize)
		if err != nil {
			return fLogError(c, http.StatusNotFound, err)
		}
		return c.JSON(http.StatusOK, map[string]interface{}{"ok": true, "items": items, "total": total})
	})
	e.GET(prefix+"/flog/session/:id/conflicts", func(c echo.Context) error {
		if !fLogRequireAuth(c) {
			return nil
		}
		conflicts, err := service.GetFLogConflicts(c.Param("id"))
		if err != nil {
			return fLogError(c, http.StatusNotFound, err)
		}
		return c.JSON(http.StatusOK, map[string]interface{}{"ok": true, "conflicts": conflicts})
	})
	e.GET(prefix+"/flog/session/:id/sources", func(c echo.Context) error {
		if !fLogRequireAuth(c) {
			return nil
		}
		sources, err := service.GetFLogSources(c.Param("id"))
		if err != nil {
			return fLogError(c, http.StatusNotFound, err)
		}
		return c.JSON(http.StatusOK, map[string]interface{}{"ok": true, "sources": sources})
	})
	e.POST(prefix+"/flog/session/:id/resolve", func(c echo.Context) error {
		if !fLogRequireAuth(c) {
			return nil
		}
		var req service.FLogConflictResolution
		if err := c.Bind(&req); err != nil {
			return fLogError(c, http.StatusBadRequest, err)
		}
		session, err := service.ResolveFLogConflict(c.Param("id"), req)
		if err != nil {
			return fLogError(c, http.StatusConflict, err)
		}
		return c.JSON(http.StatusOK, map[string]interface{}{"ok": true, "session": session})
	})
	e.POST(prefix+"/flog/session/:id/exclude", func(c echo.Context) error {
		if !fLogRequireAuth(c) {
			return nil
		}
		var req struct {
			ItemIndex int   `json:"itemIndex"`
			Excluded  bool  `json:"excluded"`
			Version   int64 `json:"version"`
		}
		if err := c.Bind(&req); err != nil {
			return fLogError(c, http.StatusBadRequest, err)
		}
		session, err := service.SetFLogItemExcluded(c.Param("id"), req.ItemIndex, req.Excluded, req.Version)
		if err != nil {
			return fLogError(c, http.StatusConflict, err)
		}
		return c.JSON(http.StatusOK, map[string]interface{}{"ok": true, "session": session})
	})
	e.POST(prefix+"/flog/session/:id/reset-time", func(c echo.Context) error {
		if !fLogRequireAuth(c) {
			return nil
		}
		var req struct {
			Minutes int64 `json:"minutes"`
		}
		if err := c.Bind(&req); err != nil {
			return fLogError(c, http.StatusBadRequest, err)
		}
		session, err := service.ResetFLogIngestWindow(c.Param("id"), "", 100, req.Minutes)
		if err != nil {
			return fLogError(c, http.StatusConflict, err)
		}
		return c.JSON(http.StatusOK, map[string]interface{}{"ok": true, "session": session})
	})
	e.POST(prefix+"/flog/session/:id/reset-staging", func(c echo.Context) error {
		if !fLogRequireAuth(c) {
			return nil
		}
		session, err := service.ResetFLogStaging(c.Param("id"), "", 100)
		if err != nil {
			return fLogError(c, http.StatusConflict, err)
		}
		return c.JSON(http.StatusOK, map[string]interface{}{"ok": true, "session": session})
	})
	e.POST(prefix+"/flog/session/:id/commit", func(c echo.Context) error {
		if !fLogRequireAuth(c) {
			return nil
		}
		session, err := service.GetFLogSession(c.Param("id"))
		if err != nil {
			return fLogError(c, http.StatusNotFound, err)
		}
		result, err := service.CommitFLogSession(myDice.DBOperator, c.Param("id"))
		if err != nil {
			return fLogError(c, http.StatusConflict, err)
		}
		warning := ""
		if err := dice.SetFLogNativeLogOff(myDice, session.GroupID, session.LogID, session.LogName); err != nil {
			warning = err.Error()
		}
		return c.JSON(http.StatusOK, map[string]interface{}{"ok": true, "result": result, "warning": warning})
	})
	e.POST(prefix+"/flog/session/:id/discard", func(c echo.Context) error {
		if !fLogRequireAuth(c) {
			return nil
		}
		session, err := service.GetFLogSession(c.Param("id"))
		if err != nil {
			return fLogError(c, http.StatusNotFound, err)
		}
		out, err := service.DiscardFLogSession(c.Param("id"), "", 100)
		if err != nil {
			return fLogError(c, http.StatusConflict, err)
		}
		warning := ""
		if err := dice.SetFLogNativeLogOff(myDice, session.GroupID, session.LogID, session.LogName); err != nil {
			warning = err.Error()
		}
		return c.JSON(http.StatusOK, map[string]interface{}{"ok": true, "session": out, "warning": warning})
	})
	e.GET(prefix+"/flog/batches", func(c echo.Context) error {
		if !fLogRequireAuth(c) {
			return nil
		}
		limit, _ := strconv.Atoi(c.QueryParam("limit"))
		batches, err := service.LogListHistoricalBatches(myDice.DBOperator, strings.TrimSpace(c.QueryParam("groupId")), limit)
		if err != nil {
			return fLogError(c, http.StatusInternalServerError, err)
		}
		return c.JSON(http.StatusOK, map[string]interface{}{"ok": true, "batches": batches})
	})
	e.POST(prefix+"/flog/batch/:id/undo", func(c echo.Context) error {
		if !fLogRequireAuth(c) {
			return nil
		}
		result, err := service.LogUndoHistoricalBatch(myDice.DBOperator, c.Param("id"))
		if err != nil {
			return fLogError(c, http.StatusConflict, err)
		}
		return c.JSON(http.StatusOK, map[string]interface{}{"ok": true, "result": result})
	})
}

func fLogRequireAuth(c echo.Context) bool {
	if doAuth(c) {
		return true
	}
	_ = c.JSON(http.StatusForbidden, map[string]interface{}{"ok": false, "error": "未登录或 token 已失效"})
	return false
}

func fLogError(c echo.Context, status int, err error) error {
	return c.JSON(status, map[string]interface{}{"ok": false, "error": err.Error()})
}

func serveFLogIndex(c echo.Context) error {
	data, err := fs.ReadFile(fLogUI, "flog_ui/index.html")
	if err != nil {
		return err
	}
	return c.Blob(http.StatusOK, "text/html; charset=utf-8", data)
}

func serveFLogAsset(name, contentType string) echo.HandlerFunc {
	return func(c echo.Context) error {
		data, err := fs.ReadFile(fLogUI, "flog_ui/"+name)
		if err != nil {
			return echo.ErrNotFound
		}
		return c.Blob(http.StatusOK, contentType, data)
	}
}
