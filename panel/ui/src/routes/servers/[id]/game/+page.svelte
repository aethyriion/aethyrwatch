<script lang="ts">
	import { page } from '$app/state';
	import { app } from '#lib/app.svelte.ts';
	import { count, minutes } from '#lib/format.ts';
	import { load } from '#lib/load.svelte.ts';
	import { phone } from '#lib/phone.ts';
	import QueueDialog from '#lib/QueueDialog.svelte';
	import { forceMap, playersToStart, resetQueue } from '#lib/questions.ts';
	import type { Queue, Queues } from '#lib/types.ts';

	const s = $derived(app.servers?.find((v) => v.id === page.params.id));
	const id = $derived(s?.id);
	const game = load<Queues>(() => id && `/api/servers/${id}/queues`);
	let typed = $state<number | null>(null);
	let map = $state('');
	let all = $state(false);
	let find = $state('');
	let open = $state('');

	$effect(() => {
		void id; // what was typed was meant for the other server
		typed = null;
		map = open = find = '';
	});

	const now = $derived(game.value);
	const queues = $derived(now?.queues ?? []);
	/** What players can choose now. Quick Play and the like, today's Arcade, and this season's competitive queues. */
	const usual = (q: Queue) => q.season || q.shown === 'always' || q.shown === 'daily';
	const shown = $derived(
		queues
			.filter((q) => (find.trim() ? q.name.toLowerCase().includes(find.trim().toLowerCase()) : all || usual(q) || q.players_to_start > 0 || q.fill_running || q.changed))
			.sort((a, b) => Number(usual(b)) - Number(usual(a)) || Number(b.season) - Number(a.season) || a.name.localeCompare(b.name))
	);
	const misfits = $derived.by(() => {
		const ids = new Set((now?.forced.cannot_play ?? []).map((c) => c.card));
		return queues.filter((q) => usual(q) && ids.has(q.card)).map((q) => q.name || 'one without a name');
	});
	const own = $derived(queues.filter((q) => q.players_to_start > 0).map((q) => q.name || 'a queue without a name'));
	const chosen = $derived(queues.find((q) => q.card === open));
	const starts = (q: Queue) => (q.players_to_start ? count(q.players_to_start, 'player') : now?.players_to_start ? `${count(now.players_to_start, 'player')}, as the server` : 'Full teams');
	const when = (q: Queue) => (q.season ? 'This season' : q.shown === 'never' ? 'Not now' : q.shown === 'daily' ? 'Some days' : q.shown.startsWith('event:') ? `During ${q.shown.slice(6).split(',').join(', ')}` : 'Always');
	const pick = (w: { pick: string; pass: boolean }) => w.pick[0].toUpperCase() + w.pick.slice(1) + (w.pass ? ', with a pass' : '');
	const save = (n: number) => s && playersToStart(s, n, own, () => (typed = null));
</script>

