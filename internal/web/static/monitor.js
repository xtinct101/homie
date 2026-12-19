'use strict';
// Shared dashboard controls. Workload actions all use confirmRun in app.js.
function jump(label, route, cls = '') {
  return h('a', { href: '#' + route, class: cls || 'resource' }, label);
}

function investigate(subject, key) {
  return button([icon('terminal'), 'Ask Homie'], 's on', () => {
    const range = S.range || '24h';
    const period = key ? ' over the last ' + range : '';
    S.chat.start('Check ' + subject + period + '. What needs attention?', key ? { key, range } : null);
  });
}

function badge(text, tone = '') {
  return h('span', { class: 'pill ' + tone }, text);
}
function muted(text) {
  return h('span', { class: 'mu small' }, text);
}
function actions(...kids) {
  return h('div', { class: 'row' }, kids);
}
function panel(title, ...kids) {
  return h('section', { class: 'card' }, h('h2', {}, title), kids);
}
function numberStrip(items) {
  return h(
    'div',
    { class: 'card measures' },
    items.map(([name, value]) => h('div', {}, muted(name), h('strong', {}, value)))
  );
}
function resourceTable(title, headers, rows, empty, cls = '') {
  return h(
    'section',
    { class: 'card resources ' + cls },
    title ? h('h2', {}, title) : null,
    rows.length
      ? h(
          'table',
          {},
          h(
            'thead',
            {},
            h(
              'tr',
              {},
              headers.map((x) => h('th', {}, x))
            )
          ),
          h(
            'tbody',
            {},
            rows.map((row) =>
              h(
                'tr',
                {},
                row.map((x, i) => h('td', { 'data-label': headers[i] }, x))
              )
            )
          )
        )
      : h('div', { class: 'empty mu' }, empty || 'Nothing to show.')
  );
}

// The same navigation stays mounted for both dashboards, even during a slow read.
function resourceTree(lab) {
  const tree = root.querySelector('.tree');
  const docker = route().startsWith('docker') || ['containers', 'stacks'].includes(route());
  const selected = Number(route().split('/')[docker ? 2 : 1]);
  const prefix = docker ? 'docker/host/' : 'proxmox/';
  const link = (label, path, up) => jump([h('i', { class: up ? 'online' : '' }), label], path, 'tree-link');
  if (tree.sample !== lab) {
    const offset = tree.scrollTop;
    const open = new Set([...tree.querySelectorAll('details[open]')].map((el) => el.dataset.host));
    set(tree, h('h2', {}, 'Resources'));
    for (const node of lab.nodes) {
      tree.append(jump([icon('server'), node.name], 'proxmox', 'tree-link node'));
      for (const g of lab.guests.filter((g) => g.node === node.name)) {
        const cs = lab.containers.filter((c) => c.guest_id === g.id);
        const host = link(
          [g.name, h('span', { class: 'host-count' }, g.id)],
          'proxmox/' + g.id,
          g.status === 'running'
        );
        if (!g.docker && !g.docker_error) {
          tree.append(host);
          continue;
        }
        const details = h(
          'details',
          { 'data-host': g.id, open: open.has(String(g.id)) },
          h('summary', {}, icon('chevron', 14), host),
          jump('Host overview', 'docker/host/' + g.id, 'tree-link mu'),
          cs.map((c) =>
            link(
              c.name,
              'docker/container/' + g.id + '/' + c.id,
              c.state === 'running' && c.health !== 'unhealthy'
            )
          )
        );
        tree.append(details);
      }
    }
    tree.sample = lab;
    tree.scrollTop = offset;
  }
  for (const group of tree.querySelectorAll('details')) {
    group.querySelector('summary a').hash = prefix + group.dataset.host;
    if (docker && Number(group.dataset.host) === selected && tree.path !== route()) group.open = true;
  }
  for (const a of tree.querySelectorAll('a')) {
    const path = a.hash.slice(1);
    const active =
      route() === path || (path.startsWith('docker/container/') && route().startsWith(path + '/'));
    if (active && !a.classList.contains('mu')) a.setAttribute('aria-current', 'page');
    else a.removeAttribute('aria-current');
  }
  tree.path = route();
}

