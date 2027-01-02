<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import Alerts from '#lib/Alerts.svelte';
	import Banner from '#lib/Banner.svelte';
	import { load } from '#lib/load.svelte.ts';
	import { answers, app, groups } from '#lib/app.svelte.ts';
	import Dial from '#lib/Dial.svelte';
	import { backupLine, machine, uptime } from '#lib/facts.ts';
	import Facts from '#lib/Facts.svelte';
	import { ago, clock, count, date, percent } from '#lib/format.ts';
	import Head from '#lib/Head.svelte';
	import { phone } from '#lib/phone.ts';
	import Ring from '#lib/Ring.svelte';
	import ServerButtons from '#lib/ServerButtons.svelte';
	import StateBadge from '#lib/StateBadge.svelte';
	import Stats from '#lib/Stats.svelte';
	import { cancelled } from '#lib/steps.ts';
	import type { Operation, Toggle } from '#lib/types.ts';

	const s = $derived(app.servers?.find((v) => v.id === page.params.id));
	const toggles = load<{ switches: Toggle[] }>(() => (app.admin && s?.game && s.state === 'live' ? `/api/servers/${s.id}/switches` : null));
	const tests = $derived((toggles.value?.switches ?? []).filter((t) => t.test && t.now));
	const known = $derived(!!s && answers(s));
	const g = $derived(s ? groups(s) : null);

	function headline(o: Operation): string {
		if (cancelled(o)) return o.kind === 'restart' ? 'A restart was cancelled' : `The update to ${o.new} was cancelled`;
		if (o.kind === 'restart') return o.ok ? 'Restarted' : 'The restart did not work';
		if (o.old === o.new) return o.ok ? `Went back to ${o.new}` : `Going back to ${o.new} did not work`;
		return o.ok ? `Updated from ${o.old} to ${o.new}` : `The update to ${o.new} did not go through`;
	}
	function story(o: Operation): string {
		const at = (key: string) => o.steps.find((v) => v.key === key)?.at;
		const hold = at('hold');
		const swap = at('swap');
		const waited = hold && swap ? Math.round((new Date(swap).getTime() - new Date(hold).getTime()) / 60_000) : 0;
		return `${date(o.began)} to ${clock(o.ended ?? o.began)}, by ${o.actor}.${o.matches && waited ? ` Waited ${count(waited, 'minute')} for ${count(o.matches, 'match', 'matches')}.` : ''}${o.ok || cancelled(o) ? '' : ` ${o.detail}.`}`;
	}
</script>

