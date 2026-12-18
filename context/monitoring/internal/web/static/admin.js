const message = document.querySelector('#message');
const accountEmail = document.querySelector('#account-email');
const kumaDetails = document.querySelector('#kuma-details');
const usersRoot = document.querySelector('#users');
const loginsRoot = document.querySelector('#logins');
const requestsRoot = document.querySelector('#requests');
const sessionsRoot = document.querySelector('#sessions');

document.querySelector('#logout').addEventListener('click', async () => {
  await fetch('/api/auth/logout', { method: 'POST' }).catch(() => {});
  window.location.assign('/login');
});

document.querySelector('#add-user').addEventListener('submit', async (event) => {
  event.preventDefault();
  const form = event.currentTarget;
  await act('/api/admin/users', 'POST', {
    email: form.email.value,
    name: form.name.value,
    isAdmin: form.isAdmin.checked,
  });
  form.reset();
});

start();

async function start() {
  try {
    const session = await request('/api/session');
    accountEmail.textContent = session.user.isAdmin
      ? `${session.user.email} · Administrator`
      : session.user.email;

    if (!session.user.isAdmin) {
      return;
    }

    for (const section of document.querySelectorAll('.admin-only')) {
      section.hidden = false;
    }
    await refresh();
  } catch (error) {
    setMessage(error.message);
  }
}

async function refresh() {
  const [users, logins, requests, sessions, kuma] = await Promise.all([
    request('/api/admin/users'),
    request('/api/admin/logins'),
    request('/api/admin/requests'),
    request('/api/admin/sessions'),
    request('/api/admin/kuma'),
  ]);

  renderKuma(kuma);
  renderUsers(users.users);
  renderLogins(logins.logins);
  renderRequests(requests.requests);
  renderSessions(sessions.sessions);
}

function renderKuma(kuma) {
  const rows = [
    ['Status', kuma.available ? 'Online' : 'Offline'],
    ['Metrics URL', kuma.url],
    ['Username', kuma.username],
    ['API key', kuma.apiKeyConfigured ? 'Configured' : 'Missing'],
  ];
  if (kuma.available) {
    rows.push(['Monitors', String(kuma.monitorCount || 0)]);
  }
  if (kuma.error) {
    rows.push(['Error', kuma.error]);
  }

  kumaDetails.replaceChildren(
    element(
      'dl',
      { class: 'detail-list' },
      ...rows.flatMap(([label, value]) => [
        element('div', {},
          element('dt', { text: label }),
          element('dd', { text: value }),
        ),
      ]),
    ),
  );
}

function renderLogins(logins) {
  loginsRoot.replaceChildren(
    dataTable(
      ['E-mail', 'Login ID', 'Requested', 'Expires', 'Client', ''],
      logins.map((entry) =>
        element(
          'tr',
          {},
          element('td', { text: entry.email }),
          element('td', { text: entry.login_id }),
          element('td', { text: formatDate(entry.created_at) }),
          element('td', { text: formatDate(entry.expires_at) }),
          element('td', {
            class: 'truncate',
            title: entry.user_agent || '',
            text: entry.user_agent || '—',
          }),
          actionsCell(
            element('button', {
              type: 'button',
              text: 'Confirm',
              onclick: () => act(`/api/admin/logins/${entry.id}/confirm`, 'POST'),
            }),
            element('button', {
              type: 'button',
              class: 'danger',
              text: 'Revoke',
              onclick: () => act(`/api/admin/logins/${entry.id}`, 'DELETE'),
            }),
          ),
        ),
      ),
    ),
  );
}

function renderUsers(users) {
  usersRoot.replaceChildren(
    dataTable(
      ['E-mail', 'Name', 'Role', 'Added', ''],
      users.map((user) =>
        element(
          'tr',
          {},
          element('td', { text: user.email }),
          element('td', { text: user.name || '—' }),
          element('td', { text: user.isAdmin ? 'Administrator' : 'User' }),
          element('td', { text: formatDate(user.createdAt) }),
          actionsCell(
            element('button', {
              type: 'button',
              text: user.isAdmin ? 'Remove admin' : 'Make admin',
              onclick: () =>
                act(`/api/admin/users/${user.id}`, 'PATCH', { isAdmin: !user.isAdmin }),
            }),
            element('button', {
              type: 'button',
              class: 'danger',
              text: 'Remove',
              onclick: () => {
                if (confirm(`Remove ${user.email} from the allowlist?`)) {
                  act(`/api/admin/users/${user.id}`, 'DELETE');
                }
              },
            }),
          ),
        ),
      ),
    ),
  );
}

