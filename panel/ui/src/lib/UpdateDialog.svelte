<script lang="ts">
	import { app, Failure } from '#lib/app.svelte.ts';
	import { megabytes } from '#lib/format.ts';
	import Modal from '#lib/Modal.svelte';
	import { update } from '#lib/questions.ts';
	import type { Server } from '#lib/types.ts';

	let { server }: { server: Server } = $props();
	const u = $derived(server.update);
	const blocked = $derived(!!u && (!u.usable || u.blocked !== ''));
	let told = $state(false);
	let busy = $state(false);
	let error = $state('');

	const close = () => (app.updating = '');

	const launcher = $derived(
		{
			keep: ['good', 'Players keep their launcher', 'Only the last number of the version changes. Test one sign-in with the current launcher first.'],
			warn: ['warning', 'Players’ launchers will show a version warning', 'They can still sign in. Test one sign-in with the current launcher first.'],
			try: ['warning', 'Try the current launcher first', 'The sign-in code changed. The panel cannot tell whether the players’ launcher still works.'],
			new: ['warning', 'Players need a new launcher too', 'After this update, players with the old launcher may not get in. The panel cannot see which launcher they have.']
		}[u?.launcher ?? 'keep']
	);

	async function look() {
		busy = true;
		error = '';
		try {
			await app.post('/api/images/look');
		} catch (e) {
			error = e instanceof Failure ? e.message : 'That did not work.';
		}
		busy = false;
	}
</script>

