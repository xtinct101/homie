'use strict';
function pageDocker(main, tab = 'stacks') {
  const [, , host, name] = route().split('/');
  const search = h('input', {
    class: 'field',
    type: 'search',
    value: S.search || '',
    placeholder: 'Filter by host, project, image…',
    'aria-label': 'Filter Docker resources',
  });
  const summary = h('div', { class: 'docker-summary' });
  const tools = h(
    'div',
    { class: 'docker-tools' },
    summary,
    h(
      'div',
      { class: 'spread' },
      h(
        'div',
        { class: 'row' },
        ['stacks', 'containers', 'hosts', 'updates'].map((t) =>
          jump(t[0].toUpperCase() + t.slice(1), 'docker/' + t, 'tab' + (t === tab ? ' selected' : ''))
        )
      ),
      h('label', { class: 'search' }, icon('search', 16), search)
    )
  );
  const overview = !host;
  const scanControl = tab === 'updates' ? registryScanControl() : null;
  let renderRows;
  search.addEventListener('input', () => {
    S.search = search.value;
    renderRows?.();
  });
  if (!overview) search.value = '';
  dashboard(
    main,
    'Docker',
    (lab, refresh) => {
      scanControl?.attach(lab.scan || {}, refresh);
      const g = lab.guests.find((g) => g.id === Number(host));
      const list = lab.containers.filter((c) => !host || c.guest_id === Number(host));
      const stacks = lab.stacks.filter((s) => !host || s.guest_id === Number(host));
      const active = (c) => c.state === 'running';
      const hostLink = (c) => jump(c.guest, 'docker/host/' + c.guest_id);
      const stackLink = (c, s) => jump(s, 'docker/stack/' + c.guest_id + '/' + encodeURIComponent(s));
      const health = (c) =>
        badge(
          active(c) && c.health ? c.health : c.state,
          c.health === 'unhealthy' || c.state === 'restarting'
            ? 'r'
            : !active(c) || c.health === 'starting'
              ? 'g'
              : ''
        );
      const deferred = new Set(lab.scan?.checks?.filter((x) => x.candidates?.length).map((x) => x.id));
      const update = (cs) => {
        const checked = cs.filter((c) => c.checked).length;
        const available = cs.filter((c) => c.update).length;
        if (!checked && !available) return muted('Not checked');
        const coverage = checked < cs.length ? muted(checked + ' of ' + cs.length + ' checked') : null;
        if (!available) return coverage || (cs.some((c) => deferred.has(c.id)) ? muted('Deferred') : 'Current');
        return actions(jump(available + ' available', 'docker/updates', 'pill a'), coverage);
      };
      const ops = (what, c, verbs) =>
        actions(
          ...verbs.map((op) =>
            button(
              [
                icon(
                  {
                    logs: 'logs',
                    start: 'play',
                    stop: 'stop',
                    restart: 'refresh',
                    update: 'refresh',
                    deploy: 'play',
                  }[op],
                  14
                ),
                op[0].toUpperCase() + op.slice(1),
              ],
              op === 'stop' ? 's danger' : 's',
              () => confirmRun({ what, guest: c.guest_id, name: c.name, do: op }, refresh)
            )
          )
        );
      const matches = (...values) =>
        values.join(' ').toLowerCase().includes(search.value.trim().toLowerCase());
      const containers = (cs) =>
        resourceTable(
          overview ? '' : 'Containers',
          ['Container', 'Status', 'Host', 'Stack', 'CPU', 'RAM', 'Updates', ''],
          cs.map((c) => [
            h(
              'div',
              {},
              jump(c.name, 'docker/container/' + c.guest_id + '/' + c.id),
              c.protected ? badge('Protected', 'r') : null,
              h('div', {}, muted(c.image))
            ),
            health(c),
            hostLink(c),
            c.stack ? stackLink(c, c.stack) : 'Standalone',
            c.stats ? c.stats.cpu.toFixed(1) + '%' : '—',
            c.stats ? c.stats.usage.split(' / ')[0] : '—',
            update([c]),
            ops('container', c, ['logs']),
          ]),
          'No matching containers.'
        );
      const projects = (ss) =>
        resourceTable(
          overview ? '' : 'Stacks',
          ['Stack', 'Host', 'Containers', 'Status', 'Updates'],
          ss.map((s) => {
            const cs = list.filter((c) => c.guest_id === s.guest_id && c.stack === s.name);
            const bad = cs.some((c) => c.health === 'unhealthy' || c.state === 'restarting');
            return [
              actions(stackLink(s, s.name), s.protected ? badge('Protected', 'r') : null),
              hostLink(s),
              s.running + ' / ' + s.total,
              bad
                ? badge('Degraded', 'r')
                : s.total === 0
                  ? muted('Unknown')
                  : s.running === s.total
                    ? badge('Running')
                    : badge(s.running ? 'Partial' : 'Stopped', 'g'),
              update(cs),
            ];
          }),
          'No matching stacks.',
          'stack-list'
        );
      if (host && !g) return jump('Guest unavailable · All hosts', 'docker/hosts');
      const crumbs = host
        ? actions(
            jump([icon('back', 14), 'Stacks'], 'docker', 'back-link'),
            jump(g.name, 'docker/host/' + host),
            jump('LXC / VM ' + host, 'proxmox/' + host)
          )
        : null;
      if (tab === 'container') {
        const c = list.find((c) => c.id === name);
        if (!c)
          return [crumbs, muted('Container unavailable or recreated. Open the current host inventory.')];
        const key = 'container/' + host + '/' + c.id;
        const project = stacks.find((s) => s.name === c.stack);
        const view = route().split('/')[4] || 'overview';
        const path = 'docker/container/' + host + '/' + c.id;
        const tabs = actions(
          ...['overview', 'logs', ...(project ? ['compose'] : [])].map((t) =>
            jump(t[0].toUpperCase() + t.slice(1), path + '/' + t, 'tab' + (view === t ? ' selected' : ''))
          )
        );
        const log = h('div');
        if (view === 'logs') {
          set(log, muted('Reading logs…'));
          readDocker({ what: 'container', guest: c.guest_id, name: c.name, do: 'logs' })
            .then((r) => set(log, h('pre', { class: 'term mono' }, r.output || 'No log entries.')))
            .catch((e) => set(log, h('div', { class: 'err' }, e.message)));
        }
        return [
          crumbs,
          h(
            'div',
            { class: 'spread' },
            actions(h('h1', {}, c.name), health(c), c.protected ? badge('Protected', 'r') : null),
            ops('container', c, active(c) || c.state === 'restarting' ? ['restart', 'stop'] : ['start'])
          ),
          tabs,
          view === 'logs'
            ? log
            : view === 'compose' && project
              ? composeFiles(project, refresh)
              : [
                  trends('Resource use', key, [
                    ['CPU', c.stats ? c.stats.cpu.toFixed(2) + '%' : '—'],
                    ['Memory', c.stats?.usage || '—'],
                  ]),
                  numberStrip([
                    ['Restarts', c.restarts ?? '—'],
                    ['Network I/O', c.stats?.network || '—'],
                    ['Block I/O', c.stats?.io || '—'],
                  ]),
                  panel(
                    'Container',
                    ...[
                      ['Image', actions(c.image, update([c]))],
                      ['Status', c.status],
                      ['Ports', c.ports || '—'],
                      ['Project', c.stack ? stackLink(c, c.stack) : 'Standalone'],
                      ['Service', c.service || '—'],
                      ['ID', c.id],
                    ].map(([k, v]) => h('div', { class: 'metadata' }, muted(k), v))
                  ),
                ],
          actions(investigate(c.name + ' on ' + g.name + ' · ' + c.status, key)),
        ];
      }
      if (tab === 'stack') {
        const s = stacks.find((s) => encodeURIComponent(s.name) === name);
        if (!s) return [crumbs, muted('Compose project unavailable.')];
        return [
          crumbs,
          h(
            'div',
            { class: 'spread' },
            actions(h('h1', {}, s.name), muted(s.status), s.protected ? badge('Protected', 'r') : null),
            actions(ops('stack', s, ['start', 'stop', 'restart', 'deploy']), jump('Review updates', 'docker/updates', 'btn s'))
          ),
          composeFiles(s, refresh),
          containers(list.filter((c) => c.stack === s.name)),
          actions(investigate(s.name + ' stack on ' + g.name)),
        ];
      }
      const rows = h('div', { class: 'dashboard' });
      const hosts = lab.guests.filter((g) => g.docker || g.docker_error);
      renderRows = () => {
        const cs = list.filter((c) => matches(c.name, c.stack, c.guest, c.image, c.state, c.health));
        const ss = stacks.filter(
          (s) =>
            matches(s.name, s.guest, ...(s.files || [])) ||
            cs.some((c) => c.stack === s.name && c.guest_id === s.guest_id)
        );
        if (tab === 'updates') return set(rows, imageUpdates(lab, cs, matches, refresh, scanControl));
        if (tab === 'hosts')
          return set(
            rows,
            resourceTable(
              '',
              ['Host', 'Proxmox', 'Docker', 'Stacks', 'Containers'],
              hosts
                .filter((g) => matches(g.name, g.id))
                .map((g) => [
                  jump(g.name, 'docker/host/' + g.id),
                  jump(g.type.toUpperCase() + ' ' + g.id, 'proxmox/' + g.id),
                  g.docker_error || g.stats_error ? badge('Incomplete', 'a') : badge('Connected'),
                  stacks.filter((s) => s.guest_id === g.id).length,
                  g.docker ? g.apps : '—',
                ])
            )
          );
        set(
          rows,
          tab !== 'containers' ? projects(ss) : null,
          tab === 'containers' || host ? containers(cs) : null
        );
      };
      set(
        summary,
        h('span', {}, h('b', {}, stacks.length), stacks.length === 1 ? ' stack' : ' stacks'),
        h('span', {}, h('b', {}, list.filter(active).length + ' / ' + list.length), ' containers running'),
        h('span', {}, h('b', {}, hosts.length), hosts.length === 1 ? ' host' : ' hosts')
      );
      renderRows();
      const problems = list.filter((c) => c.state === 'restarting' || c.health === 'unhealthy');
      return [
        crumbs,
        g ? h('h2', {}, g.name) : null,
        host
          ? muted(
              stacks.length +
                ' stacks · ' +
                list.filter(active).length +
                ' of ' +
                list.length +
                ' containers running'
            )
          : null,
        problems.length
          ? h(
              'div',
              { class: 'note' },
              actions(
                'Needs attention',
                problems.map((c) =>
                  jump(c.guest + ' / ' + c.name, 'docker/container/' + c.guest_id + '/' + c.id)
                )
              )
            )
          : null,
        rows,
      ];
    },
    overview ? tools : null
  );
}

