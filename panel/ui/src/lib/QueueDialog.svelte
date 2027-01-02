<script lang="ts">
	import { app } from '#lib/app.svelte.ts';
	import Modal from '#lib/Modal.svelte';
	import { phone } from '#lib/phone.ts';
	import type { Pair, Queue, Server } from '#lib/types.ts';

	/** One queue: who starts a match in it, and its maps. */
	let { server: s, queue: q, close }: { server: Server; queue: Queue; close: () => void } = $props();
	const id = $props.id();
	const title = $derived(q.name || 'Queue without a name');
	const full = $derived(Math.max(0, ...(q.modes ?? []).map((m) => (m.team_sizes ?? []).reduce((n, t) => n + t, 0))));

	let pairs = $state.raw<Pair[] | null>(null);
	let players = $state<number | null>(null);
	let fill = $state<boolean | null>(null);
	let only = $state('');
	let busy = $state(false);
	let error = $state('');

	const card = $derived(q.card);
	const server = $derived(s.id);
	$effect(() => {
		void app.changes;
		const asked = card;
		app.get(`/api/servers/${server}/queues/${asked}`).then(
			(r) => asked === card && (pairs = r.pairs ?? []),
			(e) => (error = e.message)
		);
	});
	const modes = $derived([...new Map((pairs ?? []).map((p) => [p.mode, p.mode_name])).entries()]);
	const maps = $derived([...new Map((pairs ?? []).filter((p) => !p.why).map((p) => [p.map, p.map_name])).entries()]);

	async function send(action: string, body: Record<string, unknown>) {
		busy = true;
		error = '';
		try {
			if (!(await app.act(s, action, { card: q.card, ...body }, `${title} was being changed. It may have worked`, 'Open the queue again before you try again.'))) close();
			return true;
		} catch (e) {
			error = (e as Error).message;
			return false;
		} finally {
			busy = false;
		}
	}
	async function save() {
		if (await send('players-to-start', { players: players ?? q.players_to_start, on: fill ?? q.fill_running })) players = fill = null;
	}
</script>

<Modal {title} kind={phone.current ? 'sheet' : 'wide'} {close}>
	<form
		onsubmit={(e) => {
			e.preventDefault();
			save();
		}}
	>
		<div class="number">
			<label class="label" for="{id}-players">Players who start a match</label>
			<input id="{id}-players" class="field" type="number" min="0" max="64" required bind:value={() => players ?? q.players_to_start, (v) => (players = v)} aria-describedby="{id}-help" />
		</div>
		<button class="button" disabled={busy || (players === null && fill === null)}>Save</button>
		<p class="help" id="{id}-help">All players together, not per team{full ? `. Full teams are ${full}` : ''}. 0 means this queue follows the server's number.</p>
		<label class="check">
			<input type="checkbox" disabled={q.competitive && !q.fill_running} bind:checked={() => fill ?? q.fill_running, (v) => (fill = v)} />
			<span>Players who search join its running matches{q.competitive ? '. Not in a competitive queue' : ''}</span>
		</label>
	</form>
	{#if error}<p class="help error" role="alert">{error}</p>{/if}
	{#if !pairs}
		<p>{error ? '' : 'Loading the maps…'}</p>
	{:else}
		{#each modes as [mode, label] (mode)}
			<div>
				<span class="label" id="{id}-{mode}">{label}</span>
				<div class="chips" role="group" aria-labelledby="{id}-{mode}">
					{#each pairs.filter((p) => p.mode === mode) as p (p.map)}
						<button class="chip" aria-pressed={p.on} disabled={busy || (!!p.why && !p.on)} title={p.why || undefined} onclick={() => send('queue-maps', { map: p.map, mode: p.mode, on: !p.on })}>{p.map_name}{#if p.why}<span class="sr">: {p.why}</span>{/if}</button>
					{/each}
				</div>
			</div>
		{/each}
		<p class="help">Choose a map to switch it on or off. It counts from the next match. A grey one cannot be played on this server.</p>
		<div class="only">
			<div>
				<label class="label" for="{id}-only">Play one map only</label>
				<select id="{id}-only" class="field" bind:value={only}><option value="">Choose a map</option>{#each maps as [map, label] (map)}<option value={map}>{label}</option>{/each}</select>
			</div>
			<button class="button" disabled={busy || !only} onclick={async () => (await send('queue-only', { map: only })) && (only = '')}>Play only this</button>
		</div>
	{/if}
	<div class="row"><button class="button push" onclick={close}>Close</button></div>
</Modal>

<style>
	form,
	.only {
		display: grid;
		grid-template-columns: minmax(0, 260px) auto 1fr;
		align-items: end;
		gap: 0 12px;
	}
	form .help,
	.check {
		grid-column: 1 / -1;
	}
	.check {
		display: flex;
		align-items: center;
		gap: 10px;
		min-height: 44px;
		margin-top: 8px;
		cursor: pointer;
	}
	.check input {
		width: 24px;
		height: 24px;
		flex: none;
		accent-color: var(--aw-magenta);
	}
	.help {
		margin-top: 8px;
	}
	select option {
		background: var(--aw-raise);
	}
</style>
