<script lang="ts">
	import Alerts from '#lib/Alerts.svelte';
	import { answers, app, groups } from '#lib/app.svelte.ts';
	import { count, minutes } from '#lib/format.ts';
	import Head from '#lib/Head.svelte';
	import { phone } from '#lib/phone.ts';
	import { endMatch } from '#lib/questions.ts';
	import type { Match } from '#lib/types.ts';

	const s = $derived(app.server);
	const list = $derived(s && answers(s) ? (s.match_list ?? []) : []);
	const phases = { playing: 'Playing', loading: 'Loading', waiting: 'Waiting' };
	const time = (m: Match) => minutes(app.now - m.began * 1000, true);
</script>

<Head title="Matches" choose />
{#if s}
	{#if !answers(s)}<Alerts server={s} />{/if}
	<section class="panel list" aria-label="Matches on {s.label}">
		{#if phone.current}
			<ul>
				{#each list as m (m.id)}
					<li>
						<div><b><a href="/matches/{m.id}">{m.label}</a></b><p>{m.queue}, {m.map}, {m.phase === 'playing' ? time(m) : phases[m.phase].toLowerCase()}, {count(m.players, 'player')}</p></div>
						<button onclick={() => endMatch(s, m)}>End<span class="sr"> {m.label}</span></button>
					</li>
				{:else}<li>{answers(s) ? 'No match is running' : 'Not known now'}</li>{/each}
			</ul>
		{:else}
			<table>
				<thead><tr><th class="a">Match</th><th class="b">Queue</th><th class="c">Map and mode</th><th class="d">Phase</th><th class="e">Time</th><th>Players</th><th><span class="sr">Actions</span></th></tr></thead>
				<tbody>
					{#each list as m (m.id)}
						<tr>
							<td><a href="/matches/{m.id}">{m.label}</a></td>
							<td>{m.queue}</td>
							<td>{m.map}, {m.mode}</td>
							<td>{phases[m.phase]}</td>
							<td>{time(m)}</td>
							<td>{m.players}</td>
							<td><div class="row"><button class="button little danger" onclick={() => endMatch(s, m)}>End match<span class="sr"> {m.label}</span></button></div></td>
						</tr>
					{:else}<tr><td colspan="7">{answers(s) ? 'No match is running' : 'Not known now'}</td></tr>{/each}
				</tbody>
			</table>
		{/if}
	</section>
	{#if answers(s)}
		<p class="foot">{count(groups(s).match, 'player')} in {count(list.length, 'match', 'matches')}, {groups(s).queue} searching</p>
	{/if}
{/if}

<style>
	td a,
	li a {
		display: inline-block;
		padding: 5px 0;
	}
	.list {
		padding: 4px 20px 8px;
	}
	.a {
		width: 120px;
	}
	.b {
		width: 200px;
	}
	.c {
		width: 270px;
	}
	.d {
		width: 140px;
	}
	.e {
		width: 110px;
	}
	.foot {
		font: var(--aw-text-label);
	}
	li b {
		font: var(--aw-text-data-strong);
		color: var(--aw-bright);
	}
	li {
		display: flex;
		align-items: center;
		justify-content: space-between;
		min-height: 66px;
		border-top: 1px solid var(--aw-hair);
	}
	li p {
		margin-top: 3px;
		font: var(--aw-text-small);
	}
	li button {
		align-self: stretch;
		padding: 0 0 0 24px;
		border: 0;
		background: none;
		font: var(--aw-text-label);
	}
	@media (max-width: 999px) {
		.list {
			padding: 4px 16px;
		}
	}
</style>
