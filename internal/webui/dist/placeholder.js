// Minimal placeholder client: setup, sign in, show identity, sign out.
// Replaced by the real frontend in a later phase.
let csrf = '';

const $ = (id) => document.getElementById(id);
const show = (id) => {
  for (const s of ['setup', 'login', 'me']) $(s).hidden = s !== id;
};

async function api(method, path, body) {
  const headers = {};
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  if (csrf && method !== 'GET') headers['X-CSRF-Token'] = csrf;
  const res = await fetch('/api/v2' + path, {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
    credentials: 'same-origin',
  });
  const data = res.status === 204 ? null : await res.json().catch(() => null);
  if (!res.ok) throw new Error(data?.error?.message || res.statusText);
  return data;
}

function showMe(me) {
  csrf = me.csrf || '';
  $('me-json').textContent = JSON.stringify(me, null, 2);
  show('me');
}

async function boot() {
  $('error').textContent = '';
  try {
    const setup = await api('GET', '/setup');
    if (setup.needed) return show('setup');
    showMe(await api('GET', '/auth/me'));
  } catch {
    show('login');
  }
}

function formJSON(form) {
  return Object.fromEntries(new FormData(form).entries());
}

async function submit(e, path) {
  e.preventDefault();
  $('error').textContent = '';
  try {
    showMe(await api('POST', path, formJSON(e.target)));
  } catch (err) {
    $('error').textContent = err.message;
  }
}

$('setup-form').addEventListener('submit', (e) => submit(e, '/setup'));
$('login-form').addEventListener('submit', (e) => submit(e, '/auth/login'));
$('logout').addEventListener('click', async () => {
  await api('POST', '/auth/logout').catch(() => {});
  csrf = '';
  show('login');
});

boot();
