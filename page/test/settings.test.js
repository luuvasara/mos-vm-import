import assert from 'node:assert/strict';
import test from 'node:test';

globalThis.__NAME__ = 'vm-import';
globalThis.localStorage = { getItem: () => 'token' };
const { getSettings } = await import('../src/api.js');
const answers = (status, body) => { globalThis.fetch = async () => new Response(JSON.stringify(body), { status }); };

test('no settings file is not an error: the page shows the defaults', async () => {
  answers(404, { error: 'Settings not found for plugin: vm-import' });
  assert.deepEqual(await getSettings(), {});
});

test('a settings file that cannot be read stays an error', async () => {
  answers(500, { error: 'Error reading settings: Unexpected token' });
  await assert.rejects(getSettings(), /Error reading settings/);
});
