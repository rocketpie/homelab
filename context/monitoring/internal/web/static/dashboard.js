const rack = document.querySelector('#rack');
const summary = document.querySelector('#summary');
const inventoryMeta = document.querySelector('#inventory-meta');
const message = document.querySelector('#message');
const otherSection = document.querySelector('#other-section');
const otherChecks = document.querySelector('#other-checks');
const commit = document.querySelector('#commit');

let loading = false;

start();

async function start() {
  try {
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
    otherSection.hidden = true;
    return;
  }

  rack.replaceChildren(...rackUnits(hosts));

  renderOtherMonitors(view.otherMonitors || []);
}

const SECTION_LABELS = {
  unmanaged: 'Unmanaged',
  managed: 'Managed',
  proxmox: 'Proxmox',
};

function rackUnits(hosts) {
  const groups = new Map();
  for (const host of hosts) {
    if (!groups.has(host.section)) {
      groups.set(host.section, []);
    }
    groups.get(host.section).push(host);
  }

  const nodes = [];
  const ordered = ['gateway', 'unmanaged', 'managed', 'proxmox'];
  for (const section of ordered) {
    const entries = groups.get(section) || [];
    if (entries.length === 0) {
      continue;
    }
    if (section !== 'gateway' && nodes.length > 0) {
      nodes.push(rackDivider(SECTION_LABELS[section]));
    }
    nodes.push(...entries.map(hostUnit));
  }

  return nodes;
}

function rackDivider(label) {
  return element('div', { class: 'rack-divider', role: 'separator', 'aria-label': label },
    element('span', { class: 'rack-divider-label', text: label }),
  );
}

const FACE_PROFILES = {
  gateway: '1u',
  dns: '1u',
  admin: '1u',
  unmanaged: '1u',
  backup: '2u',
  docker: '2u',
  proxmox: '2u',
  server: '2u',
};

function hostUnit(host) {
  const role = Object.hasOwn(FACE_PROFILES, host.role) ? host.role : 'server';
  const unit = element('article', { class: `rack-unit role-${role}` });
  unit.dataset.status = host.status;
  unit.dataset.height = FACE_PROFILES[role];

  const services = element('div', { class: 'unit-services' });
  for (const service of host.services || []) {
    services.append(serviceChip(service));
  }

  const infoId = `unit-info-${String(host.id).replace(/[^a-zA-Z0-9_-]/g, '-')}`;
  const front = element('button', {
    type: 'button',
    class: 'unit-front',
    'aria-expanded': 'false',
    'aria-controls': infoId,
    'aria-label': `Show details for ${host.id}`,
    title: 'Show details',
  },
    element('span', { class: 'rack-ear left' }),
    element('div', { class: `face-panel face-${role}` }, ...faceParts(role, host)),
    element('span', { class: 'rack-ear right' }),
  );

  const info = element('div', { class: 'unit-info', id: infoId, hidden: true },
    statusLight(host.status),
    element('div', { class: 'unit-name' },
      element('strong', { text: host.id }),
      element('span', { class: 'unit-meta', text: `${host.role} · ${host.exposure}` }),
    ),
    services,
    element('span', { class: 'unit-state', text: statusLabel(host.status) }),
  );

  front.addEventListener('click', () => {
    const expanded = front.getAttribute('aria-expanded') === 'true';
    const next = !expanded;
    front.setAttribute('aria-expanded', String(next));
    front.setAttribute('aria-label', `${next ? 'Hide' : 'Show'} details for ${host.id}`);
    front.title = `${next ? 'Hide' : 'Show'} details`;
    info.hidden = !next;
    unit.dataset.expanded = String(next);
  });

  unit.append(front, info);
  return unit;
}

function faceParts(role, host) {
  switch (role) {
    case 'gateway':
      return [
        faceScreen('GATEWAY', host.id),
        facePorts(5),
        faceServiceLights(host),
        faceControls(host),
      ];
    case 'dns':
      return [
        faceBrand('DNS', 'dns'),
        facePorts(4),
        faceServiceLights(host),
        faceGrill('wide'),
        faceControls(host),
      ];
    case 'admin':
      return [
        faceAnsibleLogo(),
        faceGrill('wide'),
        faceServiceLights(host),
        faceControls(host),
      ];
    case 'backup':
      return [
        faceBays(12, 'shelf'),
        faceServiceLights(host),
        faceControls(host),
      ];
    case 'docker':
      return [
        faceDockerLogo(),
        faceBays(8),
        faceGrill('tall'),
        faceServiceLights(host),
        faceControls(host),
      ];
    case 'proxmox':
      return [
        faceBrand('PROXMOX', 'proxmox'),
        faceBays(8),
        faceGrill('tall'),
        faceServiceLights(host),
        faceControls(host),
      ];
    case 'unmanaged':
      return [
        faceServiceLights(host),
        faceControls(host),
      ];
    default:
      return [
        faceBrand('SERVER', 'server'),
        faceBays(8),
        faceGrill('tall'),
        faceServiceLights(host),
        faceControls(host),
      ];
  }
}