function composeFiles(s, refresh) {
  return panel(
    'Compose source',
    (s.files || []).map((file) =>
      h(
        'div',
        { class: 'spread storage' },
        h('code', {}, file),
        button([icon('write', 14), 'View / edit'], 's on', () => editCompose(s, file, refresh))
      )
    ),
    muted('Deploy applies the whole saved project. Review individual image changes in Updates.')
  );
}

async function readDocker(action) {
  const plan = await api('POST', '/api/lab/plan', action);
  if (!plan.read_only) throw new Error('Expected a read-only action.');
  const result = await api('POST', '/api/lab/run', { ...action, token: plan.token });
  if (!result.ok) throw new Error(result.output);
  return result;
}

async function editCompose(s, file, refresh) {
  const action = { what: 'stack', guest: s.guest_id, name: s.name, file, do: 'view' };
  const original = await readDocker(action);
  let dirty = false;
  sheet(
    (box, close) => {
      box.classList.add('compose-editor');
      const source = h('textarea', {
        class: 'field mono',
        spellcheck: 'false',
        'aria-label': 'Compose YAML',
        wrap: 'off',
      });
      source.value = original.output;
      const initial = source.value;
      const review = button('Review save', 'p', async () => {
        const content = original.output.includes('\r\n')
          ? source.value.replaceAll('\n', '\r\n')
          : source.value;
        await confirmRun({ ...action, do: 'save', revision: original.revision, content }, () => {
          dirty = false;
          close();
          refresh();
        });
      });
      review.disabled = true;
      source.oninput = () => {
        dirty = initial !== source.value;
        review.disabled = !dirty;
      };
      box.append(
        h('h2', {}, s.name + ' · ' + s.guest),
        h('div', { class: 'mono' }, file),
        h(
          'p',
          { class: 'mu small' },
          'Raw YAML may contain secrets. Saving validates the project and leaves running services alone.'
        ),
        source,
        actions(button('Close', '', close), review)
      );
    },
    () => !dirty || confirm('Discard unsaved Compose changes?')
  );
}

