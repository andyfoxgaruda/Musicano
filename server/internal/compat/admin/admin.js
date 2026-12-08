'use strict';

const byId = (id) => document.getElementById(id);
const state = { tokens: null, refreshing: null, setup: false, query: '', offset: 0, audioURL: null, trackAction: null };
const pageSize = 40;
const apiRoot = new URL('../api/v1', document.baseURI).pathname;
const setupFragment = new URLSearchParams(location.hash.slice(1));
let setupToken = setupFragment.get('setup') || '';
if (setupFragment.has('setup')) {
  history.replaceState(history.state, '', location.pathname + location.search);
}

function element(tag, text) {
  const node = document.createElement(tag);
  if (text !== undefined && text !== null) node.textContent = String(text);
  return node;
}

function button(text, action) {
  const node = element('button', text);
  node.type = 'button';
  node.addEventListener('click', () => run(action, node));
  return node;
}

function notice(text, error = false) {
  const banner = byId('message');
  banner.textContent = text;
  banner.hidden = !text;
  banner.toggleAttribute('data-error', error);
}

async function run(action, control) {
  notice('');
  const dialog = control?.closest('dialog');
  const errorMessage = dialog?.querySelector('.dialog-error');
  if (errorMessage) errorMessage.hidden = true;
  if (control) control.disabled = true;
  try { await action(); }
  catch (error) {
    if (dialog?.open && errorMessage) {
      errorMessage.textContent = error.message;
      errorMessage.hidden = false;
    } else notice(error.message, true);
  }
  finally { if (control) control.disabled = false; }
}

function bind(id, action) {
  const control = byId(id);
  control.addEventListener('click', () => run(action, control));
}

function form(id, action) {
  byId(id).addEventListener('submit', (event) => {
    event.preventDefault();
    const target = event.currentTarget;
    const data = new FormData(target);
    run(() => action(data, target), event.submitter);
  });
}

async function fetchAPI(path, options = {}, retry = true) {
  const headers = new Headers(options.headers);
  if (state.tokens) headers.set('Authorization', 'Bearer ' + state.tokens.access_token);
  const response = await fetch(apiRoot + path, { ...options, headers, credentials: 'omit' });
  if (response.status === 401 && retry && state.tokens) {
    if (!state.refreshing) {
      state.refreshing = send('/auth/refresh', 'POST', { refresh_token: state.tokens.refresh_token }, false)
        .then((next) => { state.tokens = next; })
        .catch(() => {
          resetSession();
          throw new Error('Your session expired. Sign in again.');
        })
        .finally(() => { state.refreshing = null; });
    }
    await state.refreshing;
    return fetchAPI(path, options, false);
  }
  if (!response.ok) {
    const body = await response.json().catch(() => ({}));
    const error = new Error(body.error || 'Request failed (' + response.status + ').');
    error.status = response.status;
    throw error;
  }
  return response;
}

async function api(path, options, retry) {
  const response = await fetchAPI(path, options, retry);
  if (response.status === 204 || !(response.headers.get('Content-Type') || '').includes('application/json')) return null;
  return response.json();
}

function send(path, method, values, retry) {
  return api(path, { method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(values) }, retry);
}

function resetSession() {
  state.tokens = null;
  state.panel = null;
  state.libraryId = "";
  state.offset = 0;
  state.query = '';
  byId('search').reset();
  byId('auth').hidden = false;
  byId('console').hidden = true;
  byId('navigation').hidden = true;
  byId('logout').hidden = true;
  const audio = byId('player');
  audio.pause();
  audio.removeAttribute('src');
  audio.hidden = true;
  if (state.audioURL) URL.revokeObjectURL(state.audioURL);
  state.audioURL = null;
}

