import { MediaQuery } from 'svelte/reactivity';

/** Lists have fewer columns on a phone, and row actions are in a sheet. */
export const phone = new MediaQuery('max-width: 999px');