{#if s && g}
	<Head title={s.label} trail={[{ name: 'Servers', href: '/' }]}>
		{#snippet badge()}{#if known || !phone.current}<StateBadge server={s} />{/if}{/snippet}
		{#if !phone.current}<ServerButtons server={s} />{/if}
	</Head>
	<Alerts server={s} />
	{#if tests.length}
		<Banner tone="warning" title="A test is on">
			{tests.map((t) => t.title).join(', ')}. This spoils real matches.
			{#snippet action()}<a class="button" href="/servers/{s.id}/game/advanced">Open switches</a>{/snippet}
		</Banner>
	{/if}
	{#if known}
		<div class="columns">
			<section class="panel dial" aria-label="Players">
				<Dial server={s} />
				<dl class="key">
					<div><dt><i class="match"></i>In {count(s.matches, 'match', 'matches')}</dt><dd>{g.known ? g.match : '–'}</dd></div>
					<div><dt><i class="queue"></i>Searching</dt><dd>{g.queue}</dd></div>
					<div><dt><i class="menu"></i>In the menu</dt><dd>{g.known ? g.menu : '–'}</dd></div>
					{#if s.limit}<div><dt><i class="free"></i>Free</dt><dd>{Math.max(0, s.limit - g.total)}</dd></div>{/if}
				</dl>
			</section>
			{#if app.admin}
				<div class="stack">
					<section class="panel" aria-labelledby="machine">
						<h2 id="machine">Machine</h2>
						<Stats facts={machine(s)} columns={3} />
					</section>
					{#if !phone.current}
						<section class="panel" aria-labelledby="version">
							<h2 id="version">Version and backups</h2>
							<Facts
								facts={[
									['Running', `${s.version}, ${uptime(s, app.now)}`],
									['Ready to install', s.update?.id ?? 'Nothing new'],
									['Last backup', backupLine(s, app.now)],
									['Backups', 'Daily, and before each update']
								]}
							/>
						</section>
					{/if}
				</div>
			{:else}
				<section class="panel" aria-labelledby="now">
					<h2 id="now">Now</h2>
					<Facts
						facts={[
							['Login queue', `${s.waiting} waiting`],
							['Running', `${s.version}, ${uptime(s, app.now)}`]
						]}
					/>
				</section>
			{/if}
		</div>
		{#if phone.current && app.admin}<ServerButtons server={s} />{/if}
		{#if !phone.current}
			<section class="panel last">
				{#if s.last_operation}
					<Ring tone={s.last_operation.ok ? 'ok' : 'warn'} />
					<div>
						<h2 class="strong">{headline(s.last_operation)}</h2>
						<p class="small">{story(s.last_operation)}</p>
					</div>
				{:else if app.admin}
					<Ring />
					<p class="small">No update or restart was made from the panel yet.</p>
				{/if}
				<button
					class="button push"
					onclick={() => {
						app.chosen = s.id;
						goto('/matches');
					}}>Matches on this server</button
				>
			</section>
		{/if}
	{:else}
		<div class="columns">
			<section class="panel dial" aria-label="Players">
				<Dial server={s} />
				{#if phone.current && app.admin}
					<div class="under"><Facts facts={[['Matches', `${s.matches} at ${clock(s.seen_at)}`], ['Version', s.version], ['Last stored backup', ago(s.backup?.stored, app.now)]]} /></div>
				{/if}
			</section>
			{#if !phone.current}
				<section class="panel" aria-labelledby="known">
					<h2 id="known">Last known, {clock(s.seen_at)}</h2>
					<Facts
						facts={[
							['Matches', String(s.matches)],
							...(s.machine ? [['CPU', percent(s.machine.cpu_percent)] as [string, string]] : []),
							['Version', s.version],
							...(s.backup ? [['Last stored backup', ago(s.backup.stored, app.now)] as [string, string]] : [])
						]}
					/>
				</section>
			{/if}
		</div>
		{#if s.state === 'offline' && app.admin && !phone.current}
			<section class="panel" aria-labelledby="stays">
				<h2 id="stays">If it stays like this</h2>
				<ol class="reading">
					<li>1. Check that the machine runs, in the hosting provider’s console.</li>
					<li>2. Look at the agent: journalctl -u aethyrwatch-agent</li>
					<li>3. If the machine is gone, build a new one in OTF and restore the last stored backup.</li>
				</ol>
			</section>
		{/if}
	{/if}
{:else}
	<Head title="No such server" trail={[{ name: 'Servers', href: '/' }]} />
{/if}

<style>
	.columns {
		display: grid;
		grid-template-columns: 440px minmax(0, 1fr);
		gap: 14px;
		align-items: start;
	}
	.panel.dial {
		padding: 20px 24px 14px;
	}
	.key {
		margin-top: 18px;
	}
	.key div {
		display: flex;
		justify-content: space-between;
		align-items: center;
		height: 34px;
	}
	.key dt {
		display: flex;
		align-items: center;
		gap: 12px;
	}
	.key dd {
		color: var(--aw-bright);
		font-weight: 600;
	}
	i {
		width: 18px;
		height: 8px;
		border-radius: 2px;
	}
	i.match {
		background: var(--aw-magenta);
	}
	i.queue {
		background: var(--aw-bright);
	}
	i.menu {
		background: var(--aw-dim);
	}
	i.free {
		background: var(--aw-raise);
		border: 1px solid var(--aw-dim);
	}
	#version,
	#known {
		margin-bottom: 8px;
	}
	.last {
		display: flex;
		align-items: center;
		gap: 16px;
		padding: 16px 20px;
	}
	.last h2 {
		font: var(--aw-text-data-strong);
		letter-spacing: 0;
	}
	ol {
		display: flex;
		flex-direction: column;
		gap: 8px;
		margin-top: 8px;
	}
	.under {
		margin-top: 16px;
	}
	@media (max-width: 1279px) {
		.columns {
			grid-template-columns: 1fr;
		}
	}
	@media (max-width: 999px) {
		.panel.dial {
			padding: 20px 16px 10px;
		}
		.key i {
			display: none;
		}
		.key div {
			height: 41px;
			border-top: 1px solid var(--aw-hair);
			font: var(--aw-text-label);
		}
		.key dd {
			font-weight: 400;
		}
		#machine {
			margin-bottom: 10px;
		}
	}
</style>