function dashboard(main, title, draw, tools) {
  const body = h('div', { class: 'dashboard' });
  const time = muted('');
  const warning = h('div', { class: 'err', hidden: true });
  let loading = false;
  let displayed;
  const reload = () => refresh(true);
  function paint(lab) {
    if (!main.isConnected) return;
    time.textContent =
      (lab.stale ? 'Stale · ' : 'Updated ') + (Date.parse(lab.updated) > 0 ? ago(lab.updated) : 'no reading');
    resourceTree(lab);
    const expanded = [...body.querySelectorAll('details')].map((d) => d.open);
    set(body, labErrors(lab), draw(lab, reload));
    body.querySelectorAll('details').forEach((d, i) => {
      if (expanded[i]) d.open = true;
    });
    displayed = lab;
  }
  async function refresh(force = false) {
    if (loading || !main.isConnected) return;
    loading = true;
    try {
      const lab = await api('GET', '/api/lab' + (force ? '?refresh=1' : ''));
      if (!main.isConnected) return;
      for (const k of ['nodes', 'storage', 'guests', 'containers', 'stacks']) lab[k] ||= [];
      warning.hidden = true;
      if (force || !displayed || displayed.updated !== lab.updated || displayed.stale !== lab.stale) {
        S.lab = lab;
        paint(lab);
      } else if (!lab.stale) time.textContent = 'Updated ' + ago(lab.updated);
    } catch (e) {
      if (!displayed) set(body);
      warning.hidden = false;
      warning.textContent = 'Could not refresh the lab. ' + e.message;
    } finally {
      loading = false;
    }
  }
  main.append(
    adminHead(title, '', actions(time, button([icon('refresh', 14), 'Refresh'], 's', reload))),
    warning,
    tools || '',
    body
  );
  if (S.lab) paint(S.lab);
  else set(body, muted('Reading the lab…'));
  if (!S.lab || S.lab.stale || Date.now() - Date.parse(S.lab.updated) > 25000) refresh();
  every(30000, () => {
    if (!document.hidden && !document.querySelector('.veil')) refresh();
  });
  return () => {
    if (displayed) paint(displayed);
  };
}

// Chart one resource at a time. Blank intervals are missing readings.
function trends(title, key, metrics) {
  const graph = h('div');
  const ranges = h('div', { class: 'seg' });
  const box = panel('', graph);
  graph.className = 'plot';
  set(box, h('div', { class: 'spread' }, h('h2', {}, title), ranges), graph);
  let generation = 0;
  async function load(range) {
    const request = ++generation;
    S.range = range;
    set(
      ranges,
      ['1h', '24h', '7d'].map((r) => button(r, 's' + (range === r ? ' on' : ''), () => load(r)))
    );
    try {
      const { points } = await api('GET', '/api/monitor?key=' + encodeURIComponent(key) + '&range=' + range);
      if (request !== generation) return;
      const end = Date.now();
      const requested = { '1h': 3600000, '24h': 86400000, '7d': 604800000 }[range];
      // New installations have only a few samples. Label the actual window.
      const duration =
        points.length > 1 ? Math.min(requested, Math.max(60000, end - points[0].t)) : requested;
      const elapsed =
        duration < 3600000 ? Math.ceil(duration / 60000) + ' min' : (duration / 3600000).toFixed(1) + ' h';
      const step = Math.max(60000, duration / 144);
      const svg = svgEl('svg', {
        viewBox: '0 0 480 96',
        preserveAspectRatio: 'none',
        width: '100%',
        height: 96,
        class: 'spark',
        role: 'img',
        'aria-label': title + ' · ' + range,
      });
      svg.append(
        svgEl('path', {
          d: 'M0 24H480 M0 48H480 M0 72H480',
          stroke: 'var(--rule)',
          'stroke-dasharray': '5 5',
        })
      );
      const scale = points.reduce((v, p) => Math.max(v, ...p.values), 100);
      const legend = actions();
      metrics.forEach((metric, i) => {
        if (!metric) return;
        const [label, value] = metric;
        const color = ['var(--lime)', '#a1b6ff', '#ffbc6b'][i];
        legend.append(
          h('div', { class: 'metric' }, h('span', { style: { color } }, '● ' + label), h('strong', {}, value))
        );
        let d = '',
          prev = 0;
        for (const p of points) {
          const v = p.values[i];
          if (v < 0) {
            prev = 0;
            continue;
          }
          const x = (1 - (end - p.t) / duration) * 478 + 1,
            y = 94 - (v / scale) * 92;
          d += (prev && p.t - prev < 2.1 * step ? 'L' : 'M') + x + ' ' + y + 'h0.2';
          prev = p.t;
        }
        svg.append(
          svgEl('path', {
            d,
            fill: 'none',
            stroke: color,
            'stroke-width': 2,
            'stroke-linecap': 'round',
            'vector-effect': 'non-scaling-stroke',
          })
        );
      });
      set(
        graph,
        legend,
        points.length > 1
          ? svg
          : h(
              'div',
              { class: 'chart-wait' },
              muted(
                points.length
                  ? 'First reading saved. Waiting for another sample.'
                  : 'Waiting for the first reading.'
              )
            ),
        h(
          'div',
          { class: 'spread' },
          muted('−' + (duration < requested * 0.95 ? elapsed : range)),
          muted('Peak usage · 0–' + Math.ceil(scale) + '%'),
          muted('Now')
        )
      );
    } catch (e) {
      set(graph, muted(e.message));
    }
  }
  load(S.range || '24h');
  return box;
}

