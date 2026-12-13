const rack = document.querySelector('#rack');
const summary = document.querySelector('#summary');
const inventoryMeta = document.querySelector('#inventory-meta');
const kumaState = document.querySelector('#kuma-state');
const message = document.querySelector('#message');
const externalSection = document.querySelector('#external-section');
const external = document.querySelector('#external');
const otherSection = document.querySelector('#other-section');
const otherChecks = document.querySelector('#other-checks');
const commit = document.querySelector('#commit');
const adminLink = document.querySelector('#admin-link');

document.querySelector('#logout').addEventListener('click', async () => {
  await fetch('/api/auth/logout', { method: 'POST' }).catch(() => {});
  window.location.assign('/login');
});

let loading = false;

start();

async function start() {
  try {
    const session = await getJSON('/api/session');
    if (!session) {
      return;
    }
    if (session.user.isAdmin) {
      adminLink.hidden = false;
    }

    await refresh();
    window.setInterval(refresh, 15000);
  } catch {
    message.textContent = 'Could not load the rack.';
  }
}

async function refresh() {
  if (loading) {
    return;
  }
  loading = true;
  try {
    const view = await getJSON('/api/rack');
    if (view) {
      render(view);
    }
  } catch (error) {
    message.textContent = 'Could not refresh the rack.';
  } finally {
    loading = false;
  }
}

async function getJSON(url) {
  const response = await fetch(url);
  if (response.status === 401) {
    window.location.assign('/login');
    return null;
  }
  if (!response.ok) {
    throw new Error(`request failed (${response.status})`);
  }
  return response.json();
}

function render(view) {
  const hosts = view.hosts || [];
  message.textContent = view.message || '';
  kumaState.textContent = view.kumaAvailable ? 'Kuma online' : 'Kuma offline';
  kumaState.dataset.state = view.kumaAvailable ? 'online' : 'offline';
  inventoryMeta.textContent = view.generatedAt ? `· inventory ${formatDate(view.generatedAt)}` : '';
  commit.textContent = view.commit ? `· ${view.commit.slice(0, 7)}` : '';

  const counts = { up: 0, down: 0, pending: 0, maintenance: 0, unknown: 0 };
  for (const host of hosts) {
    counts[host.status] = (counts[host.status] || 0) + 1;
  }
  summary.textContent = [
    `${hosts.length} ${hosts.length === 1 ? 'unit' : 'units'}`,
    `${counts.up || 0} up`,
    counts.down ? `${counts.down} down` : '',
    counts.pending ? `${counts.pending} pending` : '',
    counts.maintenance ? `${counts.maintenance} maintenance` : '',
    counts.unknown ? `${counts.unknown} unknown` : '',
  ].filter(Boolean).join(' · ');

  if (!view.inventoryAvailable) {
    rack.replaceChildren(element('p', { class: 'rack-empty', text: view.message || 'No declared inventory yet.' }));
    externalSection.hidden = true;
    otherSection.hidden = true;
    return;
  }

  rack.replaceChildren(...hosts.map(hostUnit));

  const externals = view.external || [];
  externalSection.hidden = externals.length === 0;
  external.replaceChildren(...externals.map(externalUnit));

  renderOtherMonitors(view.otherMonitors || []);
}

function hostUnit(host) {
  const unit = element('article', { class: 'rack-unit' });
  unit.dataset.status = host.status;

  const services = element('div', { class: 'unit-services' });
  for (const service of host.services || []) {
    services.append(serviceChip(service));
  }

  unit.append(
    statusLight(host.status),
    element('div', { class: 'unit-name' },
      element('strong', { text: host.id }),
      element('span', { class: 'unit-meta', text: `${host.role} · ${host.exposure}` }),
    ),
    services,
    element('span', { class: 'unit-state', text: statusLabel(host.status) }),
  );
  return unit;
}

function serviceChip(service) {
  const chip = element('span', { class: 'service-chip' });
  chip.append(
    statusLight(service.status),
    element('span', { text: service.name }),
  );
  chip.title = [
    service.monitor,
    statusLabel(service.status),
    formatResponse(service.responseTimeMs),
    formatUptime(service.uptime1d),
  ].filter(Boolean).join(' · ');
  return chip;
}

function externalUnit(host) {
  return element('div', { class: 'external-unit' },
    element('strong', { text: host.id }),
    element('span', { class: 'unit-meta', text: host.services?.length ? host.services.join(', ') : host.role }),
  );
}

function renderOtherMonitors(monitors) {
  otherSection.hidden = monitors.length === 0;
  if (monitors.length === 0) {
    otherChecks.replaceChildren();
    return;
  }

  const groups = new Map();
  for (const monitor of monitors) {
    const prefix = monitor.name.includes('/') ? monitor.name.split('/')[0] : 'other';
    if (!groups.has(prefix)) {
      groups.set(prefix, []);
    }
    groups.get(prefix).push(monitor);
  }

  const blocks = [];
  for (const [prefix, entries] of [...groups.entries()].sort(([a], [b]) => a.localeCompare(b))) {
    const block = element('div', { class: 'check-group' }, element('h3', { text: prefix }));
    for (const monitor of entries) {
      const status = monitor.status || 'unknown';
      const row = element('div', { class: 'check-row' });
      row.dataset.status = status;
      row.append(
        statusLight(status),
        element('span', { class: 'check-name', text: monitor.name }),
        element('span', { class: 'check-detail', text: [statusLabel(status), formatResponse(monitor.responseTimeMs), formatUptime(monitor.uptime1d)].filter(Boolean).join(' · ') }),
      );
      block.append(row);
    }
    blocks.push(block);
  }
  otherChecks.replaceChildren(...blocks);
}

function statusLight(status) {
  const light = element('span', { class: 'led' });
  light.dataset.status = status || 'unknown';
  light.setAttribute('role', 'img');
  light.setAttribute('aria-label', statusLabel(status));
  return light;
}

function statusLabel(status) {
  switch (status) {
    case 'up':
      return 'up';
    case 'down':
      return 'down';
    case 'pending':
      return 'pending';
    case 'maintenance':
      return 'maintenance';
    default:
      return 'unknown';
  }
}

function formatResponse(value) {
  return typeof value === 'number' ? `${Math.round(value)} ms` : '';
}

function formatUptime(value) {
  return typeof value === 'number' ? `${(value * 100).toFixed(1)}% 1d` : '';
}

function formatDate(value) {
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? String(value) : date.toLocaleString();
}

function element(tag, props = {}, ...children) {
  const node = document.createElement(tag);
  for (const [key, value] of Object.entries(props)) {
    if (key === 'class') {
      node.className = value;
    } else if (key === 'text') {
      node.textContent = value;
    } else if (value !== undefined && value !== null && value !== false) {
      node.setAttribute(key, String(value));
    }
  }
  for (const child of children) {
    node.append(child instanceof Node ? child : document.createTextNode(String(child)));
  }
  return node;
}