async function checkServer() {
  const server = await api('/server');
  byId('server-name').textContent = server.name || 'Musicano';
  state.setup = server.setup_required;
  byId('auth-title').textContent = state.setup ? 'Create an administrator' : 'Sign in';
  byId('sign-in-submit').textContent = state.setup ? 'Create account' : 'Sign in';
  byId('setup-field').hidden = !state.setup || Boolean(setupToken);
  const setupKey = byId('sign-in').elements.setup_key;
  setupKey.required = state.setup && !setupToken;
  byId('sign-in').elements.password.autocomplete = state.setup ? 'new-password' : 'current-password';
}

form('sign-in', async (data, target) => {
  const credentials = { username: data.get('username'), password: data.get('password') };
  if (state.setup) {
    try {
      await send('/auth/setup', 'POST', { ...credentials, setup_key: setupToken || data.get('setup_key') });
    } catch (error) {
      // The link can expire when the container restarts before setup.
      if (setupToken && error.status === 403) {
        setupToken = '';
        await checkServer();
        throw new Error('This setup link expired. Open the current link from the server logs.');
      }
      throw error;
    }
    setupToken = '';
    state.setup = false;
  }
  state.tokens = await send('/auth/login', 'POST', credentials);
  target.reset();
  const user = await api('/auth/me');
  if ((user.user || user).role !== 'admin') {
    await api('/auth/logout', { method: 'POST' });
    resetSession();
    throw new Error('This console requires an administrator account.');
  }
  state.user = user.user || user;
  for (const id of ['console', 'navigation', 'logout']) byId(id).hidden = false;
  byId('auth').hidden = true;
  await view('overview');
});

bind('logout', async () => {
  try { await api('/auth/logout', { method: 'POST' }, false); }
  finally { resetSession(); await checkServer(); }
});

const labels = {
  name: 'Server name', tracked: 'Indexed tracks', tracks: 'Tracks', libraries: 'Libraries', users: 'Users',
  scanned: 'Tracks scanned', running: 'Running', error: 'Error', enabled: 'Enabled', paused: 'Paused',
  pending: 'Pending', ready: 'Analyzed', failed: 'Failed', model: 'Analysis model',
  webdav: 'WebDAV', writable: 'File writes', status: 'Status', duplicate_files: 'Duplicate files',
  engine_available: 'Analysis engine available', total: 'Tracks in analysis index', active_track_id: 'Active track ID',
};

function definitionList(id, values) {
  const list = byId(id);
  list.replaceChildren();
  for (const [key, value] of Object.entries(values || {})) {
    if (value === null || value === '' || !['string', 'number', 'boolean'].includes(typeof value)) continue;
    if (key === 'id' || key.endsWith('_at')) continue;
    const label = labels[key] || key.replaceAll('_', ' ');
    list.append(element('dt', label), element('dd', typeof value === 'boolean' ? (value ? 'Yes' : 'No') : value));
  }
}

async function overview() {
  const requests = [
    ['/admin/scan/status', (body) => definitionList('scan-state', body)],
    ['/analysis/status', (body) => definitionList('analysis-state', body)],
    ['/admin/status', (body) => {
      state.writable = body.writable;
      definitionList('system-state', body);
    }],
    ['/providers', (body) => {
      const list = byId('providers');
      list.replaceChildren(...(body.providers || []).map((provider) => element('li', provider.name)));
    }],
    ['/admin/logs?limit=8', (body) => {
      const events = (body.items || []).map((event) => element('li', `${event.action}: ${event.subject}`));
      byId('audit-events').replaceChildren(...(events.length ? events : [element('li', 'No file activity yet.') ]));
    }],
  ];
  const results = await Promise.allSettled(requests.map(async ([path, display]) => display(await api(path))));
  const failure = results.find((result) => result.status === 'rejected');
  if (failure) throw failure.reason;
}

async function view(name) {
  state.panel = name;
  for (const panel of document.querySelectorAll('[data-panel]')) panel.hidden = panel.id !== name;
  for (const control of byId('navigation').querySelectorAll('button')) {
    if (control.dataset.view === name) control.setAttribute('aria-current', 'page');
    else control.removeAttribute('aria-current');
  }
  const load = { overview, library: tracksView, libraries, connections, files, users };
  await load[name]();
}

