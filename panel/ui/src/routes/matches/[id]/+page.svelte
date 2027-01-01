<script lang="ts">
	import { page } from '$app/state';
	import Alerts from '#lib/Alerts.svelte';
	import { answers, app } from '#lib/app.svelte.ts';
	import Banner from '#lib/Banner.svelte';
	import { count, minutes } from '#lib/format.ts';
	import Head from '#lib/Head.svelte';
	import { load } from '#lib/load.svelte.ts';
	import MatchTools from '#lib/MatchTools.svelte';
	import { endMatch } from '#lib/questions.ts';
	import type { MatchDetails } from '#lib/types.ts';

	/** One running match: who plays what, and for admins the tools that change it. */
	const s = $derived(app.server);
	const id = $derived(page.params.id ?? '');
	const up = $derived(!!s && answers(s));
	const row = $derived(s?.match_list?.find((m) => m.id === id));
	const match = load<MatchDetails>(() => (s && up ? `/api/servers/${s.name}/matches/${id}` : null));
	const m = $derived(match.value);
	const states: Record<string, string> = { playing: 'Playing', loading: 'Loading', waiting: 'Waiting' };
	// The tools are shown after a question, once for each match.
	let shown = $state('');
</script>

<Head title={row?.label ?? 'Match'} />
<p><a href="/matches">All matches</a></p>
{#if s}
	{#if !up}<Alerts server={s} />{/if}
	{#if match.error}<p class="panel reading" role="alert">{match.error[0].toUpperCase() + match.error.slice(1)}.</p>
	{:else if m}
		<section class="panel" aria-labelledby="who">
			<div class="top">
				<div>
					<h2 id="who">{m.map}, {m.mode}</h2>
					<p>{m.card_name || 'Custom'}, {(states[m.phase] ?? m.phase).toLowerCase()}, {row ? minutes(app.now - row.began * 1000, true) : minutes(m.elapsed_s * 1000, true)}</p>
				</div>
				<div class="row">
					<button class="button" onclick={() => app.changes++}>Refresh</button>
					{#if row}<button class="button danger" onclick={() => endMatch(s, row)}>End match</button>{/if}
				</div>
			</div>
			<div class="teams">
				{#each [...new Set((m.players ?? []).map((p) => p.team))].sort() as team (team)}
					<div>
						<h3>Team {team}</h3>
						<ul>
							{#each (m.players ?? []).filter((p) => p.team === team) as p (p.account)}
								<li><b>{p.name}</b><span>{p.hero || 'No hero yet'}{p.state === 'playing' ? '' : `, ${(states[p.state] ?? p.state).toLowerCase()}`}</span></li>
							{/each}
						</ul>
					</div>
				{:else}<p>Nobody is in it.</p>{/each}
			</div>
		</section>
		{#if app.admin && m.players?.length}
			{#if !s.game}
				<Banner tone="info" title="The match tools need agent 0.4.0">They work once the server has a new machine with the newer agent.</Banner>
			{:else if shown === id}
				<MatchTools server={s} {id} players={m.players} />
			{:else}
				<section class="panel" aria-labelledby="tools">
					<h2 id="tools">Match tools</h2>
					<p class="reading">Bots, other heroes, moving and healing players, and the time left. OpenWatch has them for tests. They change this match for {count(m.players.length, 'player')} and can spoil it.</p>
					<button class="button self" onclick={() => (shown = id)}>Show the tools for {m.label}</button>
				</section>
			{/if}
		{/if}
	{:else if up}<p class="panel reading">Loading…</p>{/if}
{/if}

<style>
	section {
		display: grid;
		gap: 18px;
		padding: 20px;
	}
	.top {
		display: flex;
		flex-wrap: wrap;
		align-items: start;
		justify-content: space-between;
		gap: 14px;
	}
	.top p {
		margin-top: 6px;
	}
	.teams {
		display: grid;
		grid-template-columns: 1fr 1fr;
		gap: 24px 32px;
	}
	h3 {
		font: var(--aw-text-data-strong);
		color: var(--aw-bright);
	}
	li {
		display: flex;
		justify-content: space-between;
		gap: 12px;
		padding: 10px 0;
		border-top: 1px solid var(--aw-hair);
	}
	h3 + ul {
		margin-top: 10px;
	}
	.self {
		justify-self: start;
	}
	@media (max-width: 999px) {
		.teams {
			grid-template-columns: 1fr;
		}
	}
</style>
