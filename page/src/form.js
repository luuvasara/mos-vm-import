// The page's own logic, without Vue, so that it can be tested by itself.

export const defaults = { source: '', nets: [], paths: [], drop_shares: false };

// What is saved: only complete rows, without stray spaces.
export function cleaned(form) {
  const rows = (list) =>
    (list || []).map((r) => ({ from: (r.from || '').trim(), to: (r.to || '').trim() })).filter((r) => r.from && r.to);
  return { source: (form.source || '').trim(), nets: rows(form.nets), paths: rows(form.paths), drop_shares: !!form.drop_shares };
}

export function sourceError(source) {
  const s = (source || '').trim();
  if (!s) return 'Give the folder or libvirt.img, ex. /mnt/POOL/appdata/unraid/libvirt.img';
  if (!s.startsWith('/')) return 'Start with /, ex. /mnt/POOL/appdata/unraid/libvirt.img';
  return '';
}

// Has the form changed since the look that is shown?
export const changed = (form, shown) => JSON.stringify(cleaned(form)) !== shown;

export function state(m) {
  if (m.exists) return { label: 'already here', color: undefined, help: 'This server has a machine with this name or uuid. It is never changed or replaced.' };
  if (!m.digest) return { label: 'cannot be imported', color: 'error', help: 'Something is in the way. It is listed under "Stops the import", with what to do.' };
  if (m.findings.some((f) => f.level === 'check')) return { label: 'check by hand', color: 'warning', help: 'It can be imported. Read the points under "Look at by hand" before you start it.' };
  return { label: 'ready', color: 'success', help: 'It can be imported. The changes are listed below.' };
}

export const groups = [
  { level: 'refused', title: 'Stops the import' },
  { level: 'check', title: 'Look at by hand' },
  { level: 'changed', title: 'Changed' },
];

// The rows of one machine's table.
export function facts(m) {
  const s = m.summary || {};
  if (!s.machine && !(s.disks || []).length) return []; // the file was not read
  const list = (a) => ((a || []).length ? a.join(', ') : 'none');
  return [
    ['Machine type', s.old_machine && s.old_machine !== s.machine ? `${s.old_machine} -> ${s.machine}` : s.machine, 'The hardware the guest sees, ex. pc-q35-9.2. A newer one may make Windows ask to be activated again.'],
    ['Firmware', s.firmware, 'BIOS or UEFI (the guest was installed for one of them and keeps it). The TPM build is for secure boot, ex. Windows 11.'],
    ['TPM', s.tpm ? 'yes, its state is copied' : 'no', 'A Trusted Platform Module holds keys, ex. for BitLocker. Without its old state Windows asks for the recovery key.'],
    ['Memory and processors', `${m.memory_mib} MiB, ${s.cpus || 1} virtual CPUs`, 'As on Unraid, ex. 8192 MiB and 4. Change it in MOS after the import if this server has less.'],
    ['Disks', list(s.disks), 'Files and devices the machine uses, ex. /mnt/nvme/domains/win/vdisk1.img. They are used where they are: not copied, not changed by the import.'],
    ['Network', list(s.networks), 'ex. "bridge br0": the machine is on your network through MOS\'s bridge br0.'],
    ['Passthrough', list(s.passthrough), 'Cards and USB devices handed to the machine, ex. a graphics card. Addresses can differ on new hardware.'],
    ['Shared folders', list(s.shares), 'Folders of the server shown inside the guest without a network. MOS has no virtiofsd, so virtiofs shares do not work.'],
    ['Started by itself on Unraid', m.autostart ? 'yes, not switched on here' : 'no', 'Autostart is never switched on by the import. Turn it on in MOS after one good start.'],
  ];
}

// Which machines the button imports: chosen ones that can be.
export const chosen = (machines, picked) => machines.filter((m) => m.digest && picked[m.uuid]);

export function why(busy, plan, stale, count) {
  if (busy) return 'Working.';
  if (!plan) return 'Import is off: look at the source first. Looking changes nothing.';
  if (stale) return 'Import is off: the fields changed, look again.';
  if (plan.blocked) return `Import is off: ${plan.blocked}`;
  if (!count) return 'Import is off: tick at least one machine that can be imported.';
  return 'Import makes the ticked machines. None is started and none gets autostart.';
}

// The network names of the source, each with what it becomes.
export function networkNames(plan, nets) {
  const names = new Set((nets || []).map((r) => r.from));
  for (const m of (plan && plan.machines) || []) {
    for (const n of (m.summary && m.summary.network_sources) || []) {
      if (!(nets || []).some((r) => r.to === n)) names.add(n);
    }
  }
  return [...names].sort();
}

export function withNet(nets, from, to) {
  const rest = (nets || []).filter((r) => r.from !== from);
  return to && to !== from ? [...rest, { from, to }] : rest;
}
