<script lang="ts">
	import { app } from '#lib/app.svelte.ts';
	import Modal from '#lib/Modal.svelte';
	import type { Server } from '#lib/types.ts';

	let { server, close }: { server: Server; close: () => void } = $props();
	// svelte-ignore state_referenced_locally
	const lines: Promise<{ time: string; level: string; text: string }[]> = app.post(`/api/servers/${server.name}/log`).then((r) => r.lines ?? []);
</script>

<Modal title="Server log" kind="wide" {close}>
	<p class="small">The last 200 lines of {server.label}. Secrets are taken out.</p>
	{#await lines}
		<p role="status">Loading…</p>
	{:then list}
		<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
		<pre tabindex="0">{list.map((l) => `${l.time}  ${l.level}  ${l.text}`).join('\n') || 'It is empty.'}</pre>
	{:catch e}
		<p class="help error" role="alert">{e.message}</p>
	{/await}
	<button class="button push" onclick={close}>Close</button>
</Modal>

<style>
	pre {
		margin: 0;
		max-height: 55vh;
		overflow: auto;
		padding: 12px 14px;
		border-radius: 10px;
		background: var(--aw-board);
		font: var(--aw-text-small);
	}
</style>