for (const control of byId('navigation').querySelectorAll('button')) {
  control.addEventListener('click', () => run(() => view(control.dataset.view), control));
}

bind('refresh-overview', overview);
bind('scan', async () => {
  await api('/admin/scan', { method: 'POST' });
  notice('Scan requested. Refresh status to check progress.');
});
for (const id of ['pause', 'resume', 'retry']) {
  bind(id, async () => {
    await api('/analysis/' + id, { method: 'POST' });
    await overview();
  });
}
bind('backup', async () => {
  const body = await api('/admin/backup', { method: 'POST' });
  const path = body?.file || body?.path;
  notice(path ? 'Backup saved as ' + path + '.' : 'Backup created.');
});
bind('health', async () => {
  const result = await api('/admin/health');
  notice(result.status === 'ok' ? 'The server database is responding.' : 'Server health is unavailable.');
});

async function tracksView() {
  const result = await api('/libraries');
  const select = byId('track-library');
  populateLibraries(select, result.libraries);
  const all = element('option', 'All libraries');
  all.value = '';
  select.prepend(all);
  select.value = state.libraryId || '';
  state.libraryId = select.value;
  await library();
}

byId('track-library').addEventListener('change', (event) => run(async () => {
  state.libraryId = event.target.value;
  state.offset = 0;
  await library();
}));

async function libraries(poll = true) {
  const [result, scan] = await Promise.all([api('/admin/libraries'), api('/admin/scan/status')]);
  if (state.panel !== 'libraries') return;
  byId('add-library').disabled = !result.library_parent;
  byId('library-parent').textContent = result.library_parent
    ? 'Library parent: ' + result.library_parent
    : 'Set MUSICANO_LIBRARY_PARENT on the server to add existing folders here.';
  const target = result.libraries.find((library) => library.id === scan.library_id);
  byId('library-scan-status').textContent = scan.running
    ? (target ? 'Scanning ' + target.name : 'Scanning libraries') + ' · ' + scan.scanned + ' tracks checked'
    : scan.pending ? 'Scan queued'
      : scan.error || (scan.finished_at ? 'Last scan checked ' + scan.scanned + ' tracks.' : '');
  const rows = result.libraries.map((library) => {
    const row = element('tr');
    row.append(element('td', library.name), element('td', library.path), element('td', library.tracks));
    const actions = element('td');
    actions.append(
      button('Browse', async () => {
        state.libraryId = String(library.id);
        state.query = '';
        state.offset = 0;
        byId('search').elements.q.value = '';
        await view('library');
      }),
      button('Rename', () => libraryDialog(library)),
      button('Scan changes', () => scanLibrary(library, '')),
      button('Verify files', () => scanLibrary(library, '?mode=verify')),
    );
    row.append(actions);
    return row;
  });
  byId('library-list').replaceChildren(...rows);
  clearTimeout(state.scanTimer);
  if (poll && (scan.running || scan.pending)) {
    state.scanTimer = setTimeout(() => {
      if (state.panel === 'libraries') run(libraries);
    }, 1200);
  }
}

function libraryDialog(item) {
  state.libraryEdit = item;
  const form = byId('library-form');
  form.reset();
  form.querySelector('.dialog-error').hidden = true;
  byId('library-action-title').textContent = item ? 'Rename library' : 'Add library';
  byId('library-folder-field').hidden = Boolean(item);
  form.elements.path.required = !item;
  form.elements.name.value = item?.name || '';
  byId('library-dialog').showModal();
}

async function scanLibrary(item, mode) {
  await api('/admin/libraries/' + item.id + '/scan' + mode, { method: 'POST' });
  await libraries();
  notice((mode ? 'Verification queued for ' : 'Scan queued for ') + item.name + '.');
}