// One status poller per Updates page. Reuse the control through inventory
// refreshes and filtering. The job continues on the server after navigation.
function registryScanControl() {
  const element = h('div', {class:'row', 'aria-live':'polite'});
  const status = muted('');
  const start = h('button', { class:'btn s', type:'button', onclick: () => poll(true) }, icon('refresh', 14), 'Scan now');
  element.append(status, start);
  let report, reload, pending = false, running = false, retry = false, last = 0;
  async function poll(begin = false) {
    if (!element.isConnected || pending) return;
    pending = true;
    start.disabled = true;
    if (begin) {
      status.textContent = 'Starting scan…';
    }
    try {
      const state = await api(begin ? 'POST' : 'GET', '/api/updates/scan', begin ? {} : undefined);
      if (!element.isConnected) return;
      retry = false;
      running = state.running;
      start.disabled = running;
      start.hidden = running;
      if (running) {
        set(status, h('span', {class:'spin'}), state.total ? ' Checking images · ' + state.done + ' / ' + state.total : ' Reading Docker inventory…');
      } else {
        status.textContent = state.error && state.error !== report.error ? state.error : '';
        if (state.at !== report.at || (state.error && !report.error)) await reload();
      }
    } catch {
      retry = true;
      status.textContent = 'Reconnecting to scan status…';
      start.disabled = false;
      start.hidden = false;
    } finally {
      last = Date.now();
      pending = false;
    }
  }
  every(2000, () => {
    if (!document.hidden && (running || retry || Date.now() - last > 25000)) poll();
  });
  return { element, attach(scan, refresh) {
    report = scan;
    reload = refresh;
    if (!last) queueMicrotask(() => poll());
  }};
}

