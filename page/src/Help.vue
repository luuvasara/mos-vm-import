<!-- An info button with its explanation. With a mouse it opens on hover; on a
     touch screen a tap opens it and it stays until something else is touched.
     (A tooltip that follows hover closes again as soon as the finger lifts.) -->
<template>
  <v-btn icon variant="text" size="x-small" :aria-label="text" @click="open = true" @blur="open = false">
    <v-icon icon="mdi-information-outline" size="18" />
    <v-tooltip v-model="open" activator="parent" :open-on-hover="hovers" :open-on-focus="false" :open-on-click="false"
      :text="text" location="top" max-width="300" />
  </v-btn>
</template>

<script setup>
import { ref } from 'vue';

defineProps({ text: { type: String, required: true } });
const open = ref(false);
const hovers = window.matchMedia('(hover: hover)').matches;
</script>
