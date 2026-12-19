'use strict';

async function homieReleaseCard(box) {
  const endpoint = '/api/homie/release';
  const active = (job) => ['download','install'].includes(job?.phase);
  let watching = false;
  const error = h('div', {class:'err', role:'alert', hidden:true});
  function showError(e) {
    error.hidden = false;
    error.textContent = e.message;
  }
  async function check(body) {
    error.hidden = true;
    try {
      const status = await api('POST', endpoint, body);
      draw(status);
      refreshSide();
    } catch (e) {
      showError(e);
    }
  }
  // Keep watching across a service restart. Never retry the installation POST.
  async function watch(version) {
    if (watching) return;
    watching = true;
    const deadline = Date.now() + 6 * 60 * 1000;
    while (box.isConnected && Date.now() < deadline) {
      await new Promise(resolve => setTimeout(resolve, 2000));
      if (!box.isConnected) return;
      let st;
      try {
        const res = await fetch(endpoint, {cache:'no-store', signal:AbortSignal.timeout(6000)});
        if (res.status === 401) { location.reload(); return; }
        if (!res.ok) throw Error();
        st = await res.json();
      } catch {
        set(box, h('h2',{},'Updating Homie'), h('p',{role:'status'},'Waiting for Homie to reconnect…'));
        continue;
      }
      if (st.job?.phase === 'complete' && st.installed === version) {
        location.reload();
        return;
      }
      if (!active(st.job)) {
        watching = false;
        draw(st);
        if (st.job?.phase === 'complete') showError(Error('The installed version differs from the expected release. Refresh before retrying.'));
        return;
      }
      draw(st);
    }
    watching = false;
    set(box, h('h2', {}, 'Homie'), h('p', {class:'note'}, 'The update could not be confirmed. Check the service before retrying.'),
      button('Refresh status', 's', () => location.reload()));
  }
  function confirmUpdate(st) {
    sheet((dialog, close) => {
      const notice = h('div', {class:'err',role:'alert'});
      const approve = button('Install ' + st.latest + ' and restart', 'p', async () => {
        let job;
        try {
          job = await api('POST','/api/homie/install',{version:st.latest,digest:st.digest,confirm:true});
        } catch (e) {
          notice.textContent = e.message;
          return;
        }
        close();
        draw({...st,job});
      });
      set(dialog, h('h2',{},'Update Homie to ' + st.latest + '?'),
        h('p',{},'Homie will verify the download, back up both executables and restart briefly. If startup fails, it will try to restore ' + st.installed + '.'),
        h('p',{class:'note'},'Wait for any external jobs to finish. Keep a current guest backup in case application data needs recovery.'),
        notice, actions(button('Cancel','',close), approve));
    });
  }
  function draw(st) {
    if (active(st.job)) {
      set(box, h('h2', {}, 'Updating Homie to ' + st.job.version),
        h('p',{role:'status'},h('span',{class:'spin'}),' ', st.job.message),
        muted('This page will reconnect after the restart.'));
      watch(st.job.version);
      return;
    }
    const latest = st.latest;
    const title = st.error ? 'Check failed' : !st.checked ? 'Not checked yet' :
      !latest ? 'No stable release published' : st.development ? 'Development build' :
      st.available ? 'Update available' : latest === st.installed ? 'Up to date' : 'Ahead of latest release';
    const token = h('input', {type:'password', autocomplete:'new-password', class:'field',
      'aria-label':'GitHub release token', placeholder:st.connected ? 'Replace token' : 'Fine-grained GitHub token'});
    const auth = h('details', {open:false},
      h('summary', {}, st.connected ? 'GitHub access · Token saved' : 'Connect private repository'),
      h('p', {class:'small mu'}, 'Public releases need no token. For private access, use a fine-grained token limited to xtinct101/homie with read-only Contents access. Only the Homie server needs this token.'),
      token,
      actions(button('Save and check', 's', async () => {
        const value = token.value.trim();
        if (!value) throw new Error('Enter a GitHub token first.');
        token.value = '';
        await check({token:value});
      }), st.connected ? button('Remove token', 's danger', () => check({token:''})) : null,
        h('a', {class:'resource', href:'https://github.com/settings/personal-access-tokens/new', target:'_blank', rel:'noopener noreferrer'}, 'Create token on GitHub')));
    const published = latest && (st.available || st.development);
    const path = st.package ? h('details', {class:'release-path'},
      h('summary', {}, 'Manual update instructions'),
      h('ol', {},
        h('li', {}, 'Download ', h('code',{},st.package), ' from the release and extract it on a computer with SSH access to the Proxmox node.'),
        h('li', {}, 'Wait for active chats, approvals and lab jobs to finish.'),
        h('li', {}, 'Open a terminal in the extracted folder and run ', h('code',{},'bash update.sh'), '. Confirm the Proxmox node and guest before the restart.')))
      : muted('Review the release page for installation instructions. No Linux amd64 update bundle was found.');
    set(box,
      h('div',{class:'spread'},actions(h('h2',{},'Homie'),badge(title,st.error || st.available ? 'a' : 'g')),
        button([icon('refresh',14),'Check now'],'s',()=>check({}))),
      actions('Installed ' + st.installed, latest ? muted((st.error ? 'Last known stable ' : 'Latest stable ') + latest) : null),
      muted('Checks every 6 hours' + (st.checked ? ' · Last attempt ' + ago(st.checked) : '') +
        (st.error && st.successful ? ' · Last success ' + when(st.successful) : '') + ' · Installs only with your approval'),
      st.job?.message && Date.now() - st.job.updated < 86400000 ?
        h('div', {class:st.job.phase === 'complete' ? 'small' : 'note', role:'status'}, st.job.message) : null,
      error, st.error || st.delivery_error ? h('div',{class:'note'},st.error || st.delivery_error) : null,
      st.development && latest ? muted('This build has no release version to compare. Review the changes before switching to a stable build.') : null,
      st.available && !st.error && !st.installable ? muted('In-app installation is unavailable for this release or host.') : null,
      actions(st.installable ? button('Update to ' + latest, 'p', () => confirmUpdate(st)) : null,
        h('a',{class:'btn s',href:st.url,target:'_blank',rel:'noopener noreferrer'},
          latest ? 'View ' + latest + ' on GitHub' : 'GitHub releases')),
      latest && st.notes ? h('details', {}, h('summary', {}, 'Release notes · ' + latest),
        h('div',{class:'release-notes'},st.notes)) : null,
      published && !st.error ? path : null,
      auth);
  }
  set(box, muted('Reading Homie release status…'));
  try { draw(await api('GET', endpoint)); }
  catch (e) {
    set(box,h('h2',{},'Homie'),error,button('Retry','s',()=>homieReleaseCard(box)));
    showError(e);
  }
}
