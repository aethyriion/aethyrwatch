<script lang="ts">
	import Alerts from '#lib/Alerts.svelte';
	import { answers, app } from '#lib/app.svelte.ts';
	import Head from '#lib/Head.svelte';
	import { count } from '#lib/format.ts';
	import { load } from '#lib/load.svelte.ts';
	import Modal from '#lib/Modal.svelte';
	import { phone } from '#lib/phone.ts';
	import { has, states, where } from '#lib/players.ts';
	import { ban, kick, silence, suspend } from '#lib/questions.ts';
	import type { Player, Server } from '#lib/types.ts';

	const step = 50;
	const actions = [
		['Kick', kick],
		['Silence', silence],
		['Suspend', suspend],
		['Ban', ban]
	] as const;

	const s = $derived(app.server);
	const all = $derived(s && answers(s) ? (s.player_list ?? []) : []);
	const chips = $derived(
		[
			{ key: 'all', name: 'All', short: 'All', of: () => true },
			{ key: 'match', name: 'In a match', short: 'Playing', of: (p: Player) => p.state === 'match' },
			{ key: 'queue', name: 'Searching', short: '', of: (p: Player) => p.state === 'queue' },
			{ key: 'menu', name: 'In the menu', short: '', of: (p: Player) => p.state === 'menu' },
			{ key: 'suspect', name: 'Likely cheaters', short: 'Cheaters?', of: (p: Player) => !!p.suspect }
		].filter((c) => !phone.current || c.short)
	);
	let chip = $state('all');
	let find = $state('');
	let shown = $state(step);
	let chosen = $state.raw<Player | null>(null);

	const fits = $derived(all.filter((p) => (chips.find((c) => c.key === chip) ?? chips[0]).of(p) && has(find, p.name, p.account)));

	type Suspect = { name: string; strong: boolean; signs: string[] | null; matches: number; range: number; banned: boolean; in_lobby: boolean };
	const suspects = load<{ suspects: Suspect[] | null }>(() => (chip === 'suspect' && s && answers(s) ? `/api/servers/${s.name}/suspects` : null));

	function act(run: (s: Server, account: string) => void, p: Player) {
		chosen = null;
		run(s!, p.account);
	}
</script>

<Head title="Players" choose />
{#if s}
	{#if !answers(s)}<Alerts server={s} />{/if}
	<div class="tools">
		<div class="chips" role="group" aria-label="Which players">
			{#each chips as c (c.key)}
				<button class="chip" aria-pressed={chip === c.key} onclick={() => (chip = c.key)}>{phone.current ? c.short : c.name}&nbsp;{answers(s) ? all.filter(c.of).length : '?'}</button>
			{/each}
		</div>
		{#if !phone.current}<input class="field push" type="search" placeholder="Find a player" aria-label="Find a player" bind:value={find} />{/if}
	</div>
	<section class="panel list" aria-label="Players of {s.label}">
		{#if phone.current}
			<ul>
				{#each fits.slice(0, shown) as p (p.account)}
					<li>
						<div><b>{p.name}</b><p>{states[p.state]}{where(s, p) ? `, ${where(s, p)}` : ''}</p></div>
						<button onclick={() => (chosen = p)}>Actions<span class="sr"> for {p.name}</span></button>
					</li>
				{:else}<li>{answers(s) ? 'Nobody fits' : 'Not known now'}</li>{/each}
			</ul>
		{:else}
			<table>
				<thead><tr><th class="player">Player</th><th class="account">Account</th><th class="state">State</th><th>Match</th><th><span class="sr">Actions</span></th></tr></thead>
				<tbody>
					{#each fits.slice(0, shown) as p (p.account)}
						<tr>
							<td>{p.name}</td>
							<td>{p.account}</td>
							<td>{states[p.state]}</td>
							<td>{where(s, p) || '–'}</td>
							<td>
								<div class="row">
									{#each actions as [name, run] (name)}<button class={['button little', { danger: name === 'Ban' }]} onclick={() => run(s, p.account)}>{name}<span class="sr"> {p.name}</span></button>{/each}
								</div>
							</td>
						</tr>
					{:else}<tr><td colspan="5">{!answers(s) ? 'Not known now' : all.length ? 'Nobody fits' : 'Nobody is online'}</td></tr>{/each}
				</tbody>
			</table>
		{/if}
	</section>
	<p class="foot">
		<span>{Math.min(shown, fits.length)} of {all.length} shown</span>
		{#if fits.length > shown}<button class="button little" onclick={() => (shown += step)}>Show more</button>{/if}
	</p>
{/if}

{#if s && chip === 'suspect'}
	<section class="panel signs" aria-labelledby="signs">
		<h2 id="signs">Why they look like cheaters</h2>
		<p class="help">Signs in how they aim, not proof. Nobody is banned because of it. Players who are not connected are here too.</p>
		{#if suspects.error}<p class="help error" role="alert">{suspects.error}</p>{/if}
		{#each suspects.value?.suspects ?? [] as v (v.name)}
			<div>
				<h3>{v.name}{v.strong ? ', strong signs' : ''}{v.banned ? ', banned' : ''}</h3>
				<p>{v.signs?.length ? `Signs: ${v.signs.join(', ')}` : 'The server names no sign'}. Seen in {count(v.matches, 'match', 'matches')}{v.range ? ` and ${v.range} on the Practice Range` : ''}.</p>
			</div>
		{:else}{#if suspects.value}<p>The server suspects nobody.</p>{/if}{/each}
	</section>
{/if}

{#if chosen && s}
	<Modal title={chosen.name} kind="sheet" close={() => (chosen = null)}>
		<p class="reading">Account {chosen.account}. {chosen.state === 'match' ? `In ${where(s, chosen) || 'a match'}` : states[chosen.state]}.</p>
		{#each actions as [name, run] (name)}<button class={['button wide', { danger: name === 'Ban' }]} onclick={() => act(run, chosen!)}>{name}</button>{/each}
		<button class="button wide" onclick={() => (chosen = null)}>Close</button>
	</Modal>
{/if}

<style>
	.signs {
		display: grid;
		gap: 14px;
		padding: 20px;
	}
	.signs .help {
		margin: 0;
	}
	h3 {
		font: var(--aw-text-data-strong);
		color: var(--aw-bright);
	}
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
	.player {
		width: 230px;
	}
	.account {
		width: 170px;
	}
	.state {
		width: 160px;
	}
	.foot {
		display: flex;
		align-items: center;
		gap: 14px;
		font: var(--aw-text-label);
	}
	ul b {
		font: var(--aw-text-data-strong);
		color: var(--aw-bright);
	}
	li {
		display: flex;
		align-items: center;
		justify-content: space-between;
		height: 66px;
		border-top: 1px solid var(--aw-hair);
	}
	li p {
		margin-top: 3px;
		font: var(--aw-text-small);
	}
	li button {
		align-self: stretch;
		padding: 0 0 0 20px;
		border: 0;
		background: none;
		font: var(--aw-text-label);
	}
	@media (max-width: 1199px) {
		.tools {
			flex-wrap: wrap;
		}
	}
	@media (max-width: 999px) {
		.list {
			padding: 4px 16px;
		}
	}
</style>
