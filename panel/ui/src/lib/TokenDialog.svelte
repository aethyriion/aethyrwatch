<script lang="ts">
	import { app, Failure } from '#lib/app.svelte.ts';
	import Modal from '#lib/Modal.svelte';
	import type { Token } from '#lib/types.ts';

	/** Makes the token of a new server, or a new token for old. */
	let { old = null, close: done }: { old?: Token | null; close: () => void } = $props();
	const id = $props.id();
	let name = $state('');
	let label = $state('');
	let temporary = $state(false);
	let made = $state('');
	let error = $state('');
	let busy = $state(false);
	let copied = $state(false);

	async function make(e: SubmitEvent) {
		e.preventDefault();
		busy = true;
		error = '';
		try {
			made = (old ? await app.post(`/api/tokens/${old.id}`) : await app.post('/api/tokens', { name, label: label.trim(), temporary })).token;
		} catch (e) {
			error = e instanceof Failure && e.unknown ? 'The answer got lost. If the server is in the list now, replace its token.' : (e as Error).message;
		}
		app.changes++;
		busy = false;
	}

	function close() {
		if (!busy) done(); // the token goes with the dialog: it is shown once
	}
</script>

<Modal title={old ? `Replace the token of ${old.label}?` : 'Add a server'} danger={!!old} {close}>
	{#if made}
		<div>
			<label class="label" for="{id}-token">Token for {old?.name ?? name}</label>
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
			<p class="help" role="status">It is shown this once: the panel keeps only a hash of it. Put it in the OTF workspace, not in a chat.</p>
		</div>
		<button class="button primary push" onclick={close}>I have it</button>
	{:else}
		<form onsubmit={make}>
			{#if old}
				<p class="reading">The old token stops working now. {old.connected ? `${old.label} is cut off from the panel until its agent has the new one. Players notice nothing.` : 'The agent connects with the new one.'}</p>
			{:else}
				<p class="reading">Make the token first, then the server in OTF. It shows up under Servers when its agent connects.</p>
				<div>
					<label class="label" for="{id}-name">Name in OTF</label>
					<input id="{id}-name" class="field" bind:value={name} required pattern="[a-z][a-z0-9\-]+" maxlength="31" placeholder="frankfurt" autocomplete="off" spellcheck="false" aria-describedby="{id}-name-help" />
					<p class="help" id="{id}-name-help">It stays as it is: the backups and the figures are filed under it.</p>
				</div>
				<div>
					<label class="label" for="{id}-label">Name that people see</label>
					<input id="{id}-label" class="field" bind:value={label} required maxlength="40" placeholder="Frankfurt" autocomplete="off" aria-describedby="{id}-label-help" />
					<p class="help" id="{id}-label-help">You can change it at any time.</p>
				</div>
				<label class="tick reading"><input type="checkbox" bind:checked={temporary} /><span>It is a test server, which comes and goes: no alerts, no updates and no players’ history</span></label>
			{/if}
			{#if error}<p class="help error" role="alert">{error}</p>{/if}
			<div class="buttons">
				<button type="button" class="button" onclick={close} disabled={busy}>Cancel</button>
				<button class="button {old ? 'danger' : 'primary'}" disabled={busy}>{old ? 'Replace token' : 'Make token'}</button>
			</div>
		</form>
	{/if}
</Modal>

<style>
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
</style>
