<script lang="ts">
	import Badge from '#lib/Badge.svelte';
	import type { Server } from '#lib/types.ts';

	let { server }: { server: Server } = $props();
	const names = {
		live: ['live', 'Live'],
		down: ['error', 'Down'],
		updating: ['warning', 'Updating'],
		restarting: ['warning', 'Restarting'],
		starting: ['warning', 'Starting'],
		offline: ['error', 'Not answering'],
		too_new: ['neutral', 'Agent too new']
	} as const;
	const state = $derived(names[server.state]);
</script>

<Badge tone={state[0]}>{state[1]}</Badge>