function imageUpdates(lab, cs, matches, refresh, scanControl) {
  const scan = lab.scan || {};
  const auto = lab.automation || {};
  const policy = auto.policy || {};
  const history = (auto.history || []).slice(0, 20);
  const checks = scan.checks || [];
  const stale = lab.stale || scan.error || !scan.at || Date.now() - scan.at >= 43200000;
  const byId = new Map(checks.map((x) => [x.id, x]));
  const pending = [], held = [], failed = [], coverage = [];
  const decide = async (key, action) => {
    await api('POST', '/api/updates', { key, action });
    await refresh();
  };
  const short = (digest) => digest ? h('code', { title: digest }, digest.slice(7, 19)) : '';
  for (const c of cs) {
    if (c.state !== 'running') continue;
    const x = byId.get(c.id);
    const name = h('div', {}, jump(c.name, 'docker/container/' + c.guest_id + '/' + c.id),
      h('div', {}, muted([c.guest, c.stack].filter(Boolean).join(' / '))));
    const current = h('div', {}, x?.image || c.image, h('div', {}, x?.version ? 'Version ' + x.version + ' ' : '', short(x?.local)));
    const problem = x?.excluded || x?.problem || (!x ? 'Awaiting scan' : '');
    if (problem || !x?.candidates?.length) {
      (x?.problem ? failed : coverage).push([name, current, problem || (stale ? 'Stale' : 'No change detected')]);
    }
    for (const u of x?.candidates || []) {
      const paused = u.skip || u.until > Date.now();
      const major = u.change === 'Major';
      const review = u.review;
      const vote = auto.votes?.[u.key];
      const recommendation = !stale && !paused && vote && vote.container === c.id && Date.now() - auto.reviewed < 86400000 && auto.reviewed > (u.changed || 0);
      const mode = policy.mode === 'manual' ? 'manual' : policy.services?.[x.workload] === 'inherit' ? policy.mode : policy.services?.[x.workload] || 'manual';
      const project = lab.stacks.find((s) => s.name === c.stack && s.guest_id === c.guest_id);
      const blocked = major ? 'Migration review' : c.protected || project?.protected ? 'Protected' :
        !c.stack ? 'Standalone' : '';
      const research = button('Ask Homie', 's', () => S.chat.start(
        'Read lab monitor updates and research candidate ' + u.key + ' for ' + c.name +
        '. Check official release notes, breaking changes, dependencies, data backups and rollback. Give a recommendation only.'
      ));
      const controls = paused ? actions(
        muted(u.skip ? 'Skipped' : 'Until ' + new Date(u.until).toLocaleDateString()),
        button('Resume', 's', () => decide(u.key, 'reset'))
      ) : actions(
        blocked ? muted(blocked) : !stale ? button('Review update', 's on', () =>
          confirmRun({ what: 'container', do: 'update', name: c.name, guest: c.guest_id, candidate: u.key }, refresh)) : null,
        research,
        button('Later · 7d', 's', () => decide(u.key, 'later')),
        button('Skip', 's', () => decide(u.key, 'skip'))
      );
      (paused ? held : pending).push([
        name.cloneNode(true), current.cloneNode(true),
        h('div', {}, u.tag, h('div', {}, short(u.digest)), u.first_seen ? muted('Seen ' + ago(u.first_seen)) : null),
        h('div', {}, badge(u.change, major ? 'r' : 'a'),
          h('div', {}, muted(auto.paused?.[x.workload] ? 'Automation paused' :
            !blocked && c.health && c.health !== 'none' && c.health !== 'healthy' ? 'Waiting for healthy status' :
            x.manual || major || (mode === 'rules' && u.change !== 'Patch') || u.change === 'Digest changed' ? 'Manual review' + (x.manual ? ' · ' + x.manual : '') :
            mode === 'rules' && x.ai_only ? 'Needs AI managed' :
            mode === 'ai' ? 'AI managed' : mode === 'rules' ? 'Patch rule' : 'Manual')),
          recommendation ? h('div', {}, h('strong', {}, vote.decision.replaceAll('_', ' ')), ' · ', vote.reason, ' ',
            vote.source ? h('a', { href: vote.source, target: '_blank', rel: 'noopener noreferrer', class: 'resource' }, 'Evidence') : null) : null,
          review?.urgent ? badge('Urgent review', 'r') : null,
          review ? h('div', {}, review.summary, ' ',
            h('a', { href: review.source, target: '_blank', rel: 'noopener noreferrer', class: 'resource' }, 'Source'))
            : h('div', {}, muted('Risk unassessed'))),
        controls,
      ]);
    }
  }
  for (const x of checks) {
    if (!x.id && matches(x.name, x.host)) failed.push([x.name, '—', x.problem]);
  }
  const columns = ['Container', 'Running', 'Available', 'Impact', 'Actions'];
  return [
    h('div', { class: 'spread' },
      h('div', {}, h('strong', {}, scan.at ? 'Registry scan · ' + ago(new Date(scan.at)) : 'No scan yet'),
        h('div', {}, muted('Every ' + (policy.scan_hours || 6) + 'h · ' + (policy.mode === 'ai' ? 'AI managed' : policy.mode === 'rules' ? 'Rules based' : 'Manual') + ' · '), jump('Settings', 'settings/updates'))),
      scanControl.element),
    Object.keys(auto.paused || {}).length ? h('div', {class:'note'}, 'Automatic updates paused for ', Object.keys(auto.paused).length, ' service(s). ', jump('Review', 'settings/updates')) : null,
    stale ? h('div', { class: 'note' }, scan.error || 'Awaiting fresh inventory and registry results.') : null,
    resourceTable((stale ? 'Previous scan · ' : 'Available · ') + pending.length, columns, pending,
      failed.length ? 'No updates found, but some images couldn’t be checked. See below.' : 'No matching changes to review.', 'updates-list'),
    failed.length ? resourceTable('Couldn’t check · ' + failed.length, ['Container', 'Image', 'Reason'], failed) : null,
    held.length ? resourceTable('Deferred or skipped', columns, held, '', 'updates-list') : null,
    history.length ? resourceTable('Maintenance history', ['Service', 'When', 'Mode', 'Result', 'Details'],
      history.map((e) => [e.service.split('/').slice(1,4).join(' / ') + (e.tag ? ' · ' + e.tag : ''), when(e.at),
        e.mode === 'ai' ? 'AI' : 'Rules', badge(e.result, e.result === 'Verified' ? '' : e.result === 'Held' ? 'a' : 'r'), e.detail]), '', 'updates-list') : null,
    coverage.length ? resourceTable('No update found or not checked', ['Container', 'Image', 'Result'], coverage) : null,
  ];
}