function renderRequests(requests) {
  requestsRoot.replaceChildren(
    dataTable(
      ['E-mail', 'First requested', 'Last requested', ''],
      requests.map((entry) =>
        element(
          'tr',
          {},
          element('td', { text: entry.email }),
          element('td', { text: formatDate(entry.created_at) }),
          element('td', { text: formatDate(entry.last_requested_at) }),
          actionsCell(
            element('button', {
              type: 'button',
              text: 'Approve',
              onclick: () => act(`/api/admin/requests/${entry.id}/approve`, 'POST'),
            }),
            element('button', {
              type: 'button',
              class: 'danger',
              text: 'Reject',
              onclick: () => act(`/api/admin/requests/${entry.id}`, 'DELETE'),
            }),
          ),
        ),
      ),
    ),
  );
}

function renderSessions(sessions) {
  sessionsRoot.replaceChildren(
    dataTable(
      ['E-mail', 'Signed in', 'Last seen', 'Client', ''],
      sessions.map((session) =>
        element(
          'tr',
          { class: session.current ? 'current-session' : '' },
          element(
            'td',
            {},
            element(
              'span',
              {},
              session.email,
              session.current ? element('span', { class: 'badge session-badge', text: 'this session' }) : '',
            ),
          ),
          element('td', { text: formatDate(session.authorized_at) }),
          element('td', { text: formatDate(session.last_seen_at) }),
          element('td', {
            class: 'truncate',
            title: session.user_agent || '',
            text: session.user_agent || '—',
          }),
          session.current
            ? actionsCell(element('span', { class: 'muted session-note', text: 'Current session' }))
            : actionsCell(
                element('button', {
                  type: 'button',
                  class: 'danger',
                  text: 'Revoke',
                  onclick: () => act(`/api/admin/sessions/${session.id}`, 'DELETE'),
                }),
              ),
        ),
      ),
    ),
  );
}

async function act(url, method, body) {
  setMessage('');
  try {
    await request(url, {
      method,
      headers: body ? { 'Content-Type': 'application/json' } : {},
      body: body ? JSON.stringify(body) : undefined,
    });
    await refresh();
    setMessage('Saved.');
  } catch (error) {
    setMessage(error.message);
  }
}

async function request(url, options) {
  const response = await fetch(url, options);
  if (response.status === 401) {
    window.location.assign('/login');
  }
  const body = await response.json().catch(() => ({}));
  if (!response.ok) {
    throw new Error(body.error || `Request failed (${response.status}).`);
  }
  return body;
}

function actionsCell(...children) {
  return element('td', {}, element('div', { class: 'actions' }, ...children));
}

function dataTable(headers, rows) {
  if (rows.length === 0) {
    return element('p', { class: 'muted', text: 'None.' });
  }

  for (const row of rows) {
    Array.from(row.children).forEach((cell, index) => {
      cell.dataset.label = headers[index] || '';
    });
  }

  return element(
    'div',
    { class: 'table-wrap' },
    element(
      'table',
      { class: 'data-table' },
      element('thead', {}, element('tr', {}, ...headers.map((header) => element('th', { text: header })))),
      element('tbody', {}, ...rows),
    ),
  );
}

function formatDate(value) {
  if (!value) {
    return '—';
  }
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? String(value) : date.toLocaleString();
}

function setMessage(text) {
  message.textContent = text;
}

function element(tag, props = {}, ...children) {
  const node = document.createElement(tag);
  for (const [key, value] of Object.entries(props)) {
    if (key === 'class') {
      node.className = value;
    } else if (key === 'text') {
      node.textContent = value;
    } else if (key === 'onclick') {
      node.addEventListener('click', value);
    } else if (value !== undefined && value !== null && value !== false) {
      node.setAttribute(key, String(value));
    }
  }
  for (const child of children) {
    node.append(child instanceof Node ? child : document.createTextNode(String(child)));
  }
  return node;
}
