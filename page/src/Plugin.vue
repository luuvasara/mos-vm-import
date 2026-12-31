<template>
  <v-container class="pa-0">
    <v-card class="mb-4">
      <v-card-title class="text-wrap">Virtual machines from Unraid</v-card-title>
      <v-card-text>
        <p class="mb-3">
          Turns the definitions of your Unraid virtual machines (VMs) into MOS's form. Looking changes nothing. Import
          adds new machines only: it never replaces one, never starts one and never copies or changes a disk image.
        </p>
        <div class="d-flex align-start ga-1">
          <v-text-field
            v-model="form.source"
            label="libvirt.img or folder copied from Unraid"
            placeholder="/mnt/POOL/appdata/unraid/libvirt.img"
            :error-messages="form.source && sourceError(form.source) ? [sourceError(form.source)] : []"
            density="comfortable"
          />
          <Help text="A copy of libvirt.img (on Unraid usually /mnt/user/system/libvirt/libvirt.img, copy it while the VM service is off), or a copy of the folder inside it (/etc/libvirt), ex. /mnt/POOL/appdata/unraid/libvirt. It is only read." />
        </div>
        <div class="d-flex align-center ga-1">
          <v-switch v-model="form.drop_shares" label="Leave out shared folders that MOS cannot serve" color="primary" hide-details density="comfortable" />
          <Help text="Default off. MOS has no virtiofsd, the program behind a VM's virtiofs shared folder, so such a machine cannot be imported as it is. On: it is imported without that folder; inside the guest, mount it over SMB or NFS instead." />
        </div>

        <div v-if="names.length" class="mt-4">
          <div class="d-flex align-center ga-1">
            <strong>Networks</strong>
            <Help text="Each network name of your definitions, ex. br0 or vhost0, and the MOS bridge it becomes. MOS has br0 only when its network card is set to bridged. After a change, look again." />
          </div>
          <v-select
            v-for="n in names"
            :key="n"
            :model-value="(form.nets.find((r) => r.from === n) || {}).to || n"
            :items="[...new Set([n, ...(plan ? plan.bridges : [])])]"
            :label="`${n} becomes`"
            density="compact"
            hide-details
            class="mt-2"
            @update:model-value="(to) => (form.nets = withNet(form.nets, n, to))"
          />
        </div>

        <div class="mt-4">
          <div class="d-flex align-center ga-1">
            <strong>Changed folders</strong>
            <Help text="Only if files lie elsewhere now than on Unraid, ex. old /mnt/user/domains, new /mnt/nvme/domains. It changes the paths in the new definition, not the files." />
          </div>
          <div v-for="(row, i) in form.paths" :key="i" class="d-flex flex-wrap align-center ga-2 mt-2">
            <v-text-field v-model="row.from" label="Old path" placeholder="/mnt/user/domains" density="compact" hide-details style="min-width: 220px" />
            <v-text-field v-model="row.to" label="Path on this server" placeholder="/mnt/nvme/domains" density="compact" hide-details style="min-width: 220px" />
            <v-btn icon="mdi-close" variant="text" size="small" aria-label="Remove this row" @click="form.paths.splice(i, 1)" />
          </div>
          <v-btn variant="text" size="small" class="mt-1" prepend-icon="mdi-plus" @click="form.paths.push({ from: '', to: '' })">Add a folder</v-btn>
        </div>
      </v-card-text>
      <v-card-actions class="flex-wrap">
        <v-btn :loading="busy" :disabled="!!sourceError(form.source)" @click="look">Look (changes nothing)</v-btn>
        <v-btn color="primary" :loading="busy" :disabled="busy || !plan || stale || !!plan.blocked || !toImport.length" @click="apply">
          Import {{ toImport.length || '' }}
        </v-btn>
      </v-card-actions>
      <v-card-text class="text-caption pt-0 text-break">{{ why(busy, plan, stale, toImport.length) }}</v-card-text>
    </v-card>

    <v-alert v-if="error" type="error" variant="tonal" class="mb-4 text-break">{{ error }}</v-alert>
    <v-alert v-if="results.length" :type="results.some((r) => r.error) ? 'warning' : 'success'" variant="tonal" class="mb-4 text-break">
      <div v-for="r in results" :key="r.uuid">
        {{ r.name }}: {{ r.error || 'imported, not started' }}
      </div>
      <div v-if="results.some((r) => !r.error)" class="mt-2">Open Virtual Machines in MOS to check and start them.</div>
    </v-alert>
    <v-alert v-for="n in plan ? plan.notes : []" :key="n" type="warning" variant="tonal" class="mb-4 text-break">{{ n }}</v-alert>

    <v-card v-for="m in plan ? plan.machines : []" :key="m.file" class="mb-3" variant="outlined">
      <v-card-text class="text-break">
        <div class="d-flex flex-wrap align-center ga-2">
          <v-checkbox-btn v-model="picked[m.uuid]" :disabled="!m.digest || stale" :aria-label="`Import ${m.name}`" class="flex-grow-0" />
          <strong>{{ m.name }}</strong>
          <v-chip size="small" :color="state(m).color">{{ state(m).label }}</v-chip>
          <Help :text="state(m).help" />
          <span v-if="m.old_name" class="text-caption">on Unraid: {{ m.old_name }}</span>
        </div>
        <v-table v-if="facts(m).length" density="compact" class="my-2">
          <tbody>
            <tr v-for="[label, value, help] in facts(m)" :key="label">
              <th class="text-left py-1" style="width: 40%">{{ label }} <Help :text="help" /></th>
              <td class="py-1" style="overflow-wrap: anywhere">{{ value }}</td>
            </tr>
          </tbody>
        </v-table>
        <template v-for="g in groups" :key="g.level">
          <div v-if="m.findings.some((f) => f.level === g.level)" class="mt-3">
            <strong>{{ g.title }}</strong>
            <ul class="pl-5">
              <li v-for="(f, i) in m.findings.filter((x) => x.level === g.level)" :key="i" class="mb-1">
                {{ f.what }}
                <div class="text-medium-emphasis text-caption">{{ f.why }}</div>
              </li>
            </ul>
          </div>
        </template>
      </v-card-text>
    </v-card>

    <p v-if="plan && !plan.machines.length" class="text-caption">No definition was found.</p>
  </v-container>
