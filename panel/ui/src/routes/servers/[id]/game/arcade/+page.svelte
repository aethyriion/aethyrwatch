<script lang="ts">
	import { page } from '$app/state';
	import { app } from '#lib/app.svelte.ts';
	import { load } from '#lib/load.svelte.ts';
	import { slot } from '#lib/questions.ts';
	import type { Arcade } from '#lib/types.ts';

	const s = $derived(app.servers?.find((v) => v.id === page.params.id));
	const id = $derived(s?.id);
	const arcade = load<Arcade>(() => id && `/api/servers/${id}/arcade`);
	const now = $derived(arcade.value);
	let chosen = $state<Record<number, string>>({});
	$effect(() => {
		void id;
		chosen = {};
	});

	const groups = $derived((now?.candidates ?? []).filter((c) => c.available));
	const ours = $derived((now?.slots ?? []).some((v) => v.why === 'operator'));
	const why: Record<string, string> = { 'daily-fixed': 'The game shows it, the same every day', 'daily-rotating': 'The game shows it today', permanent: 'The game always shows it', none: 'The game leaves it empty' };
</script>

{#if arcade.error}<p class="help error" role="alert">{arcade.error}</p>{:else if !now}<p role="status">Loading… The first time can take a while.</p>{/if}
{#if s && now}
	<section class="panel" aria-labelledby="slots">
		<div class="row">
			<h2 id="slots">The Arcade's slots</h2>
			{#if ours}<button class="button little push" onclick={() => slot(s, 0, 'reset')}>Give all back to the game</button>{/if}
		</div>
		<p class="small">As new accounts see them. A player's own event can add others. What you put here stays after a restart.</p>
		<ul>
			{#each now.slots ?? [] as v (v.slot)}
				<li>
					<div class="what">
						<b>{v.slot}. {v.group ? v.name || 'Without a name' : 'Empty'}</b>
						<p>{v.why === 'operator' ? `Chosen here${v.own ? `. The game would show ${v.own.name}` : ''}` : v.why === 'event' ? `Part of ${v.event || 'the event'}` : (why[v.why] ?? v.why)}{v.group && !v.plays ? `. Nobody can play it: ${v.plays_why || 'the server cannot host it'}` : ''}</p>
					</div>
					<div class="row">
						<select class="field" aria-label="Group for slot {v.slot}" bind:value={() => chosen[v.slot] ?? '', (g) => (chosen[v.slot] = g)}>
							<option value="">Put something here</option>
							{#each groups as g (g.group)}{#if g.group !== v.group}<option value={g.group}>{g.name || `Without a name (${g.group.slice(-3)})`}{g.slot ? `, now in slot ${g.slot}` : ''}{g.plays ? '' : ', cannot be played'}</option>{/if}{/each}
						</select>
						<button
							class="button little"
							disabled={!chosen[v.slot]}
							onclick={() => {
								const g = groups.find((x) => x.group === chosen[v.slot]);
								if (g) slot(s, v.slot, g, () => (chosen[v.slot] = ''));
							}}>Put<span class="sr"> it into slot {v.slot}</span></button
						>
						{#if v.why === 'operator'}<button class="button little" onclick={() => slot(s, v.slot, 'reset')}>Give back<span class="sr"> slot {v.slot}</span></button>{/if}
						{#if v.group}<button class="button little danger" onclick={() => slot(s, v.slot, 'none')}>Empty<span class="sr"> slot {v.slot}</span></button>{/if}
					</div>
				</li>
			{/each}
		</ul>
	</section>
{/if}

<style>
	.panel {
		padding: 20px 22px 12px;
	}
	.small {
		margin: 8px 0;
	}
	li {
		display: flex;
		align-items: center;
		gap: 12px 20px;
		flex-wrap: wrap;
		padding: 12px 0;
		border-top: 1px solid var(--aw-hair);
	}
	.what {
		flex: 1 1 260px;
	}
	.what b {
		color: var(--aw-bright);
	}
	.what p {
		font: var(--aw-text-small);
	}
	select {
		width: 260px;
	}
	select option {
		background: var(--aw-raise);
	}
	@media (max-width: 999px) {
		.panel {
			padding: 16px;
		}
		select {
			width: 100%;
		}
	}
</style>
