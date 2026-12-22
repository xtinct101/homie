'use strict';

// The footer and drawer are the same panel. Routing only replaces the workspace.
function createChat() {
  let conv,
    stream,
    events,
    showingHistory = false,
    request = 0,
    frame = 0;
  const drafts = new Map();
  let unsent;
  const toggle = h('button', { class: 'btn p s agent', 'aria-controls': 'agent', onclick: () => show(!visible()) });
  const panel = h('aside', { id: 'agent', 'aria-label': 'Homie agent' });
  const title = h('strong', { class: 'chat-title' });
  const status = h('span', { class: 'working', role: 'status' });
  const messages = h('div', { class: 'msgs', 'aria-live': 'polite' });
  const history = h('div', { class: 'convs', hidden: true });
  const input = h('textarea', { rows: 1, 'aria-label': 'Message Homie' });
  const options = h('div', { class: 'chat-options' });
  const context = h('div', { class: 'attachment', hidden: true });
  const stop = iconButton('stop', 'Stop agent', async () => {
    try {
      await api('POST', '/api/conversations/' + conv.id + '/stop', {});
    } catch (e) {
      toast(e.message);
    }
  });
  const mic = iconButton('mic', 'Dictate one phrase', () => dictate(false));
  const send = iconButton('voice', 'Voice input', submit);
  send.className = 'btn p send';
  const suggestions = picker('Suggestions', icon('plus', 20), 'suggestions');
  const historyBtn = iconButton('history', 'Chat history', () => show(true, !showingHistory));
  const tools = picker('Conversation options', icon('more', 20), 'chat-tools');
  const change = (open) => {
    for (const item of messages.querySelectorAll('details')) item.open = open;
  };
  set(
    tools.lastChild,
    action('Collapse all', () => change(false)),
    action('Expand all', () => change(true)),
    action(
      'Delete conversation',
      async () => {
        const id = conv.id;
        if (!id || !confirm('Delete this conversation? Homie keeps its lab notes.')) return;
        await api('DELETE', '/api/conversations/' + id);
        if (conv.id === id) start();
        drafts.delete(id);
        photos.remove(id);
        S.convs = S.convs.filter((c) => c.id !== id);
      },
      null,
      'danger'
    )
  );
  const head = h(
    'div',
    { class: 'chat-head' },
    title,
    status,
    historyBtn,
    iconButton('write', 'New conversation', () => start()),
    tools
  );
  const composer = h(
    'div',
    { class: 'composer' },
    context,
    h('div', { class: 'prompt' }, icon('chevron', 18), input),
    h('div', { class: 'chatfoot' }, suggestions, options, mic, stop, send)
  );
  const photos = chatImages(input, composer, () => conv.id, sync, () => sending);
  panel.append(head, messages, history, composer);
  let recognition,
    consent = false,
    sending = false,
    saving = false,
    subject = 'your lab';

  function picker(label, trigger, cls) {
    return h(
      'details',
      { class: 'picker ' + cls },
      h('summary', { 'aria-label': label, title: label }, trigger),
      h('div', { class: 'chat-menu' })
    );
  }
  function action(label, fn, selected = null, cls = '') {
    const b = h(
      'button',
      { type: 'button', class: 'choice ' + cls, 'aria-pressed': selected == null ? null : String(selected) },
      label,
      selected ? icon('check') : null
    );
    b.onclick = async () => {
      const menu = b.closest('details');
      menu.open = false;
      menu.firstChild.focus();
      try {
        await fn();
      } catch (e) {
        toast(e.message);
      }
    };
    return b;
  }
  function dismiss(except) {
    for (const d of panel.querySelectorAll('.picker[open]')) if (d !== except) d.open = false;
  }
  const outside = (e) => dismiss(e.target.closest('.picker'));
  document.addEventListener('pointerdown', outside);
  panel.addEventListener('focusin', outside);
  panel.onkeydown = (e) => {
    if (e.key !== 'Escape') return;
    const menu = panel.querySelector('.picker[open]');
    if (menu) {
      dismiss();
      menu.firstChild.focus();
    } else if (recognition) cancelVoice();
    else if (visible()) show(showingHistory);
  };
  function page(name) {
    subject = name;
    const prompts = [
      'Summarize ' + name + ' and flag anything unusual.',
      'Which services need attention?',
      'Check recent backups and storage usage.',
    ];
    set(
      suggestions.lastChild,
      action([icon('paperclip'), 'Attach images'], photos.choose, null, 'attach-images'),
      h('small', {}, 'Suggested questions'),
      prompts.map((q) =>
        action(q, () => {
          input.setRangeText(q, input.selectionStart, input.selectionEnd, 'end');
          input.focus();
          sync();
        })
      )
    );
    sync();
  }
  function resizeInput() {
    input.style.height = 'auto';
    input.style.height = input.scrollHeight + 'px';
  }
  window.addEventListener('resize', resizeInput);
  function sync() {
    const listening = !!recognition;
    const hasText = !!input.value.trim() || photos.list().length > 0;
    const label = sending ? 'Sending' : listening ? 'Finish dictation' : hasText ? 'Send message' : 'Voice input';
    input.placeholder = listening
      ? 'Listening…'
      : conv.id
        ? 'Reply to Homie…'
        : 'Ask about ' + subject + ' or describe a task…';
    resizeInput();
    send.disabled = saving || sending || photos.list().some(item => !item.src);
    mic.hidden = listening;
    stop.hidden = events.turn !== 'running';
    const state = visible() ? 'Hide chat' : stop.hidden ? 'Agent' : waitingCard(events) ? 'Needs you' : 'Working';
    if (toggle.textContent !== state) set(toggle, icon(visible() ? 'close' : 'terminal', 17), state);
    if (send.title === label) return;
    send.title = label;
    send.setAttribute('aria-label', send.title);
    set(send, sending ? h('span', { class: 'spin' }) : icon(listening ? 'stop' : hasText ? 'send' : 'voice', 19));
  }
  function clearMetric() {
    delete conv.metric;
    context.hidden = true;
  }
  input.oninput = () => {
    if (!input.value.trim()) clearMetric();
    sync();
  };
  input.onkeydown = (e) => {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      if (input.value.trim() || photos.list().length || recognition) send.click();
    }
  };
  function cancelVoice() {
    const active = recognition;
    recognition = null;
    active?.abort();
    if (active) sync();
  }
  function dictate(continuous) {
    const Recognition = window.SpeechRecognition || window.webkitSpeechRecognition;
    if (!Recognition) {
      input.focus();
      toast('Browser dictation is unavailable. Use your keyboard’s microphone or system dictation.');
      return;
    }
    if (
      !consent &&
      !confirm('Use browser dictation? Your browser may process audio online. Review the transcript before sending.')
    )
      return;
    consent = true;
    const speech = new Recognition();
    recognition = speech;
    speech.continuous = continuous;
    speech.lang = navigator.language;
    speech.onresult = (e) => {
      if (speech !== recognition) return;
      for (let i = e.resultIndex; i < e.results.length; i++) {
        if (e.results[i].isFinal) input.value += (input.value ? ' ' : '') + e.results[i][0].transcript.trim();
      }
      sync();
    };
    speech.onerror = (e) => {
      if (speech === recognition) toast('Dictation stopped · ' + e.error);
    };
    speech.onend = () => {
      if (speech === recognition) {
        recognition = null;
        sync();
        input.focus();
      }
    };
    try {
      speech.start();
      sync();
    } catch (e) {
      recognition = null;
      toast(e.message);
    }
  }
  async function submit() {
    if (recognition) return recognition.stop();
    const text = input.value.trim();
    const attached = photos.list().slice();
    if (!text && !attached.length) return dictate(true);
    if (attached.some(item => !item.src)) return;
    const images = attached.map(item => item.src.split(',')[1]);
    if (saving || sending) return;
    const current = conv;
    const { runtime, mode, model, effort, metric } = current;
    const draft = input.value;
    sending = true;
    show(true);
    try {
      const result = current.id
        ? await api('POST', '/api/conversations/' + current.id + '/messages', { text, images })
        : await api('POST', '/api/conversations', {
            runtime,
            images,
            mode,
            model,
            effort,
            text: metric ? text + '\n\nMetric history: ' + metric.key + ' (' + metric.range + ')' : text,
          });
      photos.sent(current.id, attached, current.id || result.id);
      if (conv !== current) {
        if (drafts.get(current.id) === draft) {
          drafts.delete(current.id);
          if (unsent === current) unsent = null;
        }
        return;
      }
      if (input.value === draft) input.value = '';
      if (!current.id) {
        const followUp = input.value;
        input.value = '';
        select(result);
        input.value = followUp;
      }
      messages.scrollTop = messages.scrollHeight;
      input.focus();
    } catch (e) {
      toast(e.message);
    } finally {
      sending = false;
      sync();
    }
  }
  function visible() {
    return panel.classList.contains('drawer');
  }
  function show(open, list = false) {
    const wasHidden = messages.hidden;
    dismiss();
    cancelVoice();
    panel.classList.toggle('drawer', open);
    toggle.setAttribute('aria-expanded', String(open));
    head.hidden = !open;
    showingHistory = open && list;
    history.hidden = !showingHistory;
    set(historyBtn, icon(showingHistory ? 'back' : 'history', 18));
    historyBtn.title = showingHistory ? 'Back to conversation' : 'Chat history';
    historyBtn.setAttribute('aria-label', historyBtn.title);
    sync();
    messages.hidden = !open || showingHistory;
    tools.hidden = messages.hidden || !conv.id;
    if (showingHistory) loadHistory();
    else if (open && wasHidden) redraw(true);
    if (!open) toggle.focus();
    else if (!showingHistory) input.focus({ preventScroll: true });
  }

  async function loadHistory() {
    set(history, muted('Loading conversations…'));
    try {
      const list = await api('GET', '/api/conversations');
      if (!showingHistory || !panel.isConnected) return;
      S.convs = list;
      const item = (c) =>
        h(
          'button',
          { class: 'cv' + (c.id === conv.id ? ' on' : ''), onclick: () => open(c.id) },
          h('span', { class: 't' }, c.title),
          h(
            'span',
            { class: 'm' },
            c.id === conv.id ? 'Current · ' : '',
            rtName(c.runtime),
            c.updated ? ' · ' + ago(c.updated) : ' · Draft',
            c.waiting ? badge('Needs you', 'a') : c.running ? ' · Working' : ''
          )
        );
      set(
        history,
        h('h2', {}, 'Current chat'),
        item(list.find((c) => c.id === conv.id) || conv),
        h('h2', {}, 'Previous chats'),
        list.filter((c) => c.id !== conv.id).map(item)
      );
    } catch (e) {
      set(history, h('div', { class: 'err' }, e.message));
    }
  }

  function controls() {
    const current = conv;
    async function update(patch) {
      if (saving || sending || current !== conv) return;
      saving = true;
      sync();
      try {
        if (current.id) await api('PATCH', '/api/conversations/' + current.id, patch);
        Object.assign(current, patch);
      } finally {
        saving = false;
        if (conv === current) controls();
        sync();
        input.focus();
      }
    }
    const mode = current.mode || 'ask';
    const permission = picker(
      'Permissions · ' + modeName(mode),
      [
        h('span', { class: 'long' }, modeName(mode)),
        h('span', { class: 'short' }, mode === 'ask' ? 'Ask' : modeName(mode)),
        icon('down', 13),
      ],
      'permission'
    );
    set(
      permission.lastChild,
      h('small', {}, 'Permissions'),
      modes.map(([key, name, description]) =>
        action(h('div', {}, name, h('span', { class: 'help' }, description)), () => update({ mode: key }), key === mode)
      )
    );
    const runtime = current.runtime;
    const models = picker('AI, model and effort', rtName(runtime), 'model-options');
    const menu = models.lastChild;
    set(menu, muted('Loading models…'));
    set(options, permission, models);
    loadModels()
      .then((all) => {
        if (conv !== current || !options.contains(models)) return;
        const info = all[runtime] || {};
        const list = info.models || [];
        if (!current.id && current.model && list.length && !list.some(m => m.id === current.model)) {
          current.model = current.effort = '';
        }
        const pref = current.model ? current : info.chat || {};
        const selected = list.find((m) => m.id === pref.model) || (!pref.model && list[0]);
        const effort = pref.effort || selected?.default_effort;
        const name = selected?.name || pref.model || rtName(runtime);
        const level = effortName[effort] || effort || '';
        set(models.firstChild, h('span', {}, name), level ? h('span', { class: 'effort' }, level) : null);
        models.firstChild.title = [rtName(runtime), name, level].join(' · ');
        set(
          menu,
          h('small', {}, current.id ? rtName(runtime) + ' · New chat to switch AI' : 'Agent'),
          current.id
            ? null
            : actions(
                ['codex', 'claude'].map((r) =>
                  action(rtName(r), () => update({ runtime: r, model: '', effort: '' }), runtime === r)
                )
              ),
          list.length ? h('small', {}, 'Model') : muted(info.error || 'Connect this AI in Settings to choose a model.'),
          list.map((m) =>
            action(
              m.name,
              () =>
                update({
                  model: m.id,
                  effort: m.efforts?.includes(effort) ? effort : m.default_effort || m.efforts?.[0] || '',
                }),
              selected === m
            )
          ),
          selected?.efforts?.length
            ? [
                h('small', {}, 'Reasoning effort'),
                actions(
                  selected.efforts.map((e) =>
                    action(effortName[e] || e, () => update({ model: selected.id, effort: e }), effort === e)
                  )
                ),
              ]
            : null
        );
      })
      .catch((e) => set(menu, muted(e.message), action('Retry', controls)));
  }
  function close() {
    cancelVoice();
    ++request;
    stream?.close();
    stream = null;
    cancelAnimationFrame(frame);
    frame = 0;
  }
  function select(next) {
    close();
    if (conv && conv.id !== next.id) {
      if (!conv.id) unsent = input.value || photos.list().length ? conv : null;
      if (input.value) drafts.set(conv.id, input.value);
      else drafts.delete(conv.id);
    }
    conv = next;
    if (!conv.id) unsent = null;
    input.value = drafts.get(conv.id) || '';
    drafts.delete(conv.id);
    title.textContent = conv.title;
    title.setAttribute('aria-label', 'Conversation · ' + conv.title);
    title.title = conv.title;
    context.hidden = !conv.metric;
    if (conv.metric) {
      const metric = conv.metric;
      set(
        context,
        icon('clock', 14),
        h('span', { title: metric.key }, 'Metric history · ' + metric.range),
        iconButton('close', 'Remove metric history', clearMetric)
      );
    }
    controls();
    events = { order: [], map: {}, seq: 0, turn: conv.running ? 'running' : null };
    photos.render();
    set(status);
    set(messages);
    tools.hidden = !visible() || !conv.id;
    if (!conv.id) {
      set(messages, h('div', { class: 'empty mu' }, 'Ask about a guest, troubleshoot a container or plan a change.'));
      return;
    }
    stream = new EventSource('/api/conversations/' + conv.id + '/events?since=0');
    let live = false;
    stream.onmessage = (message) => {
      if (conv !== next) return;
      const ev = JSON.parse(message.data);
      if (ev.seq && ev.seq <= events.seq) return;
      applyEvent(events, ev);
      if (live) redraw();
    };
    stream.addEventListener('ready', () => {
      live = true;
      redraw(true);
    });
    stream.onerror = () => {
      live = false;
      status.textContent = 'Reconnecting…';
      // The server resends complete in-flight deltas after a reconnect.
      for (const e of Object.values(events.map)) {
        if (e.partial) e.text = '';
        if (e.type === 'step' && e.status === 'running') e.output = '';
      }
    };
  }
  function redraw(scroll = false) {
    if (frame || !conv.id) return;
    frame = requestAnimationFrame(() => {
      frame = 0;
      const working = events.turn === 'running';
      const state = working ? (waitingCard(events) ? 'Needs you' : 'Working') : '';
      if (status.textContent !== state || stop.hidden === working) {
        set(status, working ? [h('span', { class: 'spin' }), state] : null);
        sync();
      }
      if (messages.hidden) return;
      const atEnd = messages.scrollHeight - messages.scrollTop - messages.clientHeight < 100;
      const folds = new Map([...messages.querySelectorAll('details')].map((d) => [d.dataset.key, d.open]));
      set(messages, ...drawConv(conv.id, events, folds));
      if (scroll || atEnd) messages.scrollTop = messages.scrollHeight;
    });
  }
  function fresh() {
    return { title: 'New chat', mode: S.state.default_mode || 'ask', runtime: S.state.default_runtime || 'codex' };
  }
  function start(draft, metric) {
    if (draft && ((conv.id ? drafts.get(undefined) : input.value) || photos.has(undefined)) && !confirm('Replace your unsent new chat draft?')) return;
    if (draft) {
      photos.remove(undefined);
      select({ ...fresh(), mode: 'read', metric });
      input.value = draft;
    } else if (conv.id || (!input.value && !photos.list().length)) select(unsent || fresh());
    show(true);
  }
  async function open(id) {
    if (!id) return show(true);
    if (conv.id !== id) {
      const token = ++request;
      try {
        const c = await api('GET', '/api/conversations/' + encodeURIComponent(id));
        if (request !== token) return;
        select(c);
        redraw(true);
      } catch (e) {
        toast(e.message);
        return;
      }
    }
    show(true);
  }
  select(fresh());
  messages.hidden = true;
  head.hidden = true;
  toggle.setAttribute('aria-expanded', 'false');
  function defaultsChanged() {
    if (!conv.id && !input.value && !photos.list().length) select(fresh());
  }
  return {
    panel,
    toggle,
    start,
    open,
    page,
    defaultsChanged,
    modelsChanged: controls,
    close() {
      document.removeEventListener('pointerdown', outside);
      window.removeEventListener('resize', resizeInput);
      close();
    },
  };
}