{#if s}
	{#if game.error}<p class="help error" role="alert">{game.error}</p>{:else if !now}<p role="status">Loading…</p>{/if}
	{#if now}
		<div class="columns">
			<section class="panel" aria-labelledby="starts">
				<h2 id="starts">Players who start a match</h2>
				<div class="chips" role="group" aria-labelledby="starts">
					{#each [0, 2, 4, 6] as n (n)}
						<button class="chip" aria-pressed={now.players_to_start === n} onclick={() => now.players_to_start !== n && save(n)}>{n || 'Full teams'}</button>
					{/each}
				</div>
				<form
					onsubmit={(e) => {
						e.preventDefault();
						save(typed ?? 0);
					}}
				>
					<div>
						<label class="label" for="players">Another number</label>
						<input id="players" class="field" type="number" min="0" max="64" required bind:value={() => typed ?? now.players_to_start, (v) => (typed = v)} aria-describedby="players-help" />
					</div>
					<button class="button" disabled={typed === null || typed === now.players_to_start}>Save</button>
				</form>
				<p class="small" id="players-help">
					All players together, not per team: 2 is one against one. 0 means full teams.
					{#if own.length}{own.join(', ')} {own.length === 1 ? 'has its own number and does' : 'have their own numbers and do'} not follow this one.{/if}
				</p>
			</section>
			<section class="panel" aria-labelledby="forced">
				<h2 id="forced">One map everywhere</h2>
				{#if now.forced.forced}
					<p><b class="strong">{now.forced.map}</b> is played in every queue that can play it.{#if misfits.length}{' '}Not in {misfits.join(', ')}.{/if}</p>
					<button class={['button outline', { wide: phone.current }]} onclick={() => forceMap(s, null)}>Stop forcing</button>
				{:else}
					<div class="whole">
						<label class="label" for="map">Map</label>
						<select id="map" class="field" bind:value={map}><option value="">Each queue plays its own</option>{#each now.maps as m (m.id)}<option value={m.id}>{m.name}</option>{/each}</select>
					</div>
					<button
						class={['button', { wide: phone.current }]}
						disabled={!map}
						onclick={() => {
							const m = now.maps.find((v) => v.id === map);
							if (m) forceMap(s, m);
						}}>Force this map</button
					>
				{/if}
				<p class="small">For test nights and tournaments. Running matches do not change.</p>
			</section>
		</div>
		<section class="panel list" aria-labelledby="queues">
			<div class="row">
				<h2 id="queues">Queues</h2>
				<input class="field find push" type="search" aria-label="Find a queue" placeholder="Find a queue" bind:value={find} />
				<button class="chip" aria-pressed={all} disabled={!!find.trim()} onclick={() => (all = !all)}>All {queues.length}</button>
			</div>
			{#if phone.current}
				<ul>
					{#each shown as q (q.card)}
						<li>
							<div><b>{q.name || 'Without a name'}</b><p>{starts(q)}. {q.pairs_on} of {q.pairs} maps{q.changed ? ', changed' : ''}. {when(q)}</p></div>
							<button class="button little" onclick={() => (open = q.card)}>Change<span class="sr"> {q.name}</span></button>
						</li>
					{:else}<li>No queue has that name</li>{/each}
				</ul>
			{:else}
				<table>
					<thead><tr><th>Queue</th><th>In the menu</th><th>A match starts with</th><th>Joins running ones</th><th>Maps and modes</th><th><span class="sr">Actions</span></th></tr></thead>
					<tbody>
						{#each shown as q (q.card)}
							<tr>
								<td>{q.name || 'Without a name'}</td>
								<td>{when(q)}</td>
								<td>{starts(q)}</td>
								<td>{q.fill_running ? 'Yes' : 'No'}</td>
								<td>{q.pairs_on} of {q.pairs}{q.changed ? ', changed' : ''}</td>
								<td>
									<div class="row">
										{#if q.changed}<button class="button little" onclick={() => resetQueue(s, q)}>Reset maps<span class="sr"> of {q.name}</span></button>{/if}
										<button class="button little" onclick={() => (open = q.card)}>Change<span class="sr"> {q.name}</span></button>
									</div>
								</td>
							</tr>
						{:else}<tr><td colspan="6">No queue has that name</td></tr>{/each}
					</tbody>
				</table>
			{/if}
		</section>
		{#if now.waits?.length}
			<section class="panel list" aria-labelledby="waits">
				<h2 id="waits">Waiting times in the last day</h2>
				{#if phone.current}
					<ul>
						{#each now.waits as w (w.card + w.pick + w.pass)}
							<li><div><b>{w.card_name}, {pick(w)}</b><p>Shown {minutes(w.shown_s * 1000)}, waited {minutes(w.waited_s * 1000)}. {count(w.players, 'player')}</p></div></li>
						{/each}
					</ul>
				{:else}
					<table>
						<thead><tr><th>Queue</th><th>Role</th><th>The game showed</th><th>They waited</th><th>Players</th></tr></thead>
						<tbody>
							{#each now.waits as w (w.card + w.pick + w.pass)}
								<tr><td>{w.card_name}</td><td>{pick(w)}</td><td>{minutes(w.shown_s * 1000)}</td><td>{minutes(w.waited_s * 1000)}</td><td>{w.players}</td></tr>
							{/each}
						</tbody>
					</table>
				{/if}
				<p class="small">Medians. A restart of the server starts them again.</p>
			</section>
		{/if}
		{#if chosen}<QueueDialog server={s} queue={chosen} close={() => (open = '')} />{/if}
	{/if}
{/if}

<style>
	.columns {
		display: grid;
		grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
		gap: 14px;
	}
	.columns .panel {
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: 16px;
		padding: 20px 22px 22px;
	}
	form {
		display: flex;
		align-items: end;
		gap: 12px;
	}
	.whole {
		width: 100%;
	}
	.list {
		padding: 18px 20px 12px;
	}
	.list .small {
		margin: 8px;
	}
	.list h2 {
		padding: 0 8px;
	}
	li {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
		padding: 12px 0;
	}
	li + li {
		border-top: 1px solid var(--aw-hair);
	}
	li b {
		color: var(--aw-bright);
	}
	li p {
		font: var(--aw-text-small);
	}
	.find {
		width: 220px;
		min-height: 36px;
	}
	select option {
		background: var(--aw-raise);
	}
	@media (max-width: 999px) {
		.columns {
			grid-template-columns: minmax(0, 1fr);
		}
		.columns .panel,
		.list {
			padding: 16px;
		}
		.list h2 {
			padding: 0;
		}
		.list .small {
			margin: 8px 0 0;
		}
		.find {
			flex: 1;
			width: auto;
			margin-left: 0;
		}
	}
</style>
