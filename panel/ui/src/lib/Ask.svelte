<script lang="ts">
	import { app, type Question, type Values } from '#lib/app.svelte.ts';
	import Modal from '#lib/Modal.svelte';

	let { question: q }: { question: Question } = $props();
	const id = $props.id();
	const times = [
		['1 day', '1d'],
		['7 days', '7d'],
		['30 days', '30d']
	];

	// The dialog is made anew for each question.
	// svelte-ignore state_referenced_locally
	let v = $state<Values>({ text: q.text?.value ?? '', reason: '', until: '7d', name: '', password: '' });
	let other = $state(false);
	let busy = $state(false);
	let error = $state('');

	function close() {
		if (!busy) app.question = null;
	}

	async function send(e: SubmitEvent) {
		e.preventDefault();
		busy = true;
		error = '';
		try {
			await q.run(v);
			app.question = null;
		} catch (e) {
			error = (e as Error).message;
		} finally {
			busy = false;
		}
	}
</script>

<Modal title={q.title} danger={q.danger} {close}>
	<form onsubmit={send}>
		{#if q.body}<p class="reading">{q.body()}</p>{/if}
		{#if q.name}
			<div>
				<label class="label" for="{id}-name">{q.name}</label>
				<input id="{id}-name" class="field" bind:value={v.name} required autocomplete="off" spellcheck="false" aria-describedby="{id}-name-help" />
				<p class="help" id="{id}-name-help">{q.nameHelp}</p>
			</div>
		{/if}
		{#if q.password}
			<div>
				<label class="label" for="{id}-password">Password</label>
				<input id="{id}-password" class="field" type="password" bind:value={v.password} required minlength="8" autocomplete="new-password" aria-describedby="{id}-password-help" />
				<p class="help" id="{id}-password-help">At least 8 characters</p>
			</div>
		{/if}
		{#if q.text}
			<div>
				<label class="label" for="{id}-text">{q.text.label}</label>
				<textarea id="{id}-text" class="field" rows="6" bind:value={v.text} spellcheck="false" aria-describedby="{id}-text-help"></textarea>
				<p class="help" id="{id}-text-help">{q.text.help}</p>
			</div>
		{/if}
		{#if q.until}
			<div role="group" aria-labelledby="{id}-until">
				<span class="label" id="{id}-until">For how long</span>
				<div class="chips">
					{#each times as [name, value] (value)}
						<button
							type="button"
							class="chip"
							aria-pressed={!other && v.until === value}
							onclick={() => {
								other = false;
								v.until = value;
							}}>{name}</button
						>
					{/each}
					<button
						type="button"
						class="chip"
						aria-pressed={other}
						onclick={() => {
							other = true;
							v.until = '';
						}}>Other</button
					>
				</div>
				{#if other}
					<input class="field other" aria-label="Time" placeholder="12h" bind:value={v.until} required autocomplete="off" aria-describedby="{id}-until-help" />
					<p class="help" id="{id}-until-help">Days, hours or minutes: 3d, 12h, 90m</p>
				{/if}
			</div>
		{/if}
		{#if q.reason}
			<div>
				<label class="label" for="{id}-reason">Reason</label>
				<input id="{id}-reason" class="field" bind:value={v.reason} maxlength="500" autocomplete="off" aria-describedby="{id}-reason-help" />
				<p class="help" id="{id}-reason-help">{q.reason}</p>
			</div>
		{/if}
		{#if error}<p class="help error" role="alert">{error}</p>{/if}
		<div class="buttons">
			{#if q.other}<button type="button" class="link" disabled={busy} onclick={q.other.run}>{q.other.button}</button>{/if}
			<button type="button" class="button push" onclick={close} disabled={busy}>Cancel</button>
			<button class="button {q.danger ? 'danger' : 'primary'}" disabled={busy}>{busy ? 'Wait…' : q.button}</button>
		</div>
	</form>
</Modal>

<style>
	form {
		display: flex;
		flex-direction: column;
		gap: 20px;
	}
	.help {
		margin-bottom: 0;
	}
	.other {
		margin-top: 12px;
	}
	.buttons {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: 12px;
	}
	.link {
		padding: 10px 0;
		border: 0;
		background: none;
		cursor: pointer;
		text-decoration: underline;
		text-underline-offset: 3px;
		font: var(--aw-text-label);
	}
	.link:hover {
		color: var(--aw-bright);
	}
</style>
