<script lang="ts">
	import { answers, app } from '#lib/app.svelte.ts';
	import Alerts from '#lib/Alerts.svelte';
	import { recent } from '#lib/audit.ts';
	import Badge from '#lib/Badge.svelte';
	import { forAdmin, forModerator, glance } from '#lib/facts.ts';
	import { ago, brief, count, minutes } from '#lib/format.ts';
	import Head from '#lib/Head.svelte';
	import { load } from '#lib/load.svelte.ts';
	import { phone } from '#lib/phone.ts';
	import ServerButtons from '#lib/ServerButtons.svelte';
	import StateBadge from '#lib/StateBadge.svelte';
	import Stats from '#lib/Stats.svelte';
	import TokenDialog from '#lib/TokenDialog.svelte';
	import type { Entry, Token } from '#lib/types.ts';

	const servers = $derived(app.servers ?? []);
	const one = $derived(servers.length === 1 ? servers[0] : null);
	const several = $derived(servers.length > 1);
	let entries = $state.raw<Entry[]>([]);
	let adding = $state(false);
	/** Those that have a token and are not in the list: their agent never connected, or a test server is gone. */
	const all = load<{ tokens: Token[] }>(() => (app.admin ? '/api/tokens' : null));
	const absent = $derived((all.value?.tokens ?? []).filter((t) => !servers.some((s) => s.id === t.id)));

	$effect(() => {
		void app.changes;
		if (one && app.admin && !phone.current)
			app.get('/api/audit?limit=5').then(
				(r) => (entries = r.entries),
				() => {}
			);
	});
</script>

