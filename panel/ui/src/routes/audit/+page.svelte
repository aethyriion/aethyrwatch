<script lang="ts">
	import { app } from '#lib/app.svelte.ts';
	import { outcome } from '#lib/audit.ts';
	import Banner from '#lib/Banner.svelte';
	import { brief, count, stamp } from '#lib/format.ts';
	import Head from '#lib/Head.svelte';
	import { phone } from '#lib/phone.ts';
	import type { Entry } from '#lib/types.ts';

	interface Check {
		name: string;
		ok: boolean;
		entries: number;
		error?: string;
	}
	const chips = [
		['', 'Everyone'],
		['staff', 'Staff'],
		['agent', 'Agent']
	];
	let who = $state('');
	let find = $state('');
	let entries = $state.raw<Entry[] | null>(null);
	let more = $state(false);
	let error = $state('');
	let checks = $state.raw<Check[] | null>(null);
	let checking = $state(false);
	let asked = 0;

	async function read(before = 0) {
		const mine = ++asked;
		try {
			const r = await app.get(`/api/audit?${new URLSearchParams({ who, q: find.trim(), before: String(before) })}`);
			if (mine !== asked) return;
			entries = before ? [...(entries ?? []), ...r.entries] : r.entries;
			more = r.more;
			error = '';
		} catch (e) {
			error = (e as Error).message;
		}
	}
	$effect(() => {
		void who;
		void app.changes;
		if (!app.admin) return;
		const wait = setTimeout(read, find ? 250 : 0);
		return () => clearTimeout(wait);
	});

	async function check() {
		checking = true;
		error = '';
		try {
			checks = (await app.post('/api/audit/verify')).checks;
		} catch (e) {
			error = (e as Error).message;
		}
		checking = false;
	}
	const where = (e: Entry) => app.servers?.find((s) => s.name === e.server)?.label ?? (e.server || 'The panel');
	const bad = $derived(checks?.filter((c) => !c.ok) ?? []);
</script>

{#snippet verify()}<button class={['button', { wide: phone.current }]} disabled={checking} onclick={check}>{checking ? 'Checking…' : 'Check for tampering'}</button>{/snippet}

<Head title="Audit log">
	{#if app.admin && !phone.current}{@render verify()}{/if}
</Head>
{#if app.admin}
	{#if checks && bad.length === 0}
		<Banner tone="info" title="Nothing was changed">{checks.map((c) => `${c.name}: ${count(c.entries, 'entry', 'entries')}`).join('. ')}. Every entry fits the one before it.</Banner>
	{:else if checks}
		<Banner tone="error" title={checks[0].ok ? 'Not every log could be checked' : 'The audit log was changed'}>
			{bad.map((c) => `${c.name}: ${c.error}`).join('. ')}.
		</Banner>
	{/if}
	{#if !phone.current}
		<div class="tools">
			<div class="chips" role="group" aria-label="Whose entries">
				{#each chips as [key, name] (key)}<button class="chip" aria-pressed={who === key} onclick={() => (who = key)}>{name}</button>{/each}
			</div>
			<input class="field push" type="search" placeholder="Find an entry" aria-label="Find an entry" maxlength="200" bind:value={find} />
		</div>
	{/if}
	{#if error}<p class="help error" role="alert">{error}</p>{/if}
	<p class="small">What game admins did inside the game is in <a href="/audit/game">the game server’s own log</a>.</p>
	<section class="panel list" aria-label="Entries">
		{#if phone.current}
			<ul>
				{#each entries ?? [] as e (e.seq)}
					<li>
						<div><b>{e.text.startsWith('Announcement:') ? 'Announcement sent' : e.text}</b><p>{e.actor}, {where(e)}{#if outcome(e)}<em>{outcome(e)}</em>{/if}</p></div>
						<time datetime={e.at}>{brief(e.at, false)}</time>
					</li>
				{:else}<li>{entries ? 'Nothing fits' : 'Loading…'}</li>{/each}
			</ul>
		{:else}
			<table>
				<thead><tr><th class="a">Time</th><th class="b">Who</th><th class="c">What</th><th>Where</th></tr></thead>
				<tbody>
					{#each entries ?? [] as e (e.seq)}
						<tr>
							<td><time datetime={e.at}>{stamp(e.at)}</time></td>
							<td title={e.subject}>{e.actor}</td>
							<td class="what">{e.text}{#if e.result === 'ok' && e.detail && e.role !== 'agent'}<p>{e.detail}</p>{/if}{#if outcome(e)}<em>{outcome(e)}</em>{/if}</td>
							<td>{where(e)}</td>
						</tr>
					{:else}<tr><td colspan="4">{entries ? 'Nothing fits' : 'Loading…'}</td></tr>{/each}
				</tbody>
			</table>
		{/if}
	</section>
	{#if more}<button class="button" onclick={() => read(entries!.at(-1)!.seq)}>Show older entries</button>{/if}
	{#if phone.current}{@render verify()}{:else}<p class="small">An entry means that someone asked for it. If it failed, the entry says so.</p>{/if}
{:else}
	<p class="panel reading">Only an admin can see the audit log.</p>
{/if}

<style>
	.tools {
		display: flex;
		align-items: center;
		gap: 14px;
	}
	.tools .field {
		width: 280px;
		min-height: 42px;
	}
	.list {
		padding: 4px 20px 8px;
	}
	.a {
		width: 200px;
	}
	.b {
		width: 150px;
	}
	.c {
		width: 470px;
	}
	td:first-child {
		color: var(--aw-fg);
	}
	.what {
		padding: 8px;
		color: var(--aw-bright);
		overflow-wrap: anywhere;
	}
	.what p {
		color: var(--aw-fg);
		font: var(--aw-text-small);
	}
	em {
		display: block;
		font: var(--aw-text-small);
		color: var(--aw-warn);
	}
	.list + .button {
		align-self: flex-start;
	}
	li {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
		min-height: 66px;
		padding: 10px 0;
		border-top: 1px solid var(--aw-hair);
	}
	li b {
		font: var(--aw-text-data-strong);
		color: var(--aw-bright);
		overflow-wrap: anywhere;
	}
	li p {
		margin-top: 3px;
		font: var(--aw-text-small);
	}
	li time {
		font: var(--aw-text-label);
		white-space: nowrap;
	}
	@media (max-width: 999px) {
		.list {
			padding: 4px 16px;
		}
	}
</style>