function faceScreen(label, value) {
  return element('div', { class: 'face-screen' },
    element('span', { class: 'screen-label', text: label }),
    element('span', { class: 'screen-value', text: value }),
  );
}

function faceBrand(label, variant) {
  return element('div', { class: `face-brand brand-${variant}` },
    element('span', { class: 'brand-text', text: label }),
  );
}

function faceDockerLogo() {
  const icon = svg('svg', { viewBox: '0 0 64 42', class: 'brand-icon' },
    svg('path', { d: 'M3 23h56c1.5 0 2.7-1 2.7-2.4 0-1.4-1.2-2.4-2.7-2.4H40v-5h10v5h11v7c0 7.2-5.8 13-13 13H25C13.8 38.2 5.8 32.4 3 23z', fill: 'currentColor' }),
    svg('rect', { x: 20, y: 4, width: 8, height: 6, rx: 1, fill: 'currentColor' }),
    svg('rect', { x: 30, y: 4, width: 8, height: 6, rx: 1, fill: 'currentColor' }),
    svg('rect', { x: 40, y: 4, width: 8, height: 6, rx: 1, fill: 'currentColor' }),
    svg('rect', { x: 30, y: 12, width: 8, height: 6, rx: 1, fill: 'currentColor' }),
    svg('rect', { x: 20, y: 12, width: 8, height: 6, rx: 1, fill: 'currentColor' }),
    svg('circle', { cx: 50, cy: 13, r: 2.5, fill: 'currentColor' }),
  );
  return element('div', { class: 'face-brand brand-docker' },
    icon,
    element('span', { class: 'brand-text', text: 'docker' }),
  );
}

function faceAnsibleLogo() {
  const icon = svg('svg', { viewBox: '0 0 32 32', class: 'brand-icon' },
    svg('circle', { cx: 16, cy: 16, r: 15, fill: '#d32f2f' }),
    svg('path', { d: 'M17.2 6.5 9.5 24.5h3.1l1.7-4.4h5.4l1.7 4.4h3.1L17.2 6.5zm0 5.9 2.2 5.5h-4.4l2.2-5.5z', fill: '#fff' }),
  );
  return element('div', { class: 'face-brand brand-ansible' },
    icon,
    element('span', { class: 'brand-text', text: 'ansible' }),
  );
}

function faceGrill(size) {
  return element('div', { class: `face-grill grill-${size}` });
}

function faceBays(count, variant) {
  const bays = element('div', { class: `face-bays${variant ? ` bays-${variant}` : ''}` });
  for (let index = 0; index < count; index += 1) {
    bays.append(element('span', { class: 'drive-bay' }));
  }
  return bays;
}

function facePorts(count) {
  const ports = element('div', { class: 'face-ports' });
  for (let index = 0; index < count; index += 1) {
    ports.append(element('span', { class: 'port-jack' }));
  }
  return ports;
}

function faceServiceLights(host) {
  const services = host.services || [];
  if (services.length === 0) {
    return document.createDocumentFragment();
  }
  const lights = element('div', { class: 'face-service-lights', 'aria-hidden': 'true' });
  for (const service of services) {
    const status = service.status || 'unknown';
    lights.append(element('span', {
      class: 'face-service-light',
      'data-status': status,
      title: `${service.name}: ${statusLabel(status)}`,
    }));
  }
  return lights;
}

function faceControls(host) {
  const powered = host.status === 'up';
  const fault = host.status === 'down'
    || (host.services || []).some((service) => service.status === 'down');
  return element('div', { class: 'face-controls' },
    element('span', { class: `face-dot green${powered ? ' lit' : ''}` }),
    element('span', { class: `face-dot amber${fault ? ' lit' : ''}` }),
    element('span', { class: 'face-button' }),
  );
}

function svg(tag, attrs = {}, ...children) {
  const node = document.createElementNS('http://www.w3.org/2000/svg', tag);
  for (const [key, value] of Object.entries(attrs)) {
    node.setAttribute(key, String(value));
  }
  for (const child of children) {
    node.append(child);
  }
  return node;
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