function waitingCard(st) {
  return st.order.some((k) => {
    const e = st.map[k];
    return (e.type === 'approval' || e.type === 'question') && e.status === 'waiting';
  });
}

function applyEvent(st, ev) {
  if (ev.type === 'turn') {
    st.turn = ev.status;
    if (ev.status !== 'running') {
      for (const k of st.order) {
        const e = st.map[k];
        if (e.type === 'step' && e.status === 'running') e.status = ev.status === 'done' ? 'done' : 'stopped';
        // A card still waiting when its turn ended can't be answered any more.
        if ((e.type === 'approval' || e.type === 'question') && e.status === 'waiting') e.status = 'expired';
      }
    }
  }
  if (ev.seq) st.seq = Math.max(st.seq, ev.seq);
  let key;
  switch (ev.type) {
    case 'text_delta':
      key = 'text:' + ev.id;
      break;
    case 'step_delta':
      key = 'step:' + ev.id;
      break;
    case 'user':
    case 'error':
    case 'notice':
      key = ev.type + ':' + (ev.seq || Math.random());
      break;
    case 'turn':
      key = 'turn:' + (ev.seq || Math.random());
      break;
    default:
      key = ev.type + ':' + ev.id;
  }
  const cur = st.map[key];
  if (!cur) {
    const base =
      ev.type === 'text_delta'
        ? { type: 'text', id: ev.id, text: ev.text, partial: true }
        : ev.type === 'step_delta'
          ? { type: 'step', id: ev.id, status: 'running', output: ev.output, kind: 'read', title: '' }
          : Object.assign({}, ev);
    st.map[key] = base;
    st.order.push(key);
    return;
  }
  if (ev.type === 'text_delta') {
    if (cur.partial) cur.text += ev.text;
    return;
  }
  if (ev.type === 'step_delta') {
    if (cur.status === 'running') cur.output = (cur.output || '') + ev.output;
    return;
  }
  if (ev.type === 'text') {
    cur.text = ev.text;
    cur.partial = false;
    return;
  }
  for (const [k, v] of Object.entries(ev)) if (v !== '' && v !== null && v !== undefined) cur[k] = v;
}

