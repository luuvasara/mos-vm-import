// The calls the page makes. All of them are MOS's own API with the signed-in admin's token.
async function call(path, body) {
  const res = await fetch(`/api/v1/mos/plugins${path}`, {
    method: body === undefined ? 'GET' : 'POST',
    headers: { Authorization: `Bearer ${localStorage.getItem('authToken')}`, 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const data = await res.json();
  if (!res.ok) throw new Error(data.error || res.statusText);
  return data;
}

// Runs the plugin's program and returns its JSON answer.
export async function run(...args) {
  const answer = await call('/query', { command: 'mos-vm-import', args, timeout: 60, parse_json: true });
  if (answer.timed_out) throw new Error('No answer within 60 seconds, the longest MOS waits. Look again to see what is here.');
  const out = answer.output;
  if (out && typeof out === 'object') {
    if (out.error) throw new Error(out.error);
    return out;
  }
  throw new Error(String(out || 'The program gave no answer.').slice(0, 500));
}

// A plugin whose settings were never saved has no file: the page then shows the defaults.
export const getSettings = () => call('/settings/vm-import').catch((e) => {
  if (/^Settings not found/.test(e.message)) return {};
  throw e;
});
export const saveSettings = (settings) => call('/settings/vm-import', settings);