bind('cancel-library', () => byId('library-dialog').close());
bind('add-library', () => libraryDialog(null));
bind('refresh-libraries', libraries);
form('library-form', async (data) => {
  const item = state.libraryEdit;
  const name = data.get('name').trim();
  if (item) await send('/admin/libraries/' + item.id, 'PATCH', { name });
  else await send('/admin/libraries', 'POST', { name, path: data.get('path').trim().replaceAll('\\', '/') });
  byId('library-dialog').close();
  await libraries();
  notice(item ? 'Library renamed.' : 'Library added. Initial scan queued.');
});

function addressField(label, url) {
  const field = element('label', label);
  const input = element('input');
  input.value = url;
  input.readOnly = true;
  input.addEventListener('focus', () => input.select());
  field.append(input);
  return field;
}

async function connections() {
  const [settings, server] = await Promise.all([api('/admin/connections'), api('/server')]);
  const origin = new URL('../', document.baseURI).href.replace(/\/$/, '');
  const cards = [
    ['Musicano', 'Use your Musicano account in the Musicano client.', ''],
    ['OpenSubsonic', settings.legacy_password_auth
      ? 'Use a client with password authentication. Its API is under /rest/.'
      : 'Password-based clients require MUSICANO_LEGACY_PASSWORD_AUTH.', ''],
    ['WebDAV', settings.webdav
      ? 'Use HTTP Basic authentication with your Musicano account.'
      : 'Set MUSICANO_WEBDAV on the server to enable WebDAV.', '/dav/'],
  ];
  byId('connection-options').replaceChildren(...cards.map(([title, detail, suffix]) => {
    const card = element('article');
    card.className = 'panel';
    card.append(element('h3', title), element('p', detail));
    if ((title !== 'OpenSubsonic' || settings.legacy_password_auth) &&
        (title !== 'WebDAV' || settings.webdav)) {
      card.append(addressField('Current address', origin + suffix));
      if (settings.public_url && settings.public_url !== origin) {
        card.append(addressField('Remote HTTPS address', settings.public_url + suffix));
      }
    }
    return card;
  }));
  definitionList('connection-settings', {
    name: server.name,
    listen_address: settings.listen_address,
    public_url: settings.public_url || 'Not configured',
    webdav: settings.webdav,
    legacy_password_auth: settings.legacy_password_auth,
    writable: settings.writable,
  });
}

bind('refresh-connections', connections);

async function library() {
  const params = new URLSearchParams({ q: state.query, offset: state.offset, limit: pageSize });
  if (state.libraryId) params.set('library_id', state.libraryId);
  const result = await api('/tracks?' + params);
  const tbody = byId('tracks');
  tbody.replaceChildren();
  if (!result.tracks.length) {
    const cell = element('td', 'No matching tracks.');
    cell.colSpan = 5;
    const row = element('tr');
    row.append(cell);
    tbody.append(row);
  }
  for (const track of result.tracks) {
    const row = element('tr');
    for (const value of [track.title, track.artist, track.album, track.format]) row.append(element('td', value));
    const actions = element('td');
    actions.append(button('Test playback', () => testPlayback(track)));
    if (state.writable && track.path.toLowerCase().endsWith('.flac')) {
      actions.append(button('Tags', () => openTrackAction(track, 'tags')));
      actions.append(button('Artwork', () => openTrackAction(track, 'artwork')));
    }
    if (state.writable) {
      for (const [label, kind] of [['Rename', 'rename'], ['Move', 'move'], ['Trash', 'trash']]) {
        actions.append(button(label, () => openTrackAction(track, kind)));
      }
    }
    row.append(actions);
    tbody.append(row);
  }
  byId('page').textContent = result.tracks.length
    ? (state.offset + 1) + '–' + (state.offset + result.tracks.length)
    : '0 tracks';
  byId('previous').disabled = state.offset === 0;
  byId('next').disabled = result.tracks.length < pageSize;
}