const pillFor = {
  read: ['pill', 'read'],
  change: ['pill b', 'changed'],
  edit: ['pill v', 'edited'],
  note: ['pill v', 'notes'],
  web: ['pill g', 'web'],
  tool: ['pill g', 'tool'],
};

function drawConv(id, st, folds) {
  const out = [];
  const fold = (key, label, body, open = false, cls = 'fold') =>
    h(
      'details',
      { class: cls, 'data-key': key, open: folds.get(key) ?? open },
      h('summary', {}, icon('chevron', 14), label),
      body
    );
  let steps = null;
  const flush = () => {
    if (!steps) return;
    const n = steps.childElementCount;
    const failed = steps.querySelector('.pill.r');
    out.push(
      fold(
        'group:' + steps.firstChild.dataset.key,
        [n + (n === 1 ? ' step' : ' steps'), failed ? badge('Failed', 'r') : null],
        steps
      )
    );
    steps = null;
  };
  // The latest text from Homie, if you haven't replied since, may hold a question.
  let lastText = null;
  for (const key of st.order) {
    const e = st.map[key];
    if (e.type === 'text' && e.text && e.text.trim()) lastText = key;
    else if (e.type === 'user') lastText = null;
  }
  for (const key of st.order) {
    const e = st.map[key];
    switch (e.type) {
      case 'user':
        flush();
        if (e.images?.length && !e.thumbnails) {
          e.thumbnails = h('div', { class:'chat-images' }, e.images.map((name, i) =>
            chatThumbnail('/api/conversations/' + encodeURIComponent(id) + '/images/' + encodeURIComponent(name), i+1)));
        }
        out.push(fold(key, 'You', [e.about ? badge(e.about, 'b') : null, e.thumbnails,
          e.text ? h('div', { class: 'b' }, e.text) : null], true, 'you'));
        break;
      case 'text': {
        flush();
        if (!e.text || !e.text.trim()) break;
        const ch = key === lastText ? textChoices(e.text) : null;
        if (ch) out.push(md(ch.lead), fold(key, 'Reply options', choiceCard(id, ch.opts), true));
        else out.push(md(e.text));
        break;
      }
      case 'step': {
        if (!steps) steps = h('div', { class: 'steps' });
        const ok = st.map['approval:a-' + e.id];
        const said = ok && ok.status === 'denied';
        // A step that never ran isn't a change: label it by what it would have done.
        const [cls, label] =
          said || e.status === 'declined'
            ? ['pill g', e.kind === 'edit' ? 'edit' : 'change']
            : pillFor[e.kind] || pillFor.read;
        const state = said
          ? h('span', { class: 'pill g' }, 'you said no')
          : e.status === 'running'
            ? h('span', { class: 'spin', 'aria-label': 'running' })
            : e.status === 'failed'
              ? h('span', { class: 'pill r' }, e.exit != null ? 'exit ' + e.exit : 'failed')
              : e.status === 'declined'
                ? h('span', { class: 'pill g' }, 'not run')
                : null;
        steps.append(
          h(
            'details',
            { class: 'step', 'data-key': key, open: folds.get(key) },
            h(
              'summary',
              {},
              icon('chevron', 14),
              h('span', { class: cls }, label),
              h('span', { class: 'mono', title: e.title }, e.title || '…'),
              ok && ok.status === 'approved'
                ? h(
                    'span',
                    { class: 'mu', style: 'font-size:12px;white-space:nowrap' },
                    ok.auto ? '· auto' : '· approved by you'
                  )
                : null,
              state
            ),
            e.output
              ? h('pre', { class: 'term mono' }, e.output)
              : h('div', { class: 'mu small', style: 'margin-top:6px' }, e.status === 'running' ? 'Running…' : 'No output.')
          )
        );
        break;
      }
      case 'approval': {
        // An approved command shows on its step; skip the record when the step exists.
        const stepKey = 'step:' + String(e.id).replace(/^a-/, '');
        if ((e.status === 'approved' || e.status === 'denied') && st.map[stepKey]) break;
        flush();
        out.push(
          fold(
            key,
            e.status === 'waiting' ? 'Approval needed' : 'Approval · ' + e.status,
            approvalCard(id, e),
            e.status === 'waiting' || e.status === 'refused'
          )
        );
        break;
      }
      case 'question':
        flush();
        out.push(
          fold(
            key,
            e.status === 'waiting' ? 'Answer needed' : 'Question · ' + e.status,
            questionCard(id, e),
            e.status === 'waiting'
          )
        );
        break;
      case 'notice':
      case 'error':
        flush();
        out.push(
          fold(
            key,
            e.type === 'error' ? 'Error' : 'Notice',
            h('div', { class: e.type === 'error' ? 'err' : 'note' }, e.text),
            true
          )
        );
        break;
      case 'turn':
        if (e.status === 'stopped') {
          flush();
          out.push(fold(key, 'Stopped', e.text || 'This turn was stopped.'));
        }
        break;
    }
  }
  flush();
  return out;
}

