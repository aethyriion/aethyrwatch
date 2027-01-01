<script lang="ts">
	import { page } from '$app/state';
	import { app, groups } from '#lib/app.svelte.ts';
	import Banner from '#lib/Banner.svelte';
	import { count, minutes } from '#lib/format.ts';
	import Head from '#lib/Head.svelte';
	import Log from '#lib/Log.svelte';
	import { phone } from '#lib/phone.ts';
	import { cancel } from '#lib/questions.ts';
	import Ring from '#lib/Ring.svelte';
	import { cancelled, steps } from '#lib/steps.ts';

	const longest = 20 * 60_000; // that the agent waits for matches

	const s = $derived(app.servers?.find((v) => v.name === page.params.name));
	const o = $derived(s?.operation ?? s?.last_operation);
	const lines = $derived(s && o ? steps(s, o, app.now, phone.current) : []);
	const left = $derived(o?.deadline ? Math.max(0, new Date(o.deadline).getTime() - app.now) : null);
	const back = $derived(o?.detail?.startsWith('rolled back'));
	const lost = $derived(o?.detail?.includes('THE ROLLBACK FAILED TOO'));
	const word = $derived(o?.kind === 'restart' ? 'restart' : 'update');
	const still = $derived.by(() => {
		if (!s || !o) return '';
		const g = groups(s);
		return g.match ? `${count(g.match, 'player')} ${g.match === 1 ? 'is' : 'are'} still in ${count(o.waiting || s.matches, 'match', 'matches')}.` : 'No match is left.';
	});
	let log = $state(false);
</script>

{#if s && o}
	<Head
		title={word === 'update' ? 'Update' : 'Restart'}
		trail={[
			{ name: 'Servers', href: '/' },
			{ name: s.label, href: `/servers/${s.name}` }
		]}
	>
		{#if !phone.current}
			{#if o.ended}<a class="button outline" href="/servers/{s.name}">Back to {s.label}</a>
			{:else if app.admin}<button class="button" disabled={left === null} onclick={() => cancel(s, word)}>Cancel {word}</button>{/if}
		{/if}
	</Head>

	{#if o.ended && lost}
		<Banner tone="error" title="The update and the rollback both failed">{s.label} is down and needs a person. Nobody can play. Open the hosting provider’s console and follow infra/servers/README.md.</Banner>
	{:else if o.ended && back}
		<Banner tone="error" title="The update did not hold, so {s.label} runs {o.old} again">Players can sign in. No progress was lost: the copy was made after the last match ended.</Banner>
	{:else if o.ended && cancelled(o)}
		<Banner tone="info" title="The {word} was cancelled">{s.label} runs {s.version} as before, and players can sign in.</Banner>
	{:else if o.ended && !o.ok}
		<Banner tone="warning" title="The {word} did not go through">{s.label} runs {s.version}. The agent says: {o.detail || 'nothing more'}.</Banner>
	{:else if o.ended}
		<Banner tone="info" title="The {word} is finished">{s.label} runs {s.version}, and players can sign in.</Banner>
	{/if}

	{#if phone.current && left !== null}
		<section class="panel">
			<h2>{minutes(left)} left at most</h2>
			<p class="reading">{still}</p>
		</section>
	{/if}

	<div class="columns">
		<ol class="panel" aria-label="Steps">
			{#each lines as l (l.key)}
				<li class={l.state} aria-current={l.state === 'now' ? 'step' : undefined}>
					<Ring
						tone={l.state === 'done' ? 'ok' : l.state === 'now' ? 'magenta' : l.state === 'failed' ? 'err' : l.state === 'back' ? 'warn' : 'free'}
						dot={l.state !== 'now' && l.state !== 'next'}
						part={l.state === 'now' ? (l.key === 'wait' && left !== null ? 1 - left / longest : 0.65) : 1}
					/>
					<div>
						<b>{l.title}</b><span class="sr">{{ done: ', done', now: ', running', next: ', to come', failed: ', failed', back: ', done' }[l.state]}</span>
						<p>{l.text}</p>
					</div>
					<span class="push">{l.time}</span>
				</li>
			{/each}
		</ol>
		{#if !phone.current}
			<div class="stack">
				{#if left !== null}
					<section class="panel wait" aria-label="Time left">
						<div class="count">
							<Ring size={220} width={14} tone="magenta" part={left / longest} />
							<div><b>{minutes(left)}</b><span>at most</span></div>
						</div>
						<p class="reading">{still} You can cancel until the {word === 'update' ? 'swap' : 'restart'} starts.</p>
					</section>
					<section class="panel see">
						<h2>Players see</h2>
						<p>AethyrWatch restarts{word === 'update' ? ' for an update' : ''} in 20 min at the latest. Please finish your match.</p>
						<p class="small">Sent when the wait began. Sent again at 10, 5 and 1 minutes left.</p>
					</section>
				{:else if o.ended && !o.ok && !cancelled(o) && app.admin}
					<section class="panel see">
						<h2>What to do next</h2>
						<p class="reading">Read the server log for the reason. Try the same version again only when you know why it failed.</p>
						<button class="button" onclick={() => (log = true)}>Open the server log</button>
					</section>
				{:else if !o.ended}
					<section class="panel see">
						<h2>No way back now</h2>
						<p class="reading">{o.steps.some((v) => v.key === 'swap') ? `The ${word} cannot be cancelled any more.` : 'Players notice nothing yet. It can be cancelled while it waits for matches.'}</p>
					</section>
				{/if}
			</div>
		{/if}
	</div>
	{#if !o.ended && word === 'update' && !phone.current}
		<p class="panel reading">If the new version is not healthy, the agent puts {o.old} and the accounts back by itself.</p>
	{/if}
	{#if phone.current && !o.ended && app.admin}<button class="button wide" disabled={left === null} onclick={() => cancel(s, word)}>Cancel {word}</button>{/if}
	{#if log}<Log server={s} close={() => (log = false)} />{/if}
{:else}
	<Head title="Update" trail={[{ name: 'Servers', href: '/' }]} />
	<p class="panel reading">Nothing is running.</p>
{/if}

<style>
	.columns {
		display: grid;
		grid-template-columns: minmax(0, 728fr) minmax(0, 424fr);
		gap: 14px;
		align-items: start;
	}
	ol {
		padding: 12px 22px;
	}
	li {
		display: flex;
		align-items: center;
		gap: 16px;
		height: 67px;
	}
	b {
		font: var(--aw-text-data-strong);
		color: var(--aw-bright);
	}
	.next b {
		color: var(--aw-fg);
	}
	li p {
		margin-top: 2px;
		font: var(--aw-text-label);
	}
	li .push {
		font: var(--aw-text-label);
	}
	.wait {
		text-align: center;
	}
	.wait p {
		margin-top: 14px;
	}
	.count {
		position: relative;
		width: 220px;
		margin: 4px auto 0;
	}
	.count div {
		position: absolute;
		inset: 0;
		display: flex;
		flex-direction: column;
		align-items: center;
		justify-content: center;
	}
	.count b {
		font: 600 42px/1.2 var(--aw-font-data);
		letter-spacing: -0.04em;
	}
	.see {
		padding: 20px 22px;
	}
	.see h2 {
		margin-bottom: 8px;
	}
	.see p:not([class]) {
		color: var(--aw-bright);
		margin-bottom: 8px;
	}
	.see .button {
		margin-top: 14px;
	}
	@media (max-width: 1099px) {
		.columns {
			grid-template-columns: 1fr;
		}
	}
	@media (max-width: 999px) {
		ol {
			padding: 6px 16px;
		}
	}
</style>