form('search', async (data) => {
  state.query = data.get('q').trim();
  state.offset = 0;
  await library();
});
byId('previous').addEventListener('click', () => run(async () => {
  state.offset = Math.max(0, state.offset - pageSize);
  await library();
}));
byId('next').addEventListener('click', () => run(async () => {
  state.offset += pageSize;
  await library();
}));

async function testPlayback(track) {
  if (track.size > 32 * 1024 * 1024) throw new Error('Test playback supports tracks up to 32 MiB.');
  const response = await fetchAPI('/tracks/' + track.id + '/stream');
  const media = await response.blob();
  const audio = byId('player');
  audio.pause();
  if (state.audioURL) URL.revokeObjectURL(state.audioURL);
  state.audioURL = URL.createObjectURL(media);
  audio.src = state.audioURL;
  audio.hidden = false;
  await audio.play();
  notice('Playing ' + track.title + '.');
}

function input(name, text, initial = '', type = 'text') {
  const label = element('label', text);
  const control = element('input');
  control.name = name;
  control.type = type;
  if (type !== 'file') control.value = initial;
  else {
    control.accept = 'image/png,image/jpeg';
    control.required = true;
  }
  label.append(control);
  return label;
}

function openTrackAction(track, kind) {
  const area = byId('track-fields');
  area.replaceChildren();
  state.trackAction = { track, kind };
  const titles = { tags: 'Edit tags', artwork: 'Change embedded artwork', rename: 'Rename file', move: 'Move file', trash: 'Move to trash' };
  byId('track-action-title').textContent = titles[kind];
  byId('track-dialog').querySelector('.dialog-error').hidden = true;
  byId('submit-track').textContent = kind === 'trash' ? 'Move to trash' : 'Save';
  if (kind === 'tags') {
    const entries = [
      ['title', 'Title', track.title],
      ['artist', 'Artist', track.artist],
      ['album', 'Album', track.album],
      ['albumartist', 'Album artist', track.album_artist],
      ['genre', 'Genre', track.genre],
    ];
    for (const [key, label, value] of entries) area.append(input(key, label, value || ''));
  } else if (kind === 'artwork') area.append(input('artwork', 'JPEG or PNG', '', 'file'));
  else if (kind === 'rename') area.append(input('name', 'New filename', track.path.split('/').pop()));
  else if (kind === 'move') area.append(input('path', 'New relative path', track.path));
  else area.append(element('p', 'Move ' + track.path + ' to recoverable trash?'));
  byId('track-dialog').showModal();
}

byId('cancel-track').addEventListener('click', () => byId('track-dialog').close());

function readImage(file) {
  if (!file || file.size === 0 || file.size > 5 * 1024 * 1024) {
    throw new Error('Choose a JPEG or PNG image up to 5 MiB.');
  }
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(reader.result.split(',')[1]);
    reader.onerror = () => reject(new Error('The image could not be read.'));
    reader.readAsDataURL(file);
  });
}

form('track-action', async (data) => {
  const { track, kind } = state.trackAction;
  const values = Object.fromEntries(data);
  switch (kind) {
    case 'tags': {
      const current = { ...track, albumartist: track.album_artist };
      const changed = Object.fromEntries(Object.entries(values).filter(([key, value]) => value !== (current[key] || '')));
      if (Object.keys(changed).length) await send('/tracks/' + track.id + '/metadata', 'PATCH', changed);
      break;
    }
    case 'artwork':
      await send('/tracks/' + track.id + '/artwork', 'PUT', { image_base64: await readImage(values.artwork) });
      break;
    case 'rename': await send('/files/' + track.id + '/rename', 'PATCH', values); break;
    case 'move': await send('/files/' + track.id + '/move', 'POST', values); break;
    case 'trash': await api('/files/' + track.id, { method: 'DELETE', headers: { 'X-Musicano-Confirm': 'trash' } }); break;
  }
  byId('track-dialog').close();
  await library();
  notice('File updated.');
});