// textChoices finds a question asked in plain text that ends with a short
// list of options, so the chat can show them as buttons (like the desktop
// apps' question cards). Returns null when the text isn't that.
function textChoices(text) {
  const lines = String(text || '')
    .replace(/\s+$/, '')
    .split('\n');
  const opts = [];
  let i = lines.length - 1;
  for (; i >= 0; i--) {
    const m = lines[i].match(/^\s*(?:[-*•]|\d+[.)])\s+(.+?)\s*$/);
    if (!m) break;
    opts.unshift(m[1].replace(/\*\*|`/g, '').trim());
  }
  if (opts.length < 2 || opts.length > 6 || opts.some((o) => !o || o.length > 160)) return null;
  const lead = lines
    .slice(0, i + 1)
    .join('\n')
    .replace(/\s+$/, '');
  if (!lead.slice(-600).includes('?')) return null;
  return { lead, opts };
}

function choiceCard(id, opts) {
  const send = (text) => api('POST', '/api/conversations/' + id + '/messages', { text });
  const other = h('input', {
    class: 'field',
    style: 'height:36px;margin-top:8px',
    placeholder: 'Something else',
    'aria-label': 'Custom answer',
  });
  const sendOther = button('Send', 'p', async () => {
    const v = other.value.trim();
    if (v) {
      await send(v);
      other.value = '';
    }
  });
  other.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.isComposing) {
      e.preventDefault();
      sendOther.click();
    }
  });
  return h(
    'div',
    { class: 'card ask' },
    h(
      'div',
      { style: 'display:flex;flex-direction:column;gap:8px' },
      opts.map((o) =>
        button(o, '', () => send(o), {
          style: 'justify-content:flex-start;white-space:normal;text-align:left;height:auto;padding:8px 12px',
        })
      )
    ),
    h('div', { class: 'row', style: 'align-items:flex-end' }, other, sendOther)
  );
}

function approvalCard(id, e) {
  const decide = (action) => api('POST', '/api/conversations/' + id + '/decide', { id: e.id, action });
  const prot = !!e.protected;
  const what = e.kind === 'edit' ? 'Homie wants to change ' + (e.title || 'a file') : 'Homie wants to run this';
  if (e.status === 'refused') {
    return h(
      'div',
      { class: 'step' },
      h('span', { class: 'pill r' }, 'refused'),
      ' ',
      h('span', { class: 'mono' }, e.title),
      h('div', { class: 'mu small' }, e.reason)
    );
  }
  if (e.status && e.status !== 'waiting') {
    const ok = e.status === 'approved';
    const gone = e.status === 'expired';
    return h(
      'div',
      { class: 'step' },
      h('span', { class: ok ? 'pill b' : 'pill g' }, ok ? 'approved' : gone ? 'not run' : 'denied'),
      ' ',
      h('span', { class: 'mono' }, e.title),
      h(
        'span',
        { class: 'mu small' },
        ok
          ? e.auto
            ? ' · ran on its own'
            : ' · approved by you'
          : gone
            ? ' · the turn ended before you answered'
            : ' · you said no'
      )
    );
  }
  return h(
    'div',
    { class: 'card ask' + (prot ? ' prot' : '') },
    h(
      'div',
      { class: 'row', style: 'margin-bottom:8px' },
      prot ? h('span', { class: 'pill r' }, 'Protected') : null,
      h('strong', {}, prot ? e.protected + ' is protected' : what)
    ),
    prot
      ? h(
          'p',
          { style: 'margin:0 0 8px;font-size:13.5px' },
          'You marked this as protected. Read the command carefully before you let it run.'
        )
      : null,
    e.reason ? h('p', { class: 'mu', style: 'margin:0 0 8px;font-size:13px' }, e.reason) : null,
    e.danger && !prot
      ? h('p', { class: 'mu', style: 'margin:0 0 8px;font-size:13px' }, 'Asks even in Full access: this ' + e.danger + '.')
      : null,
    e.risky && !e.danger && !prot
      ? h('p', { class: 'mu', style: 'margin:0 0 8px;font-size:13px' }, 'Asks even in Auto: this ' + e.risky + '.')
      : null,
    e.secret && !e.risky && !prot
      ? h(
          'p',
          { class: 'mu', style: 'margin:0 0 8px;font-size:13px' },
          'This ' + e.secret + '. Auto mode lets secret reads run.'
        )
      : null,
    e.kind === 'edit' ? null : h('div', { class: 'cmdbox' }, e.title),
    e.detail ? h('pre', { class: 'term mono', style: 'margin-top:8px;font-size:12px' }, e.detail) : null,
    h(
      'div',
      { class: 'row', style: 'margin-top:12px' },
      prot ? button('Run it anyway', 'd', () => decide('approve')) : button('Approve', 'p', () => decide('approve')),
      prot ? null : button('Always allow in this conversation', '', () => decide('always')),
      button(prot ? 'Skip it' : 'Deny', '', () => decide('deny'))
    )
  );
}

function questionCard(id, e) {
  const qs = e.questions || [];
  if (e.status && e.status !== 'waiting') {
    return h(
      'div',
      { class: 'step' },
      h('span', { class: 'pill g' }, e.status === 'answered' ? 'answered' : 'skipped'),
      ' ',
      qs.map((q, i) => h('span', {}, q.question + ' ', h('strong', {}, ((e.answers || [])[i] || []).join(', '))))
    );
  }
  const picked = qs.map(() => []);
  const others = qs.map(() =>
    h('input', {
      class: 'field',
      style: 'height:36px;margin-top:6px',
      placeholder: 'Something else',
      'aria-label': 'Other answer',
    })
  );
  const send = (answers) => api('POST', '/api/conversations/' + id + '/decide', { id: e.id, action: 'approve', answers });
  const single = qs.length === 1 && !qs[0].multi;
  return h(
    'div',
    { class: 'card ask' },
    qs.map((q, i) =>
      h(
        'div',
        { style: 'margin-bottom:10px' },
        q.header ? h('div', { class: 'mu small' }, q.header) : null,
        h('div', { style: 'font-weight:600;margin-bottom:10px' }, q.question),
        h(
          'div',
          { style: 'display:flex;flex-direction:column;gap:8px' },
          (q.options || []).map((o, j) => {
            const b = h(
              'button',
              {
                class: 'btn' + (single && j === 0 ? ' on' : ''),
                type: 'button',
                style: 'justify-content:flex-start;white-space:normal;text-align:left;height:auto;padding:8px 12px',
              },
              h(
                'span',
                {},
                h('strong', {}, o.label),
                o.description ? h('span', { class: 'mu', style: 'font-weight:400' }, ' · ' + o.description) : null
              )
            );
            b.addEventListener(
              'click',
              busy(b, async () => {
                if (single) {
                  await send([[o.label]]);
                  return;
                }
                const list = picked[i];
                const k = list.indexOf(o.label);
                if (q.multi) {
                  if (k >= 0) list.splice(k, 1);
                  else list.push(o.label);
                } else {
                  list.length = 0;
                  list.push(o.label);
                }
                b.parentElement.querySelectorAll('button').forEach((x) => x.classList.remove('on'));
                b.parentElement.querySelectorAll('button').forEach((x) => {
                  if (list.includes(x.querySelector('strong').textContent)) x.classList.add('on');
                });
              })
            );
            return b;
          })
        ),
        others[i]
      )
    ),
    h(
      'div',
      { class: 'row' },
      button(single ? 'Send my answer' : 'Send answers', 'p', () =>
        send(qs.map((q, i) => (others[i].value.trim() ? [others[i].value.trim()] : picked[i])))
      ),
      button('Skip', '', () => api('POST', '/api/conversations/' + id + '/decide', { id: e.id, action: 'deny' }))
    )
  );
}
