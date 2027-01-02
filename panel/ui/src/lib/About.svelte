<script lang="ts">
	import { app } from '#lib/app.svelte.ts';
	import { ago, date } from '#lib/format.ts';
	import { phone } from '#lib/phone.ts';
	import { test } from '#lib/questions.ts';
	import TokenDialog from '#lib/TokenDialog.svelte';
	import type { Token } from '#lib/types.ts';

	/** What the panel itself knows of a server. All of it works while the server is offline, too. */
	let { server: t }: { server: Token } = $props();
	let typed = $state<string | null>(null);
	let error = $state('');
	let busy = $state(false);
	let replacing = $state(false);
	const label = $derived(typed ?? t.label);

	async function change(body: { label: string } | { public: boolean }) {
		error = '';
		busy = true;
		try {
			await app.post(`/api/tokens/${t.id}/details`, body);
			if ('label' in body) {
				typed = null;
				app.toast('good', `It is called ${body.label} now`, 'Its address in the panel stays the same.');
			}
		} catch (e) {
			error = (e as Error).message;
		}
		app.changes++;
		busy = false;
	}
</script>

<section class="panel" aria-labelledby="about">
	<h2 id="about">This server</h2>
	<form
		onsubmit={(e) => {
			e.preventDefault();
			change({ label: label.trim() });
		}}
	>
		<div>
			<label class="label" for="label">Name that people see</label>
			<input id="label" class="field" required maxlength="40" autocomplete="off" bind:value={() => label, (v) => (typed = v)} aria-describedby="label-help" />
			<p class="help" id="label-help">OTF, the backups and the figures go on calling it {t.name}.</p>
		</div>
		<button class={['button outline', { wide: phone.current }]} disabled={busy || !label.trim() || label.trim() === t.label}>Save name</button>
	</form>
	<ul>
		<li>
			<div><b>Public page</b><p>{t.public ? 'Everybody sees whether it runs and how many play' : 'Not on the public page'}</p></div>
			<button class="button little" disabled={busy} onclick={() => change({ public: !t.public })}>{t.public ? 'Hide' : 'Show'}<span class="sr"> {t.label} on the public page</span></button>
		</li>
		<li>
			<div><b>Test server</b><p>{t.temporary ? 'Yes: no alerts, no updates and no players’ history' : 'No'}</p></div>
			<button class="button little" disabled={busy} onclick={() => test(t)}>Change<span class="sr"> whether {t.label} is a test server</span></button>
		</li>
		<li>
			<div><b>Agent token</b><p>Made {date(t.made)}, {t.connected ? 'connected' : t.seen ? `last seen ${ago(t.seen, app.now)}` : 'never connected'}</p></div>
			<button class="button little" onclick={() => (replacing = true)}>Replace<span class="sr"> the token of {t.label}</span></button>
		</li>
	</ul>
	{#if error}<p class="help error" role="alert">{error}</p>{/if}
</section>
{#if replacing}<TokenDialog old={t} close={() => (replacing = false)} />{/if}

<style>
	section {
		display: flex;
		flex-direction: column;
		gap: 18px;
		width: 100%;
		padding: 20px 22px;
	}
	form {
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: 18px;
	}
	form > div {
		width: 100%;
	}
	li {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
		padding: 10px 0;
		border-top: 1px solid var(--aw-hair);
	}
	li:last-child {
		padding-bottom: 0;
	}
	li b {
		font: var(--aw-text-data-strong);
		color: var(--aw-bright);
	}
	li p {
		font: var(--aw-text-small);
	}
	@media (max-width: 999px) {
		section {
			padding: 16px;
		}
	}
</style>