<Head title="Servers" />
{#each servers as s (s.id)}
	{#if one}<Alerts server={s} />{/if}
	<section class="panel" aria-labelledby="server-{s.id}">
		<div class={['top', { tall: one && app.admin }]}>
			<h2 id="server-{s.id}"><a href="/servers/{s.id}">{s.label}</a></h2>
			<StateBadge server={s} />
			{#if s.temporary}<Badge>Test server</Badge>{/if}
			{#if s.update && !phone.current}<Badge>Update ready: {s.update.id}</Badge>{/if}
			{#if one && app.admin}<div class="strip push" aria-hidden="true"></div>{/if}
			{#if app.admin && !phone.current}
				<div class={one ? '' : 'push'}>
					{#if s.operation}<a class="button" href="/servers/{s.id}/update">See progress</a>
					{:else if !answers(s)}<a class="button" href="/servers/{s.id}">See details</a>
					{:else}<ServerButtons server={s} />{/if}
				</div>
			{/if}
		</div>
		{#if app.admin}
			<Stats facts={phone.current && several ? glance(s, app.now) : forAdmin(s, app.now)} />
			{#if phone.current && one}<div class="below"><ServerButtons server={s} /></div>{/if}
		{:else}
			<Stats facts={forModerator(s, app.now)} />
		{/if}
	</section>
{:else}
	<section class="panel">
		<h3 class="strong">No server has connected yet</h3>
		<p class="reading">New servers are made in OTF. One shows up here when its agent first connects.</p>
	</section>
{/each}

{#if app.admin && one && !phone.current}
	<div class="columns">
		<section class="panel" aria-labelledby="matches">
			<h2 id="matches">Matches now</h2>
			<table>
				<thead class="sr"><tr><th>Match</th><th>Queue</th><th>Map</th><th>Time</th><th>Players</th></tr></thead>
				<tbody>
					{#each answers(one) ? (one.match_list ?? []) : [] as m (m.id)}
						<tr><td>{m.label}</td><td>{m.queue}</td><td>{m.map}</td><td>{m.phase === 'playing' ? minutes(app.now - m.began * 1000, true) : m.phase === 'loading' ? 'Loading' : 'Waiting'}</td><td>{count(m.players, 'player')}</td></tr>
					{:else}
						<tr><td colspan="5">{answers(one) ? 'No match is running' : 'Not known now'}</td></tr>
					{/each}
				</tbody>
			</table>
		</section>
		<section class="panel" aria-labelledby="recent">
			<h2 id="recent">Recent</h2>
			<ul>
				{#each entries as e (e.seq)}<li><span>{recent(e)}</span><time datetime={e.at}>{brief(e.at)}</time></li>{:else}<li>Nothing yet</li>{/each}
			</ul>
		</section>
	</div>
{/if}

{#if app.admin}
	<section class="panel" aria-labelledby="add">
		<div class="top">
			<h2 id="add">Another server</h2>
			<button class="button push" onclick={() => (adding = true)}>Add a server</button>
		</div>
		<p class="reading">It gets a token here and is made in OTF. It shows up above when its agent first connects.</p>
		{#if absent.length}
			<ul class="absent">
				{#each absent as t (t.id)}
					<li><div><b>{t.label}</b><p>{t.name}, {t.seen ? `last seen ${ago(t.seen, app.now)}` : 'never connected'}</p></div><a class="button little" href="/servers/{t.id}/settings">Settings<span class="sr"> of {t.label}</span></a></li>
				{/each}
			</ul>
		{/if}
		{#if all.error}<p class="help error" role="alert">{all.error}</p>{/if}
	</section>
	{#if adding}<TokenDialog close={() => (adding = false)} />{/if}
{/if}

{#if !app.admin}
	<div class="columns even">
		{#if !phone.current}
			<section class="panel">
				<h2>You can</h2>
				<p class="reading">Kick, silence, suspend and ban players. End a match. Lift a ban or a suspension.</p>
				<a class="button outline" href="/players">Go to players</a>
			</section>
		{/if}
		<section class="panel">
			<h2>Ask an admin for</h2>
			<p class="reading">Restarts, updates and backups. The invite code, the sign-in limit, events and announcements. New accounts, passwords, new names and deletions.</p>
		</section>
	</div>
{/if}

<style>
	.top {
		display: flex;
		align-items: center;
		gap: 14px;
		min-height: 42px;
	}
	.top.tall {
		min-height: 60px;
	}
	.top h2 {
		margin-right: 0;
	}
	h2 a {
		border-radius: 6px;
	}
	h2 a:hover {
		text-decoration: underline;
		text-underline-offset: 4px;
	}
	.panel > :global(.stats) {
		margin: 8px 0 -10px;
	}
	.strip {
		width: 330px;
		height: 60px;
		border-radius: 10px;
		background: var(--aw-raise) url('#lib/art/strip.svg') center / 330px 60px no-repeat;
	}
	.columns {
		display: grid;
		grid-template-columns: minmax(0, 700fr) minmax(0, 452fr);
		gap: 14px;
		align-items: start;
	}
	.columns.even {
		grid-template-columns: 1fr 1fr;
	}
	.columns h2 {
		margin-bottom: 8px;
	}
	.columns.even h2 {
		margin-bottom: 6px;
	}
	.columns .button {
		margin-top: 16px;
	}
	.columns .panel {
		padding-bottom: 10px;
	}
	.columns.even .panel {
		padding: 20px 22px;
	}
	td:nth-child(1) {
		width: 150px;
	}
	td:nth-child(2),
	td:nth-child(3) {
		width: 140px;
	}
	td:nth-child(4) {
		width: 110px;
	}
	td {
		height: 58px;
		padding: 0 8px 8px 0;
	}
	tr:last-child td {
		height: 50px;
	}
	li {
		display: flex;
		justify-content: space-between;
		gap: 12px;
		height: 53px;
		padding-top: 12px;
		border-top: 1px solid var(--aw-hair);
	}
	li:last-child {
		height: 44px;
	}
	li span {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.absent {
		margin-top: 14px;
	}
	.absent li {
		align-items: center;
		height: auto;
		padding: 10px 0;
	}
	.absent li:last-child {
		padding-bottom: 0;
	}
	.absent b {
		font: var(--aw-text-data-strong);
		color: var(--aw-bright);
	}
	.absent p {
		font: var(--aw-text-small);
	}
	time {
		color: var(--aw-bright);
		white-space: nowrap;
	}
	@media (max-width: 1279px) {
		.strip {
			display: none;
		}
		.top {
			flex-wrap: wrap;
		}
	}
	@media (max-width: 999px) {
		.top,
		.top.tall {
			justify-content: space-between;
			min-height: 28px;
		}
		.panel > :global(.stats) {
			margin: 10px 0 0;
		}
		.below {
			margin-top: 12px;
		}
		.columns.even {
			grid-template-columns: 1fr;
		}
		.columns.even .panel {
			padding: 16px;
		}
	}
</style>