function pageAlerts(main) {
  const body = h('div', { class: 'dashboard' });
  const sample = muted('');
  main.classList.add('reading');
  let filter = 'Active';
  main.append(
    adminHead(
      'Alerts',
      sample,
      button([icon('play', 14), 'Run daily check'], 's', async () => {
        const c = await api('POST', '/api/check/run', {});
        go('chat/' + c.id);
      })
    ),
    body
  );
  function paint(a) {
    showAlertCount(a);
    const open = a.alerts || [];
    const ack = (a.active || []).filter((i) => !open.some((o) => o.key === i.key));
    const row = (item, canAck) =>
      h(
        'div',
        { class: 'incident' },
        badge(item.kind, item.resolved ? '' : item.level === 'critical' ? 'r' : 'a'),
        h(
          'div',
          { class: 'summary' },
          h('strong', {}, item.title),
          h(
            'div',
            {},
            muted(
              [item.where, item.source, item.detail, when(item.resolved || item.since)]
                .filter(Boolean)
                .join(' · ')
            )
          )
        ),
        actions(
          jump(item.kind === 'Release' ? 'View release' : 'Inspect', item.route, 'btn s'),
          item.kind === 'Release' ? null : investigate([item.where, item.title].join(' · ')),
          canAck
            ? button(item.source === 'Daily check' || item.kind === 'Release' ? 'Dismiss' : 'Acknowledge', 's', async () => {
                await api('POST', '/api/alerts/dismiss', { key: item.key });
                await draw();
                refreshSide();
              })
            : null
        )
      );
    const stale = !a.updated || Date.now() - a.updated > 150000;
    sample.textContent = stale ? 'Awaiting a fresh sample' : 'Updated ' + ago(a.updated);
    const groups = { Active: open, Acknowledged: ack, Resolved: a.history || [] };
    const items = groups[filter];
    const empty = {
      Active: 'No active alerts',
      Acknowledged: 'No acknowledged alerts',
      Resolved: 'No resolved incidents yet',
    };
    const tabs = h(
      'div',
      { class: 'view-tabs row' },
      Object.entries(groups).map(([label, group]) =>
        h(
          'button',
          {
            class: 'tab',
            type: 'button',
            'aria-pressed': String(filter === label),
            onclick: () => {
              filter = label;
              paint(a);
            },
          },
          label,
          group.length ? h('span', { class: 'count' }, group.length) : null
        )
      )
    );
    set(
      body,
      a.error ? h('div', { class: 'err' }, a.error) : null,
      stale ? h('div', { class: 'note' }, 'No recent sample. Monitoring status is unknown.') : null,
      a.updates ? h('section', { class: 'daily spread' },
        h('div', {}, h('strong', {}, 'Docker updates'), h('div', {}, muted(a.updates))),
        jump('Review', 'docker/updates', 'btn s')) : null,
      tabs,
      items.length
        ? h(
            'section',
            { class: 'incidents' },
            items.map((x) => row(x, filter === 'Active'))
          )
        : h(
            'div',
            { class: 'quiet' },
            icon(filter === 'Active' && !stale && !a.error ? 'clear' : 'bell', 22),
            empty[filter]
          ),
      h(
        'section',
        { class: 'daily spread' },
        actions(
          icon('clock', 18),
          h(
            'div',
            {},
            h('strong', {}, 'Daily AI check'),
            h(
              'div',
              {},
              muted(
                S.state.daily_check === 'off'
                  ? 'Off'
                  : !S.state.learn_done
                    ? 'Paused until you review your lab.'
                    : 'Scheduled for ' + S.state.daily_check
              )
            )
          )
        ),
        actions(
          a.check
            ? jump(
                'Last check · ' + when(a.check.time) + (a.check.running ? ' · running' : ''),
                'chat/' + a.check.conv_id
              )
            : null,
          !S.state.learn_done ? jump('Review lab', 'learn', 'btn s') : jump('Lab settings', 'settings/lab', 'btn s')
        )
      )
    );
  }
  async function draw() {
    try {
      const a = await api('GET', '/api/alerts');
      if (!main.isConnected) return;
      S.alerts = a;
      paint(a);
    } catch (e) {
      set(body, h('div', { class: 'err' }, e.message));
    }
  }
  if (S.alerts) paint(S.alerts);
  draw();
  every(30000, draw);
}
