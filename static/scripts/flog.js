// ==UserScript==
// @name         SealDice FLog
// @author       Aki & ChatGPT
// @version      1.0.0
// @description  从 SnowLuma / OneBot 合并转发补录历史日志，保留 RAW 来源并支持 24h 可恢复审阅、身份时间线、批次撤销与幂等提交。
// @license      MIT
// ==/UserScript==

(() => {
  'use strict';

  const EXT_NAME = 'flog';
  const VERSION = '1.0.0';
  const DEFAULT_API = 'http://127.0.0.1:3000';
  const DEFAULT_WEBUI = 'http://127.0.0.1:3211';
  const DEFAULT_WINDOW_MINUTES = 10;
  const DEFAULT_MAX_DEPTH = 8;
  const DEFAULT_MAX_NODES = 5000;
  const DEFAULT_MAX_REQUESTS = 100;
  const RA_PAIR_SECONDS = 15;

  let ext = seal.ext.find(EXT_NAME);
  if (ext) return;
  ext = seal.ext.new(EXT_NAME, 'Aki & ChatGPT', VERSION);
  ext.autoActive = true;

  function reply(ctx, msg, text) {
    seal.replyToSender(ctx, msg, String(text));
  }

  function isGroup(ctx) {
    return !!(ctx && !ctx.isPrivate && ctx.group && ctx.group.groupId);
  }

  function hasPrivilege(ctx) {
    return Number((ctx && ctx.privilegeLevel) || 0) >= 50;
  }

  function operatorID(ctx) {
    return String((ctx && ctx.player && ctx.player.userId) || '');
  }

  function normalizeQQ(value) {
    const match = String(value || '').trim().match(/^(?:QQ:)?(\d+)$/i);
    return match ? match[1] : '';
  }

  function groupNumber(value) {
    const match = String(value || '').match(/(\d+)$/);
    return match ? match[1] : String(value || '');
  }

  function normalizeTime(value) {
    const number = Number(value || 0);
    return number >= 1e12 ? Math.floor(number / 1000) : Math.floor(number);
  }

  function getConfigString(key, fallback) {
    try {
      const value = seal.ext.getStringConfig(ext, key);
      return value == null || String(value) === '' ? fallback : String(value);
    } catch (_) {
      return fallback;
    }
  }

  function getConfigInt(key, fallback) {
    try {
      const value = Number(seal.ext.getIntConfig(ext, key));
      return Number.isFinite(value) ? value : fallback;
    } catch (_) {
      return fallback;
    }
  }

  function config() {
    return {
      api: getConfigString('SnowLuma API 地址', DEFAULT_API).replace(/\/+$/, ''),
      webui: getConfigString('SealDice WebUI 地址', DEFAULT_WEBUI).replace(/\/+$/, ''),
      token: getConfigString('SnowLuma Access Token', ''),
      minutes: Math.max(1, Math.min(1440, getConfigInt('补录窗口分钟数', DEFAULT_WINDOW_MINUTES))),
      maxDepth: Math.max(1, Math.min(32, getConfigInt('最大嵌套深度', DEFAULT_MAX_DEPTH))),
      maxNodes: Math.max(1, Math.min(20000, getConfigInt('最大消息节点数', DEFAULT_MAX_NODES))),
      maxRequests: Math.max(1, Math.min(1000, getConfigInt('最大 HTTP 请求数', DEFAULT_MAX_REQUESTS))),
    };
  }

  function extraDiceQQSet() {
    return new Set(
      getConfigString('其他骰子QQ列表', '')
        .split(/[\s,，;；]+/)
        .map(normalizeQQ)
        .filter(Boolean),
    );
  }

  function assertCore() {
    if (
      !seal.flog ||
      typeof seal.flog.beginSession !== 'function' ||
      typeof seal.flog.stageSource !== 'function' ||
      typeof seal.flog.commitSession !== 'function'
    ) {
      throw new Error('当前 SealDice Core 未包含 FLog Core API。');
    }
  }

  function currentLogName(ctx) {
    try {
      return String(ctx.group.logCurName || '').trim();
    } catch (_) {
      return '';
    }
  }

  function sessionIdOf(session) {
    return String((session && session.sessionId) || '').trim();
  }

  function ensureSession(session) {
    if (!sessionIdOf(session)) {
      throw new Error('Core 返回的 FLog 会话缺少 sessionId。');
    }
    return session;
  }

  function errorText(error) {
    return error && error.message ? error.message : String(error);
  }

  function pad2(value) {
    const number = Math.trunc(Number(value) || 0);
    return number < 10 ? `0${number}` : String(number);
  }

  function formatTime(timestamp) {
    const number = Number(timestamp);
    if (!Number.isFinite(number) || number <= 0) return '未知';
    const date = new Date(number * 1000 + 8 * 60 * 60 * 1000);
    if (!Number.isFinite(date.getTime())) return '未知';
    return `${date.getUTCFullYear()}/${pad2(date.getUTCMonth() + 1)}/${pad2(date.getUTCDate())} ${pad2(date.getUTCHours())}:${pad2(date.getUTCMinutes())}:${pad2(date.getUTCSeconds())}`;
  }

  function webUIRootURL() {
    return `${config().webui}/flog/`;
  }

  function webUISessionURL(session) {
    return `${config().webui}/flog/#/session/${encodeURIComponent(sessionIdOf(ensureSession(session)))}`;
  }

  function segmentData(segment) {
    return segment && segment.data && typeof segment.data === 'object' ? segment.data : segment || {};
  }

  function findForwardIds(segments) {
    const result = [];
    for (const segment of Array.isArray(segments) ? segments : []) {
      const data = segmentData(segment);
      if (segment && segment.type === 'forward' && data.id) result.push(String(data.id));
    }
    return result;
  }

  function formatSegment(segment) {
    if (!segment || typeof segment !== 'object') return '';
    const type = String(segment.type || 'unknown');
    const data = segmentData(segment);
    switch (type) {
      case 'text':
        return String(data.text || '');
      case 'at':
        return `[CQ:at,qq=${String(data.qq || data.user_id || '')}]`;
      case 'image':
        return '[图片]';
      case 'file': {
        const name = String(data.name || data.file || '未命名文件');
        const size = Number(data.file_size || data.size || 0);
        return size > 0 ? `[文件：${name}，${size} 字节]` : `[文件：${name}]`;
      }
      case 'reply':
      case 'forward':
        return '';
      case 'face':
        return `[表情：${String(data.id || '')}]`;
      case 'record':
        return '[语音]';
      case 'video':
        return '[视频]';
      case 'json':
        return '[JSON消息]';
      case 'xml':
        return '[XML消息]';
      default:
        return `[${type}]`;
    }
  }

  function formatSegments(segments) {
    return (Array.isArray(segments) ? segments : []).map(formatSegment).join('');
  }

  function compareMessageId(left, right) {
    left = String(left || '').trim();
    right = String(right || '').trim();
    if (/^\d+$/.test(left) && /^\d+$/.test(right)) {
      const a = left.replace(/^0+/, '') || '0';
      const b = right.replace(/^0+/, '') || '0';
      if (a.length !== b.length) return a.length - b.length;
      if (a !== b) return a < b ? -1 : 1;
      return 0;
    }
    return left.localeCompare(right);
  }

  async function callOneBot(action, params, state, rawKind, rawRef) {
    state.requests += 1;
    if (state.requests > state.maxRequests) {
      throw new Error(`HTTP 请求数超过上限 ${state.maxRequests}`);
    }
    const current = config();
    const headers = { 'Content-Type': 'application/json' };
    if (current.token) headers.Authorization = `Bearer ${current.token}`;

    const response = await fetch(`${current.api}/${action}`, {
      method: 'POST',
      headers,
      body: JSON.stringify(params || {}),
    });
    const text = await response.text();
    const payloadIndex = state.rawPayloads.length;
    state.rawPayloads.push({ kind: rawKind || action, ref: String(rawRef || ''), body: text });

    let json;
    try {
      json = JSON.parse(text);
    } catch (_) {
      throw new Error(`${action} 返回非 JSON：HTTP ${response.status} ${text.slice(0, 200)}`);
    }
    if (!response.ok || json.status !== 'ok' || Number(json.retcode || 0) !== 0) {
      throw new Error(`${action} 调用失败：HTTP ${response.status} ${JSON.stringify(json).slice(0, 500)}`);
    }
    return { json, payloadIndex };
  }

  async function inspectOuter(rawId) {
    const state = {
      requests: 0,
      maxRequests: config().maxRequests,
      rawPayloads: [],
    };
    let result;
    try {
      result = await callOneBot(
        'get_msg',
        { message_id: Number(rawId) },
        state,
        'onebot.get_msg',
        String(rawId),
      );
    } catch (error) {
      error.flogState = state;
      throw error;
    }
    const segments = result.json && result.json.data && Array.isArray(result.json.data.message)
      ? result.json.data.message
      : [];
    return { forwardIds: findForwardIds(segments), state };
  }

  async function parseForwardSource(ctx, outerRawId, forwardIds, state) {
    const current = config();
    state.maxRequests = current.maxRequests;
    state.maxNodes = current.maxNodes;
    state.maxDepth = current.maxDepth;
    state.nodes = 0;
    state.visited = new Set();
    state.stack = new Set();
    state.leaves = [];
    state.errors = [];

    function addError(path, forwardId, stage, error) {
      state.errors.push({
        nestedPath: path.join('.'),
        forwardId: String(forwardId || ''),
        stage,
        error: errorText(error),
      });
    }

    async function expand(forwardId, depth, path) {
      forwardId = String(forwardId || '');
      if (depth > state.maxDepth) {
        addError(path, forwardId, 'depth_limit', `嵌套超过 ${state.maxDepth} 层`);
        return;
      }
      if (state.stack.has(forwardId)) {
        addError(path, forwardId, 'cycle', '检测到循环 forwardId');
        return;
      }
      if (state.visited.has(forwardId)) return;

      state.visited.add(forwardId);
      state.stack.add(forwardId);
      try {
        let response;
        try {
          response = await callOneBot(
            'get_forward_msg',
            { id: forwardId },
            state,
            'onebot.get_forward_msg',
            forwardId,
          );
        } catch (error) {
          addError(path, forwardId, 'get_forward_msg', error);
          return;
        }
        const messages = response.json && response.json.data && Array.isArray(response.json.data.messages)
          ? response.json.data.messages
          : null;
        if (!messages) {
          addError(path, forwardId, 'invalid_payload', 'get_forward_msg 未返回 messages 数组');
          return;
        }
        if (messages.length === 0) {
          addError(path, forwardId, 'empty_forward', '合并转发为空或已失效');
          return;
        }

        for (let i = 0; i < messages.length; i += 1) {
          state.nodes += 1;
          const nodePath = path.concat(i + 1);
          if (state.nodes > state.maxNodes) {
            addError(nodePath, forwardId, 'node_limit', `消息节点超过上限 ${state.maxNodes}`);
            return;
          }

          const node = messages[i] || {};
          const segments = Array.isArray(node.message)
            ? node.message
            : Array.isArray(node.content) ? node.content : [];
          const text = formatSegments(segments);
          if (text) {
            state.leaves.push({
              selfId: Number(node.self_id || 0),
              userId: Number(node.user_id || 0),
              time: normalizeTime(node.time),
              messageId: String(node.message_id ?? node.real_id ?? ''),
              messageSeq: Number(node.message_seq || 0),
              nodeOrder: state.leaves.length,
              sourceGroupId: String(node.group_id || ''),
              nickname: String(
                node.sender && (node.sender.card || node.sender.nickname)
                  ? node.sender.card || node.sender.nickname
                  : node.user_id || '未知用户',
              ),
              text,
              payloadIndex: response.payloadIndex,
              nodePath,
            });
          }

          const nested = findForwardIds(segments);
          for (let j = 0; j < nested.length; j += 1) {
            await expand(nested[j], depth + 1, nodePath.concat(j + 1));
          }
        }
      } finally {
        state.stack.delete(forwardId);
      }
    }

    for (let i = 0; i < forwardIds.length; i += 1) {
      await expand(forwardIds[i], 0, [i + 1]);
    }

    return {
      outerRef: { platform: 'QQ', id: String(outerRawId) },
      submitter: operatorID(ctx),
      complete: state.errors.length === 0,
      rawPayloads: state.rawPayloads,
      items: convertLeaves(ctx, state.leaves, String(outerRawId)),
      errors: state.errors,
    };
  }

  function convertLeaves(ctx, leaves, outerRawId) {
    const result = [];
    const extraDice = extraDiceQQSet();
    const targetGroup = groupNumber(ctx.group.groupId);
    leaves.sort(
      (a, b) => a.time - b.time ||
        a.messageSeq - b.messageSeq ||
        compareMessageId(a.messageId, b.messageId) ||
        a.nodeOrder - b.nodeOrder,
    );

    for (const leaf of leaves) {
      if (leaf.time <= 0 || !String(leaf.text).trim()) continue;
      const qq = normalizeQQ(leaf.userId);
      const sourceGroup = groupNumber(leaf.sourceGroupId);
      const isDice =
        (Number(leaf.userId) === Number(leaf.selfId) && Number(leaf.selfId) !== 0) ||
        extraDice.has(qq);
      const realRawMsgId = sourceGroup && sourceGroup === targetGroup && leaf.messageId
        ? String(leaf.messageId)
        : '';
      const messageRef = leaf.messageId
        ? { platform: 'QQ', id: String(leaf.messageId) }
        : null;

      result.push({
        nickname: leaf.nickname || qq || '未知用户',
        imUserId: qq,
        uniformId: qq ? `QQ:${qq}` : '',
        time: leaf.time,
        message: leaf.text,
        isDice,
        commandId: 0,
        commandInfo: null,
        rawMsgId: realRawMsgId,
        messageRef,
        origin: {
          sourceGroupId: sourceGroup,
          container: { platform: 'QQ', id: String(outerRawId) },
          payloadIndex: leaf.payloadIndex,
          nodePath: leaf.nodePath,
        },
        messageSeq: Number.isFinite(leaf.messageSeq) ? leaf.messageSeq : 0,
        sourceMessageId: String(leaf.messageId),
        nodeOrder: leaf.nodeOrder,
      });
    }
    parseRA(result);
    return result;
  }

  function normalizeCommand(text) {
    return String(text || '').replace(/[。．]/g, '.').replace(/[：]/g, ':').trim();
  }

  function parseRACommand(text) {
    const match = normalizeCommand(text).match(/^\.(?:ra|rc)\b\s*(.*)$/i);
    if (!match || !match[1].trim()) return null;
    let rest = match[1].trim().replace(/^(?:b|p)\s*\d*\s+/i, '').trim();
    let skill = rest;
    let target = 0;
    let parts = rest.match(/^(.+?)\s+(\d{1,3})$/) || rest.match(/^(.+?)(\d{1,3})$/);
    if (parts) {
      skill = parts[1].trim();
      target = Number(parts[2]);
    } else {
      parts = rest.match(/^(\d{1,3})\s+(.+)$/);
      if (parts) {
        target = Number(parts[1]);
        skill = parts[2].trim();
      }
    }
    return skill ? { skill, target } : null;
  }

  function parseRAResponse(text, fallbackTarget) {
    const normalized = normalizeCommand(text);
    const fraction = normalized.match(/(\d{1,3})\s*\/\s*(\d{1,3})/);
    let roll = 0;
    let target = Number(fallbackTarget || 0);
    if (fraction) {
      roll = Number(fraction[1]);
      target = Number(fraction[2]);
    } else {
      const match = normalized.match(/(?:D100|1D100|检定|骰点|结果)[^\d]{0,12}(\d{1,3})/i) ||
        normalized.match(/(\d{1,3})[^\d]{0,8}(?:大成功|极难成功|困难成功|成功|失败|大失败)/);
      if (match) roll = Number(match[1]);
    }
    let rank = null;
    if (/大成功/.test(normalized)) rank = 4;
    else if (/极难成功/.test(normalized)) rank = 3;
    else if (/困难成功/.test(normalized)) rank = 2;
    else if (/大失败/.test(normalized)) rank = -1;
    else if (/成功/.test(normalized)) rank = 1;
    else if (/失败/.test(normalized)) rank = 0;
    else if (roll && target) rank = roll <= target ? 1 : 0;
    return roll && rank !== null ? { roll, target, rank } : null;
  }

  function parseRA(items) {
    const pending = [];
    for (const item of items) {
      if (!item.isDice) {
        const command = parseRACommand(item.message);
        if (command) pending.push({ item, command, used: false });
        continue;
      }
      const candidates = pending.filter(
        (entry) => !entry.used &&
          entry.item.origin.sourceGroupId === item.origin.sourceGroupId &&
          item.time - entry.item.time >= 0 &&
          item.time - entry.item.time <= RA_PAIR_SECONDS,
      );
      if (candidates.length !== 1) continue;
      const candidate = candidates[0];
      const response = parseRAResponse(item.message, candidate.command.target);
      if (!response) continue;

      candidate.used = true;
      const commandID = Number(candidate.item.sourceMessageId);
      item.commandId = Number.isFinite(commandID) ? commandID : 0;
      item.commandInfo = {
        rule: 'coc7',
        cmd: 'ra',
        pcName: candidate.item.nickname,
        items: [{
          expr1: 'D100',
          expr2: candidate.command.skill,
          outcome: response.roll,
          attrVal: response.target,
          checkVal: response.target,
          rank: response.rank,
        }],
      };
    }
    for (const entry of pending) {
      if (!entry.used) entry.item.raTextOnly = true;
    }
  }

  function sessionText(session) {
    ensureSession(session);
    const summary = session.summary || {};
    return [
      `会话：${session.sessionId}`,
      `目标日志：${session.logName || ''}`,
      `状态：${session.phase || ''}`,
      `目前参与者：${(session.allowedSubmitters || []).join('、')}`,
      `外层转发：${summary.sources || 0}（不完整 ${summary.incompleteSources || 0}）`,
      `解析消息：${summary.messages || 0}`,
      `预计新增：${summary.expectedInsert || 0}`,
      `精确重复：${summary.exactDuplicates || 0}`,
      `疑似重复：${summary.suspectedDuplicates || 0}`,
      `身份冲突：${summary.identityConflicts || 0}`,
      `检定骰点：${summary.raComplete || 0}，正文：${summary.raTextOnly || 0}`,
      `失败数：${summary.forwardErrors || 0}`,
      `时间范围：${formatTime(summary.firstTime)} ～ ${formatTime(summary.lastTime)}`,
      '',
      `审阅页面：${webUISessionURL(session)}`,
    ].join('\n');
  }

  function requirePrivileged(ctx, msg) {
    if (!isGroup(ctx)) {
      reply(ctx, msg, '该指令只能在群聊中使用。');
      return false;
    }
    if (!hasPrivilege(ctx)) {
      reply(ctx, msg, '权限不足，需要群管理、群主或骰主权限。');
      return false;
    }
    return true;
  }

  function openSession(ctx) {
    return ensureSession(seal.flog.getOpenSession(ctx));
  }

  function startSession(ctx, msg, logName, createNew) {
    const session = ensureSession(seal.flog.beginSession(ctx, logName, createNew, config().minutes));
    const verb = createNew ? '已新建日志并开启补录窗口' : '已开启日志补录窗口';
    reply(ctx, msg, [
      `${verb}：「${logName}」`,
      `目前参与者：${(session.allowedSubmitters || []).join('、')}`,
      '仅识别合并转发内容；原生 .log 保持关闭。',
      `.flog add <QQ号> - 增加参与补录者`,
      `.flog off - 关闭补录窗口并立刻删除未提交内容`,
      `.flog commit - 提交已解析日志`,
      `审阅页面：${webUISessionURL(session)}`,
    ].join('\n'));
  }

  function executeFLogCommand(ctx, msg, args) {
    if (!requirePrivileged(ctx, msg)) return seal.ext.newCmdExecuteResult(true);
    try {
      assertCore();
      const action = String(args.getArgN(1) || 'status').toLowerCase();
      if (action === 'new') {
        const name = String(args.getArgN(2) || '').trim();
        if (!name) throw new Error('格式：.flog new <日志名>');
        startSession(ctx, msg, name, true);
      } else if (action === 'on') {
        const name = String(args.getArgN(2) || currentLogName(ctx)).trim();
        if (!name) throw new Error('请指定日志名：.flog on <日志名>');
        startSession(ctx, msg, name, false);
      } else if (action === 'add') {
        const qq = normalizeQQ(args.getArgN(2));
        if (!qq) throw new Error('格式：.flog add <QQ号>');
        const session = openSession(ctx);
        const updated = ensureSession(seal.flog.addSubmitter(ctx, session.sessionId, qq));
        reply(ctx, msg, `已允许 QQ:${qq} 参与当前 FLog 会话。\n目前参与者：${(updated.allowedSubmitters || []).join('、')}`);
      } else if (action === 'status') {
        reply(ctx, msg, sessionText(openSession(ctx)));
      } else if (action === 'webui') {
        let session = null;
        try {
          session = openSession(ctx);
        } catch (_) {
          // Root WebUI remains useful without an open session.
        }
        reply(ctx, msg, session ? sessionText(session) : `FLog WebUI：${webUIRootURL()}\n当前群没有未提交的 FLog 会话。`);
      } else if (action === 'reset') {
        const target = String(args.getArgN(2) || '').toLowerCase();
        const session = openSession(ctx);
        if (target === 'time') {
          const updated = seal.flog.resetTime(ctx, session.sessionId, config().minutes);
          reply(ctx, msg, `已重置会话时间「${updated.logName}」，剩余时间 ${config().minutes} 分钟。`);
        } else if (target === 'staging') {
          const updated = seal.flog.resetStaging(ctx, session.sessionId);
          reply(ctx, msg, `已重置会话「${updated.logName}」，解析日志为 0，请重新转发或关闭。`);
        } else {
          throw new Error('格式：.flog reset time 或 .flog reset staging');
        }
      } else if (action === 'commit') {
        const session = openSession(ctx);
        const result = seal.flog.commitSession(ctx, session.sessionId);
        reply(ctx, msg, [
          `已成功提交日志「${session.logName}」`,
          `成功提交条数：${result.inserted}`,
          `当前日志总条数：${result.totalLines}`,
          `批次：${result.batchId}`,
          `撤销：.flog undo ${result.batchId}`,
          '原生 .log 保持关闭。',
        ].join('\n'));
      } else if (action === 'off') {
        const session = openSession(ctx);
        seal.flog.discardSession(ctx, session.sessionId);
        reply(ctx, msg, `已关闭 FLog 会话「${session.logName}」，未提交的解析内容已删除；原生 .log 保持关闭。`);
      } else if (action === 'history') {
        const rows = seal.flog.history(ctx, 20) || [];
        reply(ctx, msg, rows.length
          ? rows.map((row) => `${row.batchId} | ${row.logName} | 新增 ${row.inserted} | ${row.undoneAt ? '已撤销' : '有效'}`).join('\n')
          : '当前群没有 FLog 导入批次。');
      } else if (action === 'undo') {
        const batchID = String(args.getArgN(2) || '').trim();
        if (!batchID) throw new Error('格式：.flog undo <batchId>');
        const result = seal.flog.undo(ctx, batchID);
        reply(ctx, msg, `批次撤销完成：${result.batchId}\n删除日志条目：${result.deleted}\n当前日志总条数：${result.remainingLines}\n此前已撤销：${result.alreadyUndone ? '是' : '否'}`);
      } else if (action === 'help') {
        reply(ctx, msg, commandHelp());
      } else {
        throw new Error(`未知 FLog 子命令：${action}\n\n${commandHelp()}`);
      }
      return seal.ext.newCmdExecuteResult(true);
    } catch (error) {
      console.error(`[FLOG] ${error && error.stack ? error.stack : error}`);
      reply(ctx, msg, `FLog：${errorText(error)}`);
      return seal.ext.newCmdExecuteResult(true);
    }
  }

  function commandHelp() {
    return [
      '.flog new <日志名> - 新建日志并开启补录窗口',
      '.flog on [日志名] - 对已有日志开启补录窗口；未指定时使用当前日志',
      '.flog add <QQ号> - 增加参与补录者',
      '.flog status - 查看当前会话',
      '.flog webui - 打开审阅页面',
      '.flog reset time - 重置接收窗口时间，不删除已解析内容',
      '.flog reset staging - 清空当前暂存内容并保留会话',
      '.flog commit - 提交已解析日志，原生 .log 保持关闭',
      '.flog off - 关闭会话并立即删除未提交内容',
      '.flog history - 查看补录批次',
      '.flog undo <batchId> - 撤销指定已提交批次',
      '.flog help - 显示本帮助',
    ].join('\n');
  }

  async function receiveForward(ctx, msg) {
    if (!isGroup(ctx) || !seal.flog) return;
    let session;
    try {
      session = openSession(ctx);
    } catch (_) {
      return;
    }
    if (!seal.flog.canSubmit(ctx, session.sessionId)) return;

    const rawId = msg && msg.rawId;
    if (rawId == null || rawId === '') return;
    const messageText = String((msg && msg.message) || '');
    const segments = msg && Array.isArray(msg.segment) ? msg.segment : [];
    const looksForward = findForwardIds(segments).length > 0 || /\[CQ:forward(?:,|\])/i.test(messageText);
    if ((messageText !== '' || segments.length !== 0) && !looksForward) return;

    let inspection = null;
    if (!looksForward) {
      try {
        inspection = await inspectOuter(rawId);
      } catch (error) {
        if (session.phase === 'active') {
          try {
            seal.flog.stageSource(ctx, session.sessionId, session.generation, {
              outerRef: { platform: 'QQ', id: String(rawId) },
              submitter: operatorID(ctx),
              complete: false,
              rawPayloads: error.flogState ? error.flogState.rawPayloads : [],
              items: [],
              errors: [{ nestedPath: '', forwardId: '', stage: 'get_msg', error: errorText(error) }],
            });
          } catch (stageError) {
            console.error(`[FLOG] 无法暂存 get_msg 失败来源：${errorText(stageError)}`);
          }
          reply(ctx, msg, `FLog 检查合并转发失败：${errorText(error)}`);
        }
        return;
      }
      if (!inspection.forwardIds.length) return;
    }

    if (session.phase === 'review') {
      reply(ctx, msg, '当前会话已过期，请使用 .flog reset time 重置时间，或使用 .flog commit 提交解析日志。');
      return;
    }
    if (session.phase !== 'active') return;

    if (!inspection) {
      try {
        inspection = await inspectOuter(rawId);
      } catch (error) {
        try {
          seal.flog.stageSource(ctx, session.sessionId, session.generation, {
            outerRef: { platform: 'QQ', id: String(rawId) },
            submitter: operatorID(ctx),
            complete: false,
            rawPayloads: error.flogState ? error.flogState.rawPayloads : [],
            items: [],
            errors: [{ nestedPath: '', forwardId: '', stage: 'get_msg', error: errorText(error) }],
          });
        } catch (stageError) {
          console.error(`[FLOG] 无法暂存 get_msg 失败来源：${errorText(stageError)}`);
        }
        reply(ctx, msg, `FLog 检查合并转发失败：${errorText(error)}`);
        return;
      }
      if (!inspection.forwardIds.length) return;
    }

    try {
      const input = await parseForwardSource(ctx, rawId, inspection.forwardIds, inspection.state);
      const updated = ensureSession(seal.flog.stageSource(ctx, session.sessionId, session.generation, input));
      const sourceIndex = updated.summary ? updated.summary.sources : '?';
      let text = `第 ${sourceIndex} 个合并转发解析完成：${input.items.length} 条。`;
      if (input.errors.length) {
        text += `\n解析不完整，失败 ${input.errors.length} 处，当前不可提交：`;
        for (const error of input.errors.slice(0, 8)) {
          text += `\n- 节点 ${error.nestedPath || '-'} / forwardId ${error.forwardId || '-'}：${error.error}`;
        }
      }
      text += `\n\n${sessionText(updated)}`;
      reply(ctx, msg, text);
    } catch (error) {
      try {
        seal.flog.stageSource(ctx, session.sessionId, session.generation, {
          outerRef: { platform: 'QQ', id: String(rawId) },
          submitter: operatorID(ctx),
          complete: false,
          rawPayloads: inspection && inspection.state ? inspection.state.rawPayloads : [],
          items: [],
          errors: [{ nestedPath: '', forwardId: '', stage: 'unexpected', error: errorText(error) }],
        });
      } catch (stageError) {
        console.error(`[FLOG] 无法暂存解析失败来源：${errorText(stageError)}`);
      }
      reply(ctx, msg, `FLog 解析失败：${errorText(error)}`);
    }
  }

  const command = seal.ext.newCmdItemInfo();
  command.name = 'flog';
  command.help = commandHelp();
  command.solve = executeFLogCommand;
  ext.cmdMap.flog = command;
  ext.onNotCommandReceived = receiveForward;

  seal.ext.register(ext);
  seal.ext.registerStringConfig(ext, 'SnowLuma API 地址', DEFAULT_API, 'SnowLuma OneBot HTTP API，例如 http://127.0.0.1:3000', '连接');
  seal.ext.registerStringConfig(ext, 'SealDice WebUI 地址', DEFAULT_WEBUI, '用于生成 FLog 审阅链接，例如 http://127.0.0.1:3211', '连接');
  seal.ext.registerStringConfig(ext, 'SnowLuma Access Token', '', 'SnowLuma HTTP API Access Token', '连接');
  seal.ext.registerStringConfig(ext, '其他骰子QQ列表', '', '多个 QQ 用空格或逗号分隔；这些帐号按骰子消息处理，不参与玩家角色映射', '身份');
  seal.ext.registerIntConfig(ext, '补录窗口分钟数', DEFAULT_WINDOW_MINUTES, '范围 1-1440 分钟', '行为');
  seal.ext.registerIntConfig(ext, '最大嵌套深度', DEFAULT_MAX_DEPTH, '单个合并转发的最大递归深度', '安全');
  seal.ext.registerIntConfig(ext, '最大消息节点数', DEFAULT_MAX_NODES, '单个合并转发的最大节点数', '安全');
  seal.ext.registerIntConfig(ext, '最大 HTTP 请求数', DEFAULT_MAX_REQUESTS, '单个外层转发的最大 HTTP 请求数', '安全');
  console.log(`[FLOG] extension loaded: ${EXT_NAME} v${VERSION}`);
})();