async function files() {
  const [libraryResult, trashResult] = await Promise.all([api('/libraries'), api('/trash')]);
  for (const select of document.querySelectorAll('.library-select')) {
    populateLibraries(select, libraryResult.libraries);
  }
  for (const id of ['upload', 'mkdir']) {
    for (const control of byId(id).elements) control.disabled = !state.writable;
  }
  const list = byId('trash');
  list.replaceChildren();
  for (const item of trashResult.items || trashResult.trash || []) {
    const row = element('li', item.path);
    if (state.writable) row.append(button('Restore', async () => {
      await api('/trash/' + encodeURIComponent(item.id) + '/restore', { method: 'POST' });
      await files();
      notice('File restored.');
    }));
    list.append(row);
  }
  if (!list.childElementCount) list.append(element('li', 'Trash is empty.'));
}

function populateLibraries(select, libraries) {
  const value = select.value;
  const options = libraries.map((library) => {
    const option = element('option', library.name);
    option.value = library.id;
    return option;
  });
  select.replaceChildren(...options);
  if (options.some((option) => option.value === value)) select.value = value;
}

bind('refresh-files', files);
form('upload', async (data, target) => {
  const path = data.get('path').trim();
  const params = new URLSearchParams({ library_id: data.get('library_id'), path });
  await api('/files/upload?' + params, { method: 'POST', body: data.get('file') });
  target.reset();
  notice('Upload complete. A library scan will index the file.');
});
form('mkdir', async (data, target) => {
  await send('/files/directories', 'POST', { library_id: Number(data.get('library_id')), path: data.get('path').trim() });
  target.elements.path.value = '';
  notice('Directory created.');
});

async function users() {
  const result = await api('/admin/users');
  const list = byId('user-list');
  list.replaceChildren();
  for (const account of result.users || []) {
    const row = element('li', account.username + ' (' + account.role + ')');
    if (account.role !== 'admin') row.append(button('Set library access', () => permissionDialog(account)));
    if (account.id !== state.user.id) {
      row.append(button('Delete account', async () => {
        if (!confirm('Permanently delete ' + account.username + ' and their Musicano data?')) return;
        await api('/admin/users/' + account.id, { method: 'DELETE', headers: { 'X-Musicano-Confirm': 'delete-user' } });
        await users();
        notice('Account deleted.');
      }));
    }
    list.append(row);
  }
}

bind('refresh-users', users);
form('new-user', async (data, target) => {
  await send('/admin/users', 'POST', Object.fromEntries(data));
  target.reset();
  await users();
  notice('Account created.');
});

async function permissionDialog(account) {
  state.permissionUser = account;
  const result = await api('/libraries');
  const target = byId('permission-form');
  target.reset();
  populateLibraries(target.elements.library_id, result.libraries);
  byId('permission-user').textContent = account.username;
  byId('permission-dialog').querySelector('.dialog-error').hidden = true;
  byId('permission-dialog').showModal();
}

byId('cancel-permission').addEventListener('click', () => byId('permission-dialog').close());
form('permission-form', async (data) => {
  const selected = data.get('access');
  if (!selected) throw new Error('Choose library access.');
  const path = '/admin/users/' + state.permissionUser.id + '/libraries/' + data.get('library_id');
  await send(path, 'PUT', { read: selected !== 'none', write: selected === 'write' });
  byId('permission-dialog').close();
  notice('Library access updated.');
});

run(checkServer);

let pollingStatus = false;
setInterval(async () => {
  if (pollingStatus || document.hidden || !state.tokens || byId('overview').hidden) return;
  pollingStatus = true;
  try {
    const [scan, analysis] = await Promise.all([api('/admin/scan/status'), api('/analysis/status')]);
    definitionList('scan-state', scan);
    definitionList('analysis-state', analysis);
  } catch {
    // Manual refresh can surface request errors without interrupting another action.
  } finally {
    pollingStatus = false;
  }
}, 5000);
