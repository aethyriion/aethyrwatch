<script lang="ts">
	import Alerts from '#lib/Alerts.svelte';
	import { answers, app } from '#lib/app.svelte.ts';
	import Badge from '#lib/Badge.svelte';
	import { date } from '#lib/format.ts';
	import EditProfile from '#lib/EditProfile.svelte';
	import Head from '#lib/Head.svelte';
	import Modal from '#lib/Modal.svelte';
	import PlayerTools from '#lib/PlayerTools.svelte';
	import { phone } from '#lib/phone.ts';
	import { alike, byName, has } from '#lib/players.ts';
	import { ban, create, gameAdmin, lift, password, remove, rename, silence, suspend, unsilence } from '#lib/questions.ts';
	import type { Account, Server } from '#lib/types.ts';

	const step = 50;
	const s = $derived(app.server);
	const up = $derived(!!s && answers(s));
	// The server is a new object with every live message. Its name is not, so what depends on the name is not read again each time.
	const name = $derived(s?.name);
	let list = $state.raw<Account[] | null>(null);
	let error = $state('');
	let chip = $state('all');
	let find = $state('');
	let shown = $state(step);
	let chosen = $state('');
	let editing = $state(false);
	let more = $state(false);

	$effect(() => {
		void app.changes;
		if (!name || !up) return;
		const asked = name;
		app.get(`/api/servers/${asked}/accounts`).then(
			(r) => {
				if (name !== asked) return;
				list = (r.accounts ?? []).sort(byName);
				error = '';
			},
			(e) => (error = e.message)
		);
	});

	const edit = 'Edit profile';
	const suspended = (a: Account) => !!a.suspended_until && new Date(a.suspended_until).getTime() > app.now;
	const chips = [
		{ key: 'all', name: 'All', of: () => true },
		{ key: 'suspended', name: 'Suspended', of: suspended },
		{ key: 'banned', name: 'Banned', of: (a: Account) => a.banned },
		{ key: 'admins', name: 'Game admins', of: (a: Account) => a.admin }
	];
	const fits = $derived((list ?? []).filter((a) => chips.find((c) => c.key === chip)!.of(a) && has(find, a.name)));
	const account = $derived(list?.find((a) => a.name === chosen));
	const names = $derived((list ?? []).map((a) => a.name));
	const same = (a: Account) => alike(a.name, names).join(' and ');

	const status = (a: Account) => (a.banned ? 'Banned' : suspended(a) ? `Suspended until ${date(a.suspended_until!)}` : 'Fine');
	const line = (a: Account) => (a.banned || suspended(a) ? status(a) : a.admin ? 'Game admin' : a.in_lobby ? 'In the lobby' : 'Fine');
</script>

