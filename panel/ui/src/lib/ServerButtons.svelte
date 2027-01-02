<script lang="ts">
	import { app, answers } from '#lib/app.svelte.ts';
	import { backUp, restart } from '#lib/questions.ts';
	import type { Server } from '#lib/types.ts';

	let { server }: { server: Server } = $props();
	let busy = $state(false);
	const off = $derived(!answers(server) || server.operation !== null);

	async function back() {
		busy = true;
		await backUp(server);
		busy = false;
	}
</script>

{#if app.admin}
	<div class="buttons">
		<button class="button" disabled={off || !!server.broken} onclick={() => restart(server)}>Restart</button>
		<button class="button" disabled={off || busy || !!server.broken} onclick={back}>{busy ? 'Backing up…' : 'Back up'}</button>
		<a class="button" href="/servers/{server.id}/game">Game</a>
		<a class="button" href="/servers/{server.id}/settings">Settings</a>
		{#if server.update || off}
			<button class="button outline first" disabled={off} onclick={() => (app.updating = server.id)}>Update<span>&nbsp;to {server.update?.id}</span></button>
		{/if}
	</div>
{/if}

<style>
	.buttons {
		display: flex;
		gap: 10px;
	}
	span {
		display: none;
	}
	@media (max-width: 999px) {
		.buttons {
			flex-wrap: wrap;
			gap: 12px 10px;
		}
		.button {
			flex: 1 1 40%; /* two in a row */
		}
		.button.first {
			order: -1;
			flex-basis: 100%;
		}
		.button:not(:disabled) span {
			display: inline;
		}
	}
</style>
