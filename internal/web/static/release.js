'use strict';

async function homieReleaseCard(box) {
  const endpoint = '/api/homie/release';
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
  function draw(st) {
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
    const path = st.package ? h('div', {class:'release-path'},
      h('strong', {}, 'Manual update'),
      h('ol', {},
        h('li', {}, 'On your Mac, download ', h('code',{},st.package), ' from the release and extract it.'),
        h('li', {}, 'Wait for active chats, approvals and lab jobs to finish.'),
        h('li', {}, 'Open Terminal in the extracted folder and run ', h('code',{},'bash update.sh'), '. Confirm the Proxmox node and guest before the restart.')))
      : muted('Review the release page for installation instructions. No Linux amd64 update bundle was found.');
    set(box,
      h('div',{class:'spread'},actions(h('h2',{},'Homie'),badge(title,st.error || st.available ? 'a' : 'g')),
        button([icon('refresh',14),'Check now'],'s',()=>check({}))),
      actions('Installed ' + st.installed, latest ? muted((st.error ? 'Last known stable ' : 'Latest stable ') + latest) : null),
      muted('Checks every 6 hours' + (st.checked ? ' · Last attempt ' + ago(st.checked) : '') +
        (st.error && st.successful ? ' · Last success ' + when(st.successful) : '') + ' · Installation is manual'),
      error, st.error || st.delivery_error ? h('div',{class:'note'},st.error || st.delivery_error) : null,
      st.development && latest ? muted('This build has no release version to compare. Review the changes before switching to a stable build.') : null,
      published && !st.error ? path : null,
      latest && st.notes ? h('details', {}, h('summary', {}, 'Release notes · ' + latest),
        h('div',{class:'release-notes'},st.notes)) : null,
      actions(h('a',{class:published ? 'btn s on' : 'resource',href:st.url,target:'_blank',rel:'noopener noreferrer'},
        latest ? 'View ' + latest + ' on GitHub' : 'GitHub releases')),
      auth);
  }
  set(box, muted('Reading Homie release status…'));
  try { draw(await api('GET', endpoint)); }
  catch (e) {
    set(box,h('h2',{},'Homie'),error,button('Retry','s',()=>homieReleaseCard(box)));
    showError(e);
  }
}