{#snippet card(name: string, version: string, id: string, isNew: boolean)}
	<div class={['card', { new: isNew }]}>
		<span>{name}</span>
		<b>{version || id}</b>
		<span>{id}</span>
	</div>
{/snippet}

{#if u}
	<Modal title={blocked ? 'Update blocked' : 'Update ready'} danger={blocked} {close}>
		<div class="cards">
			{@render card('Running', u.old_version, u.old_id, false)}
			<svg width="14" height="12" viewBox="0 0 14 12" fill="none" stroke="currentColor" stroke-width="2" aria-label="to" role="img"><path d="M1 6h11M7.5 1.5 12 6L7.5 10.5" /></svg>
			{@render card('New', u.version, u.id, !blocked)}
		</div>
		{#if u.usable}
			<div>
				<h3>What changed</h3>
				{#if u.same}
					<p class="reading">Only how we pack the server. OpenWatch is the same version.</p>
				{:else}
					{#if u.skipped}<p class="small gap">This list begins at {u.skipped}. What changed between {u.old_version || 'the running version'} and that is not in it.</p>{/if}
					<ul>
						{#each u.changes as c (c.key + c.what)}
							<li class="reading">{c.what}{#if c.detail}: {c.detail}{:else if c.result === 'unknown'}: could not tell{/if}</li>
						{:else}
							<li class="reading">Nothing that the panel checks: sign-in, data pack, ports, settings and admin acts are as before.</li>
						{/each}
					</ul>
				{/if}
			</div>
		{/if}
		{#if !u.usable}
			<div class="notice error">
				<h3>This version cannot be installed from here</h3>
				<p class="small">It does not say what it changes, or in a way that this panel cannot read. Nothing has changed on the server.</p>
			</div>
		{:else if u.blocked}
			<div class="notice error">
				<h3>This version needs a new data pack first</h3>
				<p class="small">{u.blocked} Build the new pack and apply it in OTF, then check again. Nothing has changed on the server.</p>
			</div>
			<dl>
				<div><dt>Pack on the server</dt><dd>{u.old_pack || 'not known'}</dd></div>
				<div><dt>Pack it needs</dt><dd>{u.pack || 'not made yet'}</dd></div>
			</dl>
		{:else}
			{#if u.failed}
				<div class="notice error">
					<h3>This version failed on {server.label} before</h3>
					<p class="small">The server did not run after the update, and going back failed too. Install it again only when you know why.</p>
				</div>
			{/if}
			<div class="notice {launcher[0]}">
				<h3>{launcher[1]}</h3>
				<p class="small">{launcher[2]}</p>
			</div>
			{#if u.new_pack}
				<p class="small">{server.label} downloads a new data pack first, about 700 MB. Players notice nothing while it does{u.size ? `, nor during the ${megabytes(u.size)} of the version itself` : ''}.</p>
			{/if}
			{#if u.launcher === 'new'}
				<label class="tick reading"><input type="checkbox" bind:checked={told} /><span>The launcher for {u.version} is out, and players were told.</span></label>
			{/if}
		{/if}
		{#if error}<p class="help error" role="alert">{error}</p>{/if}
		<div class="buttons">
			{#if blocked}
				<button class="button" onclick={close}>Close</button>
				<button class="button outline" onclick={look} disabled={busy}>{busy ? 'Checking…' : 'Check again'}</button>
			{:else}
				<button class="button" onclick={close}>Not now</button>
				<button
					class="button primary"
					disabled={u.launcher === 'new' && !told}
					onclick={() => {
						update(server, told);
						close();
					}}>Continue</button
				>
			{/if}
		</div>
	</Modal>
{/if}

<style>
	.cards {
		display: flex;
		align-items: center;
		gap: 17px;
	}
	.card {
		flex: 1;
		min-width: 0;
		padding: 10px 14px;
		border-radius: 12px;
		background: var(--aw-raise);
		color: var(--aw-bright);
		font: var(--aw-text-small);
	}
	.card.new {
		background: rgb(65 28 56);
	}
	.card span {
		display: block;
	}
	b {
		display: block;
		margin: 3px 0;
		font: var(--aw-text-value);
		letter-spacing: -0.02em;
	}
	h3 {
		font: var(--aw-text-label);
		margin-bottom: 6px;
	}
	.gap {
		margin-bottom: 8px;
	}
	li {
		position: relative;
		padding: 3px 0 3px 21px;
		color: var(--aw-bright);
		overflow-wrap: anywhere;
	}
	li::before {
		content: '';
		position: absolute;
		left: 3px;
		top: 13px;
		width: 4px;
		height: 4px;
		border-radius: 50%;
		background: var(--aw-magenta);
	}
	.notice {
		position: relative;
		padding: 12px 14px 12px 34px;
		border-radius: 12px;
	}
	.notice h3 {
		font: var(--aw-text-data-strong);
		color: var(--tone);
		margin-bottom: 4px;
	}
	.notice::before {
		content: '';
		position: absolute;
		left: 14px;
		top: 18px;
		width: 8px;
		height: 8px;
		border-radius: 50%;
		background: var(--tone);
	}
	.notice p {
		color: var(--aw-bright);
	}
	.good {
		--tone: var(--aw-ok);
		background: var(--aw-ok-tint);
	}
	.warning {
		--tone: var(--aw-warn);
		background: var(--aw-warn-tint);
	}
	.error.notice {
		--tone: #ff7d88;
		background: var(--aw-err-tint);
	}
	dl div {
		display: flex;
		justify-content: space-between;
		gap: 12px;
		padding: 4px 0;
		font: var(--aw-text-label);
	}
	dd {
		color: var(--aw-bright);
		font-weight: 600;
	}
	.tick {
		display: flex;
		align-items: flex-start;
		gap: 12px;
		color: var(--aw-bright);
		cursor: pointer;
	}
	.tick input {
		flex: none;
		width: 24px;
		height: 24px;
		margin: 0;
		appearance: none;
		border: 1.5px solid var(--aw-dim);
		border-radius: 6px;
		background: var(--aw-field) center / 22px no-repeat;
		cursor: pointer;
	}
	.tick input:checked {
		border-color: var(--aw-magenta);
		background-color: var(--aw-magenta);
		background-image: url('./art/tick.svg');
	}
	.buttons {
		display: flex;
		justify-content: flex-end;
		gap: 12px;
	}
</style>
