<script lang="ts">
	import { app, Failure } from '#lib/app.svelte.ts';
	import { ago } from '#lib/format.ts';
	import Modal from '#lib/Modal.svelte';

	interface Token {
		name: string;
		label: string;
		made: string;
		connected: boolean;
		seen: string | null;
		public: boolean;
	}
	const id = $props.id();
	let list = $state.raw<Token[]>([]);
	let error = $state('');
	/** The server that gets a token: a new one, or one whose token is replaced. */
	let open = $state.raw<{ old: Token | null } | null>(null);
	let name = $state('');
	let label = $state('');
	let made = $state('');
	let busy = $state(false);
	let copied = $state(false);

	async function read() {
		try {
			list = (await app.get('/api/tokens')).tokens;
		} catch (e) {
			error = (e as Error).message;
		}
	}
	read();

	async function show(t: Token, on: boolean) {
		error = '';
		try {
			await app.post(`/api/tokens/${t.name}/public`, { public: on });
		} catch (e) {
			error = (e as Error).message;
		}
		await read();
	}

	function begin(old: Token | null) {
		open = { old };
		name = old?.name ?? '';
		label = old?.label ?? '';
		made = error = '';
		copied = false;
	}

	async function make(e: SubmitEvent) {
		e.preventDefault();
		busy = true;
		error = '';
		try {
			const res = open?.old ? await app.post(`/api/tokens/${open.old.name}`) : await app.post('/api/tokens', { name, label });
			made = res.token;
			await read();
		} catch (e) {
			error = e instanceof Failure && e.unknown ? 'The answer got lost. If the server is in the list now, replace its token.' : (e as Error).message;
			await read();
		}
		busy = false;
	}

	function close() {
		if (busy) return;
		made = ''; // it is shown once
		open = null;
	}
</script>

<section class="panel" aria-labelledby="{id}-h">
	<h2 id="{id}-h">Agent tokens</h2>
	<ul>
		{#each list as t (t.name)}
			<li>
				<div><b>{t.label}</b><p>{t.name}, {t.connected ? 'connected' : t.seen ? `last seen ${ago(t.seen, app.now)}` : 'never connected'}, {t.public ? 'on the public page' : 'not on the public page'}</p></div>
				<button class="button little push" onclick={() => show(t, !t.public)}>{t.public ? 'Hide' : 'Show'}<span class="sr"> {t.label} on the public page</span></button>
				<button class="button little" onclick={() => begin(t)}>Replace<span class="sr"> the token of {t.label}</span></button>
			</li>
		{/each}
	</ul>
	{#if error && !open}<p class="help error" role="alert">{error}</p>{/if}
	<button class="button" onclick={() => begin(null)}>Add a server</button>
	<p class="small help">An agent proves with its token which server it is. Put it in the OTF workspace, not in a chat.</p>
</section>

{#if open}
	<Modal title={open.old ? `Replace the token of ${open.old.label}?` : 'Add a server'} danger={!!open.old} {close}>
		{#if made}
			<div>
				<label class="label" for="{id}-token">Token for {name}</label>
				<div class="copy">
					<input id="{id}-token" class="field" readonly value={made} onfocus={(e) => e.currentTarget.select()} />
					<button
						class="button"
						onclick={async () => {
							await navigator.clipboard.writeText(made);
							copied = true;
						}}>{copied ? 'Copied' : 'Copy'}</button
					>
				</div>
				<p class="help" role="status">It is shown this once: the panel keeps only a hash of it.</p>
			</div>
			<button class="button primary push" onclick={close}>I have it</button>
		{:else}
			<form onsubmit={make}>
				{#if open.old}
					<p class="reading">The old token stops working now. {open.old.connected ? `${open.old.label} is cut off from the panel until its agent has the new one. Players notice nothing.` : 'The agent connects with the new one.'}</p>
				{:else}
					<p class="reading">Make the token first, then the server in OTF. It shows up under Servers when its agent connects.</p>
					<div>
						<label class="label" for="{id}-name">Name in OTF</label>
						<input id="{id}-name" class="field" bind:value={name} required pattern="[a-z][a-z0-9\-]+" maxlength="31" placeholder="frankfurt" autocomplete="off" spellcheck="false" />
					</div>
					<div>
						<label class="label" for="{id}-label">Name that people see</label>
						<input id="{id}-label" class="field" bind:value={label} required maxlength="40" placeholder="Frankfurt" autocomplete="off" />
					</div>
				{/if}
				{#if error}<p class="help error" role="alert">{error}</p>{/if}
				<div class="buttons">
					<button type="button" class="button" onclick={close} disabled={busy}>Cancel</button>
					<button class="button {open.old ? 'danger' : 'primary'}" disabled={busy}>{open.old ? 'Replace token' : 'Make token'}</button>
				</div>
			</form>
		{/if}
	</Modal>
{/if}

<style>
	section {
		padding: 20px 22px;
	}
	ul {
		margin: 10px 0 14px;
	}
	li {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
		padding: 10px 0;
		border-top: 1px solid var(--aw-hair);
	}
	li b {
		font: var(--aw-text-data-strong);
		color: var(--aw-bright);
	}
	li p {
		font: var(--aw-text-small);
	}
	form {
		display: flex;
		flex-direction: column;
		gap: 20px;
	}
	.copy {
		display: flex;
		gap: 10px;
	}
	.buttons {
		display: flex;
		justify-content: flex-end;
		gap: 12px;
	}
	section .help {
		margin-top: 12px;
		font: var(--aw-text-reading-small);
	}
</style>
