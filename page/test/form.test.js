import assert from 'node:assert/strict';
import test from 'node:test';
import { changed, chosen, cleaned, facts, networkNames, sourceError, state, why, withNet } from '../src/form.js';

test('only complete rows are saved', () => {
  const f = cleaned({ source: ' /a ', nets: [{ from: 'br0', to: '' }], paths: [{ from: ' /x ', to: '/y' }] });
  assert.deepEqual(f, { source: '/a', nets: [], paths: [{ from: '/x', to: '/y' }], drop_shares: false });
});

test('the source must be a full path', () => {
  assert.equal(sourceError('/mnt/a'), '');
  assert.match(sourceError(''), /ex\./);
  assert.match(sourceError('mnt/a'), /Start with/);
});

test('a change after the look switches the import off', () => {
  const shown = JSON.stringify(cleaned({ source: '/a' }));
  assert.equal(changed({ source: '/a ' }, shown), false);
  assert.equal(changed({ source: '/a', drop_shares: true }, shown), true);
});

test('states and who can be imported', () => {
  const ready = { uuid: '1', digest: 'x', findings: [] };
  const look = { uuid: '2', digest: 'y', findings: [{ level: 'check' }] };
  const no = { uuid: '3', findings: [{ level: 'refused' }] };
  const here = { uuid: '4', exists: true, findings: [] };
  assert.deepEqual([ready, look, no, here].map((m) => state(m).label), ['ready', 'check by hand', 'cannot be imported', 'already here']);
  assert.deepEqual(chosen([ready, look, no, here], { 1: true, 3: true, 4: true }), [ready]);
});

test('the button says why it is off', () => {
  assert.match(why(false, null, false, 0), /look at the source/);
  assert.match(why(false, { blocked: '' }, true, 1), /look again/);
  assert.match(why(false, { blocked: 'VMs are off' }, false, 1), /VMs are off/);
  assert.match(why(false, { blocked: '' }, false, 0), /tick/);
  assert.match(why(false, { blocked: '' }, false, 1), /None is started/);
});

test('every row of the table explains itself', () => {
  const rows = facts({ memory_mib: 1, summary: { machine: 'b', old_machine: 'a', disks: [] } });
  assert.equal(rows[0][1], 'a -> b');
  for (const r of rows) assert.ok(r[2].length > 30, r[0]);
  assert.deepEqual(facts({ summary: {} }), []);
});

test('networks of the source keep their row after they are changed', () => {
  const plan = { machines: [{ summary: { network_sources: ['br1'] } }] };
  assert.deepEqual(networkNames(plan, [{ from: 'br0', to: 'br1' }]), ['br0']);
  assert.deepEqual(withNet([{ from: 'br0', to: 'br1' }], 'br0', 'br0'), []);
  assert.deepEqual(withNet([], 'vhost0', 'br0'), [{ from: 'vhost0', to: 'br0' }]);
});
