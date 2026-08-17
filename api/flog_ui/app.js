(() => {
  'use strict';

  const state = { sessions: [], selected: '', tab: 'messages' };
  const sessionsEl = document.querySelector('#sessions');
  const batchesEl = document.querySelector('#batches');
  const detailEl = document.querySelector('#detail');

  function token() {
    return localStorage.getItem('t') || '';
  }

  async function api(path, options = {}) {
    const headers = { ...(options.headers || {}) };
    if (token()) headers.Authorization = `Bearer ${token()}`;
    if (options.body && !headers['Content-Type']) headers['Content-Type'] = 'application/json';
    const response = await fetch(`/sd-api/flog${path}`, { ...options, headers });
    const data = await response.json().catch(() => ({}));
    if (!response.ok || data.ok === false) throw new Error(data.error || `HTTP ${response.status}`);
    return data;
  }

  function escapeHTML(value) {
    return String(value ?? '')
      .replaceAll('&', '&amp;')
      .replaceAll('<', '&lt;')
      .replaceAll('>', '&gt;')
      .replaceAll('"', '&quot;');
  }

  function formatTime(value) {
    const n = Number(value || 0);
    if (!n) return '-';
    const ms = n > 1e12 ? n : n * 1000;
    return new Date(ms).toLocaleString();
  }

  async function refresh() {
    const [sessions, batches] = await Promise.all([api('/sessions'), api('/batches?limit=30')]);
    state.sessions = sessions.sessions || [];
    renderSessionList();
    renderBatchList(batches.batches || []);
    if (state.selected) await renderSession(state.selected);
  }

  function renderSessionList() {
    sessionsEl.innerHTML = '';
    for (const session of state.sessions) {
      const button = document.createElement('button');
      button.innerHTML = `${escapeHTML(session.logName)} <span class="badge ${escapeHTML(session.phase)}">${escapeHTML(session.phase)}</span><span class="meta">${escapeHTML(session.sessionId)} · ${session.summary?.messages || 0} 条</span>`;
      button.onclick = () => {
        state.selected = session.sessionId;
        location.hash = `/session/${encodeURIComponent(session.sessionId)}`;
        renderSession(session.sessionId).catch(showError);
      };
      sessionsEl.append(button);
    }
    if (!state.sessions.length) sessionsEl.textContent = '暂无会话';
  }

  function renderBatchList(batches) {
    batchesEl.innerHTML = '';
    for (const batch of batches) {
      const button = document.createElement('button');
      button.innerHTML = `${escapeHTML(batch.logName)} · +${batch.inserted}<span class="meta">${escapeHTML(batch.batchId)} · ${batch.undoneAt ? '已撤销' : '有效'}</span>`;
      button.onclick = async () => {
        if (batch.undoneAt) return;
        if (!confirm(`撤销批次 ${batch.batchId}？`)) return;
        try {
          await api(`/batch/${encodeURIComponent(batch.batchId)}/undo`, { method: 'POST' });
          await refresh();
        } catch (error) {
          showError(error);
        }
      };
      batchesEl.append(button);
    }
    if (!batches.length) batchesEl.textContent = '暂无批次';
  }

  async function renderSession(id) {
    const { session } = await api(`/session/${encodeURIComponent(id)}`);
    const summary = session.summary || {};
    detailEl.classList.remove('empty');
    detailEl.innerHTML = `
      <h2>${escapeHTML(session.logName)} <span class="badge ${escapeHTML(session.phase)}">${escapeHTML(session.phase)}</span></h2>
      <div>${escapeHTML(session.sessionId)}</div>
      ${session.phase === 'review' ? '<div class="notice">接收窗口已结束。现有内容仍可审阅、重置时间或提交。</div>' : ''}
      <div class="cards">
        ${metric('消息', summary.messages)}
        ${metric('预计新增', summary.expectedInsert)}
        ${metric('精确重复', summary.exactDuplicates)}
        ${metric('疑似重复', summary.suspectedDuplicates)}
        ${metric('身份冲突', summary.identityConflicts)}
        ${metric('失败', summary.forwardErrors)}
      </div>
      <div>参与者：${(session.allowedSubmitters || []).map(escapeHTML).join('、') || '-'}</div>
      <div>时间范围：${formatTime(summary.firstTime)} ～ ${formatTime(summary.lastTime)}</div>
      <div class="actions" id="actions"></div>
      <div class="tabs">
        <button data-tab="messages">消息</button>
        <button data-tab="conflicts">身份冲突</button>
        <button data-tab="sources">RAW 来源</button>
      </div>
      <div id="tab-content"></div>`;
    renderActions(session);
    document.querySelectorAll('[data-tab]').forEach((button) => {
      button.classList.toggle('active', button.dataset.tab === state.tab);
      button.onclick = () => {
        state.tab = button.dataset.tab;
        renderSession(id).catch(showError);
      };
    });
    await renderTab(session);
  }

  function metric(label, value) {
    return `<div class="card">${escapeHTML(label)}<strong>${Number(value || 0)}</strong></div>`;
  }

  function renderActions(session) {
    const actions = document.querySelector('#actions');
    if (session.phase === 'committed') return;
    actions.append(actionButton('重置时间', async () => {
      const minutes = Number(prompt('新的接收窗口（分钟）', '10') || 0);
      if (!minutes) return;
      await api(`/session/${encodeURIComponent(session.sessionId)}/reset-time`, { method: 'POST', body: JSON.stringify({ minutes }) });
      await refresh();
    }));
    actions.append(actionButton('清空 staging', async () => {
      if (!confirm('清空当前所有未提交解析内容？')) return;
      await api(`/session/${encodeURIComponent(session.sessionId)}/reset-staging`, { method: 'POST' });
      await refresh();
    }));
    actions.append(actionButton('提交', async () => {
      if (!confirm('提交当前已审阅内容到原生日志？')) return;
      await api(`/session/${encodeURIComponent(session.sessionId)}/commit`, { method: 'POST' });
      await refresh();
    }));
    const discard = actionButton('关闭并删除', async () => {
      if (!confirm('立即删除所有未提交 FLog staging？')) return;
      await api(`/session/${encodeURIComponent(session.sessionId)}/discard`, { method: 'POST' });
      state.selected = '';
      detailEl.className = 'panel empty';
      detailEl.textContent = '会话已删除。';
      await refresh();
    });
    discard.classList.add('danger');
    actions.append(discard);
  }

  function actionButton(label, callback) {
    const button = document.createElement('button');
    button.textContent = label;
    button.onclick = () => callback().catch(showError);
    return button;
  }

  async function renderTab(session) {
    const target = document.querySelector('#tab-content');
    if (state.tab === 'conflicts') {
      const { conflicts } = await api(`/session/${encodeURIComponent(session.sessionId)}/conflicts`);
      target.innerHTML = renderConflicts(session, conflicts || []);
      bindConflictActions(session);
      return;
    }
    if (state.tab === 'sources') {
      const { sources } = await api(`/session/${encodeURIComponent(session.sessionId)}/sources`);
      target.innerHTML = renderSources(sources || []);
      return;
    }
    const { items } = await api(`/session/${encodeURIComponent(session.sessionId)}/messages?page=1&pageSize=200`);
    target.innerHTML = renderMessages(session, items || []);
    bindMessageActions(session);
  }

  function renderMessages(session, items) {
    const rows = items.map((entry) => `<tr>
      <td>${entry.index}</td>
      <td>${formatTime(entry.item?.time)}</td>
      <td>${escapeHTML(entry.resolvedNickname || entry.originalNickname)}</td>
      <td class="message">${escapeHTML(entry.item?.message)}</td>
      <td>${entry.exactDuplicate ? '精确重复' : entry.suspectedDuplicate ? '疑似重复' : ''}</td>
      <td><input type="checkbox" data-exclude="${entry.index}" ${entry.excluded ? 'checked' : ''} ${session.phase === 'committed' ? 'disabled' : ''}></td>
    </tr>`).join('');
    return `<table><thead><tr><th>#</th><th>时间</th><th>角色</th><th>内容</th><th>去重</th><th>排除</th></tr></thead><tbody>${rows}</tbody></table>`;
  }

  function bindMessageActions(session) {
    document.querySelectorAll('[data-exclude]').forEach((input) => {
      input.onchange = async () => {
        try {
          await api(`/session/${encodeURIComponent(session.sessionId)}/exclude`, {
            method: 'POST',
            body: JSON.stringify({ itemIndex: Number(input.dataset.exclude), excluded: input.checked, version: session.version }),
          });
          await renderSession(session.sessionId);
        } catch (error) {
          showError(error);
        }
      };
    });
  }

  function renderConflicts(session, conflicts) {
    if (!conflicts.length) return '<p>没有身份冲突。</p>';
    return conflicts.map((conflict) => `<div class="card">
      <strong>${escapeHTML(conflict.currentNickname)}</strong>
      <div>身份：${escapeHTML(conflict.identityKey)}</div>
      <div>候选：${(conflict.candidates || []).map(escapeHTML).join('、') || '-'}</div>
      <div>状态：${conflict.resolved ? '已解决' : '待处理'}</div>
      ${!conflict.resolved && session.phase !== 'committed' ? `<div class="actions">
        <button data-resolve="${escapeHTML(conflict.conflictId)}" data-action="keep-forward">保留转发名</button>
        ${(conflict.candidates || []).map((name) => `<button data-resolve="${escapeHTML(conflict.conflictId)}" data-action="use-existing" data-name="${escapeHTML(name)}">使用 ${escapeHTML(name)}</button>`).join('')}
      </div>` : ''}
    </div>`).join('');
  }

  function bindConflictActions(session) {
    document.querySelectorAll('[data-resolve]').forEach((button) => {
      button.onclick = async () => {
        try {
          await api(`/session/${encodeURIComponent(session.sessionId)}/resolve`, {
            method: 'POST',
            body: JSON.stringify({
              conflictId: button.dataset.resolve,
              action: button.dataset.action,
              nickname: button.dataset.name || '',
              scope: 'current',
              version: session.version,
            }),
          });
          await renderSession(session.sessionId);
        } catch (error) {
          showError(error);
        }
      };
    });
  }

  function renderSources(sources) {
    if (!sources.length) return '<p>暂无来源。</p>';
    return sources.map((source) => `<section class="card">
      <strong>Source ${source.index} · ${escapeHTML(source.outerRef?.platform)}:${escapeHTML(source.outerRef?.id)}</strong>
      <div>提交者：${escapeHTML(source.submitter)} · 消息 ${source.itemCount} · ${source.complete ? '完整' : '不完整'}</div>
      ${(source.errors || []).map((error) => `<div class="error">${escapeHTML(error.stage)} ${escapeHTML(error.nestedPath)}：${escapeHTML(error.error)}</div>`).join('')}
      ${(source.rawPayloads || []).map((payload, index) => `<details><summary>RAW ${index} · ${escapeHTML(payload.kind)} · ${escapeHTML(payload.ref)}</summary><pre class="raw">${escapeHTML(payload.body)}</pre></details>`).join('')}
    </section>`).join('');
  }

  function showError(error) {
    console.error(error);
    alert(error && error.message ? error.message : String(error));
  }

  document.querySelector('#refresh').onclick = () => refresh().catch(showError);
  const match = location.hash.match(/#\/session\/([^/]+)/);
  if (match) state.selected = decodeURIComponent(match[1]);
  refresh().catch(showError);
})();