// The scan names what an app needs. Say what AI managed does about it.
const aiCare = (list) => list.split(' · ').map((x) => ({
  'Writable data': 'Backs up app data first',
  'No Docker health check': 'Checks that it stays up and its web page responds',
  'Pinned by digest': 'Stays pinned',
})[x] || x).join(' · ');

async function loadUpdatePolicy(box) {
  set(box, muted('Reading the last registry scan…'));
  let lab;
  try { lab = await api('GET', '/api/lab'); }
  catch (e) { return set(box, h('div', { class: 'err' }, e.message), button('Retry', 's', () => loadUpdatePolicy(box))); }
  const {policy: p, paused = {}} = lab.automation;
  const select = (label, options, current) => h('select', { class: 'field sel', 'aria-label': label },
    options.map(([key, title]) => h('option', { value: key, selected: key === current }, title)));
  const toggle = (label, checked) => h('input', { type: 'checkbox', checked, 'aria-label': label });
  const field = (label, input) => h('label', { class: 'stack' }, muted(label), input);
  const choices = [['manual','Manual'], ['ai','AI managed'], ['rules','Rules based']];
  const mode = select('Deployment mode', choices, p.mode);
  const interval = select('Check every', [1,3,6].map((n) => [n, n === 1 ? '1 hour' : n + ' hours']), p.scan_hours);
  const start = h('input', { class: 'field', type: 'time', value: p.start });
  const end = h('input', { class: 'field', type: 'time', value: p.end });
  const age = h('input', { class: 'field', type: 'number', min: 0, max: 720, value: p.min_hours });
  const research = toggle('Daily release research', p.research);
  const notify = toggle('Update notifications', p.notify);
  const confirmSafe = toggle('Confirm unattended updates', false);
  const services = new Map();
  const resumes = new Map();
  const inventory = new Map((lab.scan?.checks || []).filter((x) => x.workload).map((x) => [x.workload,x]));
  const rows = [];
  const notes = [];
  for (const id of new Set([...Object.keys(p.services || {}), ...Object.keys(paused), ...inventory.keys()])) {
    const x = inventory.get(id);
    const issue = !x ? 'Missing from current scan' : x.manual || x.excluded || x.problem;
    const care = h('div');
    const label = id.split('/').slice(1,4).join(' / ');
    const control = select(label, [['manual','Manual'],['inherit','Use global mode'],...choices.slice(1)], p.services?.[id] || 'manual');
    services.set(id, control);
    notes.push(() => {
      const effective = control.value === 'inherit' ? mode.value : control.value;
      set(care, issue || !x?.ai_only ? null : muted(effective === 'rules' ? 'Held in Rules based · ' + x.ai_only : aiCare(x.ai_only)));
    });
    const resume = toggle('Clear pause on ' + label, false);
    if (paused[id]) resumes.set(id, resume);
    rows.push(h('div', {class:'spread policy-service'},
      h('div', {}, h('strong', {}, label), h('div', {}, muted(x?.image || id)),
        issue ? muted(issue) : care,
        paused[id] ? h('label', {class:'row'}, resume, 'Clear pause · ' + paused[id]) : null),
      issue && !p.services?.[id] ? muted('Manual only') : control));
  }
  const description = h('p', {class:'mu small'});
  const safety = h('label', {class:'box modeopt'}, confirmSafe,
    h('span', {}, 'I authorize unattended updates for the selected services. They can restart in this window. If an update fails its checks, Homie may restore the old version and the app’s own data from just before the update. Media folders and external databases are not backed up.'));
  const save = button('Save policy', 'p', async () => {
    const selected = {};
    for (const [id,el] of services) if (el.value !== 'manual') selected[id] = el.value;
    if (!safety.hidden && !confirmSafe.checked) throw new Error('Confirm the unattended updates first.');
    if (age.value === '' || !age.checkValidity()) throw new Error('Enter a waiting period from 0 to 720 hours.');
    await api('POST', '/api/updates/policy', {
      policy: { revision: p.revision, mode: mode.value, scan_hours: +interval.value, min_hours: +age.value,
        start: start.value, end: end.value, notify: notify.checked, research: research.checked, services: selected },
      confirmed: confirmSafe.checked, resume: [...resumes].filter(([,el]) => el.checked).map(([id]) => id)
    });
    S.lab = null;
    toast('Update policy saved');
    await loadUpdatePolicy(box);
  });
  const draw = () => {
    notes.forEach((note) => note());
    const n = [...services.values()].filter((el) => el.value !== 'manual').length;
    safety.hidden = mode.value === 'manual' || !n;
    confirmSafe.checked = false;
    const ai = [...services.values()].some((el) => el.value === 'ai' || (el.value === 'inherit' && mode.value === 'ai'));
    description.textContent = mode.value === 'manual' ? 'Manual disables all scheduled deployments. Saved service selections are retained.' :
      n + ' selected. New services stay manual.' + (ai && S.state.daily_check === 'off' ? ' Enable the daily lab check under Lab for AI decisions.' : '');
  };
  box.onchange = (e) => { if (e.target !== confirmSafe) draw(); };
  set(box,
    h('div', {class:'spread'}, h('h2', {}, 'Container updates'), jump('View updates', 'docker/updates')),
    h('p', {class:'mu small'}, 'AI managed allows patches and minor releases after a clean daily check and a positive recommendation. Rules based allows patches without AI, only for services with a passing health check and no writable data. Major releases and tags such as latest always require review.'),
    h('div',{class:'policy-grid'},field('Deployment mode',mode),field('Check every',interval),field('Wait after detection (hours)',age),
      field('Window opens',start),field('Window closes',end),field('Server time zone',h('span',{},lab.zone))),
    h('label',{class:'row'},research,'Research releases during daily checks'),
    h('label',{class:'row'},notify,'Send update summaries and urgent reviews'),
    description,
    h('h2',{}, 'Service permissions'),
    muted('AI managed covers apps with their own data, without a health check or pinned by digest. Failed updates pause that service until reviewed.'),
    rows.length ? rows : h('p', {}, 'No services found. ', jump('Run a registry scan', 'docker/updates')),
    safety, actions(save, muted('Saving clears previous AI decisions.'))
  );
  draw();
}


