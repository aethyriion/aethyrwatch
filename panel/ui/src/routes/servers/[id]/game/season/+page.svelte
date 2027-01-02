<script lang="ts">
	import { page } from '$app/state';
	import { app } from '#lib/app.svelte.ts';
	import { load } from '#lib/load.svelte.ts';
	import { season } from '#lib/questions.ts';
	import type { Seasons } from '#lib/types.ts';

	const s = $derived(app.servers?.find((v) => v.id === page.params.id));
	const id = $derived(s?.id);
	const seasons = load<Seasons>(() => id && `/api/servers/${id}/season`);
	const now = $derived(seasons.value);
	const can = $derived((now?.choices ?? []).filter((c) => c.record !== 'none'));
	const missing = $derived((now?.choices ?? []).length - can.length);
</script>

{#if seasons.error}<p class="help error" role="alert">{seasons.error}</p>{:else if !now}<p role="status">Loading… The first time can take a while.</p>{/if}
{#if s && now}
	<section class="panel" aria-labelledby="season">
		<h2 id="season">Competitive season</h2>
		<div class="chips" role="group" aria-labelledby="season">
			{#each can as c (c.season)}
				<button class="chip" aria-pressed={c.season === now.season.season} title={c.name || undefined} onclick={() => c.season !== now.season.season && season(s, c.season)}>{c.season}{c.season === now.default ? ', the usual one' : ''}</button>
			{/each}
		</div>
		{#if !now.season.plays}<p class="help error">Nobody can play competitive now: {now.season.plays_why || 'the server cannot host it'}.</p>{/if}
		<p class="small">
			Each season keeps its own ratings.
			{#if missing}{missing} more cannot be chosen: this server does not have their data.{/if}
		</p>
	</section>
	<p class="small">The event for everybody is in <a href="/servers/{s.id}/settings">Settings</a>.</p>
{/if}

<style>
	.panel {
		display: flex;
		flex-direction: column;
		gap: 16px;
	}
	a {
		color: var(--aw-bright);
		text-decoration: underline;
	}
</style>