</template>

<script setup>
import { computed, onMounted, reactive, ref } from 'vue';
import { getSettings, run, saveSettings } from './api.js';
import { changed, chosen, cleaned, defaults, facts, groups, networkNames, sourceError, state, why, withNet } from './form.js';
import Help from './Help.vue';

const form = reactive(structuredClone(defaults));
const plan = ref(null);
const shown = ref('');
const picked = reactive({});
const results = ref([]);
const error = ref('');
const busy = ref(false);

const stale = computed(() => !!plan.value && changed(form, shown.value));
const toImport = computed(() => chosen(plan.value ? plan.value.machines : [], picked));
const names = computed(() => networkNames(plan.value, form.nets));

async function guard(work) {
  busy.value = true;
  error.value = '';
  try {
    await work();
  } catch (e) {
    error.value = e.message;
  } finally {
    busy.value = false;
  }
}

async function show() {
  plan.value = null;
  const settings = cleaned(form);
  await saveSettings(settings);
  const out = await run('plan');
  for (const k of Object.keys(picked)) delete picked[k];
  shown.value = JSON.stringify(settings);
  plan.value = out;
}

const look = () =>
  guard(async () => {
    results.value = [];
    await show();
  });

const apply = () =>
  guard(async () => {
    results.value = [];
    const out = await run('import', ...toImport.value.map((m) => `${m.uuid}:${m.digest}`));
    results.value = out.imported;
    await show();
  });

onMounted(() =>
  guard(async () => {
    Object.assign(form, defaults, await getSettings());
    form.nets = form.nets || [];
    form.paths = form.paths || [];
  }),
);
</script>

<style scoped>
/* Text in a tinted box or chip: the tint, border and icon carry the colour, the words are read like any other. */
:deep(.v-alert--variant-tonal .v-alert__content), :deep(.v-chip--variant-tonal .v-chip__content) { color: rgb(var(--v-theme-on-surface)); }
</style>
