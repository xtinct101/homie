'use strict';
function usage(n, max) {
  if (!max) return muted('Unknown');
  const pct = Math.round((100 * n) / max);
  return h(
    'div',
    { class: 'usage' },
    gb(n) + ' / ' + gb(max) + ' GiB · ' + pct + '%',
    h(
      'div',
      { class: 'track' },
      h('div', {
        style: { width: Math.min(100, pct) + '%', background: pct >= 85 ? '#ffbc6b' : 'var(--lime)' },
      })
    )
  );
}
function driveSummary(node) {
  if (node.drive_error) return h('div', { class: 'note' }, node.drive_error);
  if (!node.drives?.length) return null;
  const passed = node.drives.filter((d) => ['PASSED', 'OK'].includes(d.health)).length;
  const unknown = node.drives.filter((d) => d.health === 'UNKNOWN').length;
  const failed = node.drives.length - passed - unknown;
  return h(
    'details',
    { class: 'drives', open: failed > 0 },
    h(
      'summary',
      {},
      icon('chevron', 14),
      'Physical drives · ',
      passed,
      ' passed',
      unknown ? ' · ' + unknown + ' unknown' : '',
      failed ? badge(failed + ' failed', 'r') : null
    ),
    resourceTable(
      '',
      ['Device', 'Model', 'Size', 'SMART'],
      node.drives.map((d) => [
        d.device,
        d.model || '—',
        d.size ? gb(d.size) + ' GiB' : '—',
        badge(d.health, d.health === 'UNKNOWN' ? 'g' : ['PASSED', 'OK'].includes(d.health) ? '' : 'r'),
      ])
    ),
    muted('Last drive check ' + ago(node.drives_at))
  );
}

function rate(n) {
  const units = ['B/s', 'KiB/s', 'MiB/s', 'GiB/s'];
  let i = 0;
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024;
    i++;
  }
  return n.toFixed(i ? 1 : 0) + ' ' + units[i];
}