{#snippet make()}{#if s && app.admin}<button class={['button outline', { wide: phone.current }]} disabled={!up} onclick={() => create(s)}>Create account</button>{/if}{/snippet}

<Head title="Accounts" choose>
	{#if !phone.current}{@render make()}{/if}
</Head>
{#if s}
	{#if !up}<Alerts server={s} />{/if}
	{#if phone.current}
		<label><span class="label">Find an account</span><input class="field" type="search" placeholder="Name" bind:value={find} /></label>
	{:else}
		<div class="tools">
			<div class="chips" role="group" aria-label="Which accounts">
				{#each chips as c (c.key)}<button class="chip" aria-pressed={chip === c.key} onclick={() => (chip = c.key)}>{c.name}&nbsp;{list ? list.filter(c.of).length : '?'}</button>{/each}
			</div>
			<input class="field push" type="search" placeholder="Find an account" aria-label="Find an account" bind:value={find} />
		</div>
	{/if}
	{#if error}<p class="help error" role="alert">{error}</p>{/if}
	<section class="panel list" aria-label="Accounts on {s.label}">
		{#if phone.current}
			<ul>
				{#each fits.slice(0, shown) as a (a.name)}
					<li><div><b>{a.name}</b><p>{line(a)}{#if same(a)}. Same player as {same(a)}{/if}</p></div><button onclick={() => (chosen = a.name)}>Manage<span class="sr"> {a.name}</span></button></li>
				{:else}<li>{list ? 'No account fits' : up ? 'Loading…' : 'Not known now'}</li>{/each}
			</ul>
		{:else}
			<table>
				<thead><tr><th class="a">Account</th><th class="b">Status</th><th class="c">In lobby</th><th>Game admin</th><th><span class="sr">Actions</span></th></tr></thead>
				<tbody>
					{#each fits.slice(0, shown) as a (a.name)}
						<tr>
							<td>{a.name}{#if same(a)}<span class="same">Same player as {same(a)}</span>{/if}</td>
							<td>{status(a)}</td>
							<td>{a.in_lobby ? 'Yes' : 'No'}</td>
							<td>{a.admin ? 'Yes' : 'No'}</td>
							<td><div class="row"><button class="button little" onclick={() => (chosen = a.name)}>Manage<span class="sr"> {a.name}</span></button></div></td>
						</tr>
					{:else}<tr><td colspan="5">{list ? 'No account fits' : up ? 'Loading…' : 'Not known now'}</td></tr>{/each}
				</tbody>
			</table>
		{/if}
	</section>
	{#if list}
		<p class="foot">
			<span>{Math.min(shown, fits.length)} of {list.length} shown</span>
			{#if fits.length > shown}<button class="button little" onclick={() => (shown += step)}>Show more</button>{/if}
		</p>
	{/if}
	{#if phone.current}{@render make()}{/if}
{/if}

{#snippet item(title: string, text: string, button: string, run: () => void, danger = false)}
	<div class="item">
		<div><h3>{title}</h3><p class="small">{text}</p></div>
		<button class={['button little', { danger }]} disabled={title === edit && !s?.profiles} onclick={run} aria-label={button === 'Set' ? title : undefined}>{button}</button>
	</div>
{/snippet}

{#snippet drawer(s: Server, a: Account)}
	<Modal title={a.name} kind="drawer" close={() => (chosen = '')}>
		<button class="button little close" onclick={() => (chosen = '')}>Close</button>
		<div class="row">
			<Badge tone={a.banned ? 'error' : suspended(a) ? 'warning' : 'good'}>{status(a)}</Badge>
			{#if a.admin}<Badge>Game admin</Badge>{/if}
			{#if a.in_lobby}<Badge>In the lobby</Badge>{/if}
		</div>
		{#if same(a)}
			<p class="reading">
				{same(a)} differs only in capitals. The server keeps two sign-ins for one player. A new password, “Lift” and “Delete account” change <b>{a.name}</b> alone. A ban, a suspension, game admin rights, a silence, a new name and a kick count for the player, whichever of the two they use.
			</p>
		{/if}
		{#if (a.banned || suspended(a)) && a.reason}<p class="reading">Reason: {a.reason.replace(/\.$/, '')}. The player does not see it.</p>{/if}
		{#if a.banned || suspended(a)}<button class="button outline wide" onclick={() => lift(s, a)}>Lift {a.banned ? 'ban' : 'suspension'}</button>{/if}
		<div class="items">
			{#if app.admin}
				{@render item(edit, s.profiles ? 'Level, currency, loot boxes, rank, cosmetics and event.' : 'This server’s agent is too old for it. It comes with the server’s next new machine.', 'Edit', () => (editing = true))}
				{#if app.me?.metrics}
					<div class="item">
						<div><h3>Stats</h3><p class="small">Level, rank, matches and play times over time.</p></div>
						<a class="button little" href="{app.me.metrics}/d/player?var-server={encodeURIComponent(s.name)}&var-player={encodeURIComponent(a.name)}" target="_blank" rel="noopener">Open<span class="sr"> the stats of {a.name} in a new tab</span></a>
					</div>
				{/if}
				{@render item('Set a new password', 'Signs them out if they are playing. The password is shown to nobody afterwards.', 'Set', () => password(s, a.name))}
				{@render item('Rename', 'Changes the name other players see.', 'Rename', () => rename(s, a.name))}
				{@render item(a.admin ? 'Take game admin rights' : 'Make game admin', a.admin ? 'Takes the admin chat commands inside the game away.' : 'Gives them the admin chat commands inside the game.', 'Set', () => gameAdmin(s, a))}
			{/if}
			{@render item('More', app.admin ? 'Messages, letters, single items, challenges, starting a map.' : 'Messages, letters and avoided teammates.', 'Open', () => (more = true))}
			{@render item('Silence', 'Takes chat and team voice away for a time.', 'Silence', () => silence(s, a.name))}
			{@render item('Lift a silence', 'The server does not tell the panel who is silenced.', 'Lift', () => unsilence(s, a.name))}
			{#if !a.banned && !suspended(a)}{@render item('Suspend', 'Keeps them out for a time.', 'Suspend', () => suspend(s, a.name))}{/if}
			{#if !a.banned}{@render item('Ban', 'Until someone lifts it.', 'Ban', () => ban(s, a.name), true)}{/if}
		</div>
		{#if app.admin}
			<div class="bottom">
				{#if s.operation}<p class="help" id="no-delete">No account can be deleted while {s.operation.kind === 'update' ? 'an update' : 'a restart'} is running.</p>{/if}
				<button class="button danger wide" disabled={!!s.operation} aria-describedby={s.operation ? 'no-delete' : undefined} onclick={() => remove(s, a.name, alike(a.name, names), () => (chosen = ''))}>Delete account</button>
			</div>
		{/if}
	</Modal>
{/snippet}
{#if account && s}{@render drawer(s, account)}{/if}
{#if account && s && app.admin && editing}{#key account.name}<EditProfile server={s} account={account.name} close={() => (editing = false)} />{/key}{/if}
{#if account && s && more}{#key account.name}<PlayerTools server={s} {account} close={() => (more = false)} />{/key}{/if}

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
		width: 220px;
	}
	.b {
		width: 330px;
	}
	.c {
		width: 150px;
	}
	.foot {
		display: flex;
		align-items: center;
		gap: 14px;
		font: var(--aw-text-label);
	}
	.close {
		position: absolute;
		top: 26px;
		right: 24px;
	}
	.item {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 16px;
		padding: 15px 0 18px;
		border-top: 1px solid var(--aw-hair);
	}
	h3 {
		font: var(--aw-text-data-strong);
		color: var(--aw-bright);
	}
	.bottom {
		display: grid;
		gap: 8px;
		margin-top: auto;
	}
	.same {
		display: block;
		font: var(--aw-text-small);
	}
	li b {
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
	@media (max-width: 1099px) {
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