function updateReviewDetails(plan) {
  const d = plan.update;
  const mounts = d.mounts || [];
  return h('div', { class: 'review-update' },
    d.runtime_only && !plan.blocked?.length ? h('div', {class:'note'},
      h('strong', {}, 'No Docker health check'),
      h('div', {}, 'Homie checks that the container stays up for 30 seconds and that its web page responds, if it has one. An app can still be broken inside, so try it yourself.')) : null,
    mounts.length ? h('section', {}, h('h3', {}, 'Writable data'),
      mounts.map((m) => h('div', { class: 'spread' },
        h('code', {}, m.destination), badge(m.supported ? 'Backed up first' : m.external ? 'Not backed up' : 'Backup plan needed', m.supported || m.external ? 'g' : 'a'))),
      muted('Before deployment, Homie checks for shared data and available space. Backups stay on the guest.')) : null,
    plan.blocked?.length ? h('div', {class:'note'}, h('strong',{}, 'Deployment blocked'),
      plan.blocked.map((reason) => h('div', {}, reason))) : null,
    h('details', {}, h('summary', {}, 'Compose source and image details'),
      (d.include ? [d.include] : d.files || []).map((file) => h('code', {}, file)),
      h('div', { class:'cmdbox' }, plan.command || d.from + ' → ' + d.to + ' @ ' + d.target)));
}