function pageProxmox(main, id) {
  let sort = 'id';
  const tabs = h('div', { class: 'seg' });
  const redraw = dashboard(main, 'Proxmox', (lab, refresh) => {
    const g = lab.guests.find((g) => g.id === Number(id));
    if (id && !g) return jump('Guest unavailable · All guests', 'proxmox');
    const guestLink = (g) => jump(g.name || String(g.id), 'proxmox/' + g.id);
    const backup = (g) =>
      g.backup
        ? h('span', { title: when(g.backup) }, ago(g.backup))
        : muted(lab.backup_error ? 'Unknown' : 'None found');
    const cpu = (r) => (r.status === 'stopped' ? '—' : Math.round(100 * r.cpu) + '%');
    const disk = (g) => (g.type === 'qemu' && !g.disk ? muted('Unknown') : usage(g.disk, g.maxdisk));
    const status = (g) =>
      actions(
        badge(g.status, g.status === 'running' ? '' : 'g'),
        g.protected ? badge('Protected', 'r') : null
      );
    const guestActions = (g) =>
      actions(
        ...(g.status === 'running' ? ['reboot', 'shutdown', 'snapshot'] : ['start', 'snapshot']).map((op) =>
          button(op === 'reboot' ? 'Restart' : op[0].toUpperCase() + op.slice(1), 's', () =>
            confirmRun({ what: 'guest', guest: g.id, do: op }, refresh)
          )
        )
      );
    const metrics = (r) => [
      ['CPU', cpu(r)],
      ['Memory', gb(r.mem) + ' / ' + gb(r.maxmem) + ' GiB'],
    ];
    if (g) {
      const key = 'guest/' + g.id;
      const workload = lab.containers.filter((c) => c.guest_id === g.id);
      return [
        actions(
          jump([icon('back', 14), 'Guests'], 'proxmox', 'back-link'),
          muted(g.node + ' / ' + g.type.toUpperCase() + ' ' + g.id)
        ),
        h(
          'div',
          { class: 'spread' },
          actions(h('h1', {}, g.name), status(g), g.self ? badge('Homie runs here', 'b') : null),
          guestActions(g)
        ),
        trends(g.name + ' · ' + (g.ip || g.node), key, [...metrics(g), ['Root disk', disk(g)]]),
        numberStrip([
          ['vCPUs', g.cores],
          ['Uptime', Math.floor(g.uptime / 3600) + ' h'],
          ['Latest backup', backup(g)],
        ]),
        g.rates
          ? panel(
              'I/O since last sample',
              h(
                'div',
                { class: 'spread' },
                ['Received', 'Sent', 'Disk read', 'Disk write'].map((label, i) =>
                  h('div', { class: 'metric' }, muted(label), h('b', {}, rate(g.rates[i])))
                )
              )
            )
          : null,
        actions(
          g.docker
            ? jump('Docker · ' + workload.length + ' containers', 'docker/host/' + g.id, 'btn on')
            : muted(g.docker_error ? 'Docker unavailable' : 'No Docker workloads'),
          investigate(g.name + ' (' + g.id + ')', key)
        ),
      ];
    }
    set(
      tabs,
      ['id', 'cpu', 'mem', 'disk'].map((k, i) =>
        button(['ID', 'CPU', 'RAM', 'Disk'][i], 's' + (sort === k ? ' on' : ''), () => {
          sort = k;
          redraw();
        })
      )
    );
    const guests = [...lab.guests].sort((a, b) => (sort === 'id' ? a.id - b.id : b[sort] - a[sort]));
    const storageHistory = h(
      'details',
      { class: 'storage-history' },
      h('summary', {}, icon('chevron', 14), 'Storage history')
    );
    storageHistory.ontoggle = () => {
      if (storageHistory.open && storageHistory.childElementCount === 1)
        storageHistory.append(
          h(
            'div',
            { class: 'grid' },
            lab.storage.map((s) =>
              trends(s.name, 'storage/' + s.node + '/' + s.name, [
                null,
                null,
                ['Used', usage(s.disk, s.maxdisk)],
              ])
            )
          )
        );
    };
    const recent = guests.filter((g) => g.backup && Date.now() - g.backup < 26 * 3600000).length;
    return [
      h(
        'div',
        { class: 'overview' },
        lab.nodes.map((n) =>
          trends(n.name + ' · ' + n.status + ' · ' + n.cores + ' CPUs', 'node/' + n.name, [
            ...metrics(n),
            ['Root disk', usage(n.disk, n.maxdisk)],
          ])
        ),
        panel(
          'Storage',
          lab.storage.map((s) =>
            h(
              'div',
              { class: 'storage' },
              h('strong', {}, s.name),
              s.status === 'available' ? usage(s.disk, s.maxdisk) : badge(s.status, 'a')
            )
          ),
          muted(
            lab.backup_error
              ? 'Backup coverage unknown'
              : recent + ' of ' + guests.length + ' guests backed up in 26 h'
          )
        )
      ),
      lab.nodes.map(driveSummary),
      guests
        .filter((g) => g.maxdisk && g.disk / g.maxdisk >= 0.85)
        .map((g) =>
          h(
            'div',
            { class: 'note spread' },
            h('strong', {}, g.name + ' · Root disk at ' + Math.round((100 * g.disk) / g.maxdisk) + '%'),
            jump('Inspect guest', 'proxmox/' + g.id)
          )
        ),
      h(
        'div',
        { class: 'spread' },
        actions(muted('Sort by'), tabs),
        investigate('Proxmox capacity and backup coverage')
      ),
      resourceTable(
        'Guests · ' +
          guests.filter((g) => g.status === 'running').length +
          ' / ' +
          guests.length +
          ' running',
        ['Guest', 'Status', 'CPU', 'Memory', 'Root disk', 'Backup', 'Docker'],
        guests.map((g) => [
          h(
            'div',
            {},
            guestLink(g),
            h('div', {}, muted(g.type.toUpperCase() + ' ' + g.id + (g.ip ? ' · ' + g.ip : '')))
          ),
          status(g),
          g.status === 'running' ? cpu(g) : '—',
          usage(g.mem, g.maxmem),
          disk(g),
          backup(g),
          g.docker
            ? jump(g.apps + ' apps', 'docker/host/' + g.id)
            : g.docker_error
              ? badge('Unknown', 'a')
              : '—',
        ])
      ),
      lab.storage.length ? storageHistory : null,
    ];
  });
}
