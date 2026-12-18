const form = document.querySelector('#login-form');
const status = document.querySelector('#status');
const pending = document.querySelector('#pending');
const pendingStatus = document.querySelector('#pending-status');
const loginId = document.querySelector('#login-id');

form.addEventListener('submit', async (event) => {
  event.preventDefault();
  status.textContent = 'Sending…';

  try {
    const response = await fetch('/api/auth/request', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ email: form.email.value }),
    });
    const body = await response.json().catch(() => ({}));

    if (!response.ok) {
      status.textContent = body.error || 'The request failed. Try again.';
      return;
    }

    loginId.textContent = body.loginId || '';
    form.hidden = true;
    pending.hidden = false;
    watch();
  } catch {
    status.textContent = 'Could not reach the server. Try again.';
  }
});

async function watch() {
  for (let attempt = 0; attempt < 150; attempt += 1) {
    await new Promise((resolve) => setTimeout(resolve, 2000));

    try {
      const response = await fetch('/api/auth/status');
      const body = await response.json();

      if (body.status === 'authorized') {
        window.location.assign('/');
        return;
      }
      if (body.status === 'expired' || body.status === 'revoked') {
        pendingStatus.textContent = 'That sign-in attempt is no longer valid. Start over.';
        return;
      }
    } catch {
      // Transient network failure; keep waiting.
    }
  }

  pendingStatus.textContent = 'Still waiting. You can start over if the message did not arrive.';
}
