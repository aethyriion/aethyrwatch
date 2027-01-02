<script lang="ts">
	import { page } from '$app/state';
	import About from '#lib/About.svelte';
	import Alerts from '#lib/Alerts.svelte';
	import { answers, app } from '#lib/app.svelte.ts';
	import Banner from '#lib/Banner.svelte';
	import { count, words } from '#lib/format.ts';
	import Head from '#lib/Head.svelte';
	import { load } from '#lib/load.svelte.ts';
	import { phone } from '#lib/phone.ts';
	import { announce, chatWords, event, invite, limit, perCore } from '#lib/questions.ts';
	import type { Token } from '#lib/types.ts';

	interface Settings {
		code_set: boolean;
		block: string;
		stars: string;
		per_core: string;
		events: { name: string; available: boolean; active: boolean }[] | null;
	}
	const longest = 512; // characters in an announcement

	const id = $derived(page.params.id);
	const s = $derived(app.servers?.find((v) => v.id === id));
	const up = $derived(!!s && answers(s));
	const read = load<Settings>(() => (app.admin && up ? `/api/servers/${id}/settings` : null));
	const set = $derived(read.value);
	/** What the panel has of every server, also of one that never connected. */
	const all = load<{ tokens: Token[] }>(() => (app.admin ? '/api/tokens' : null));
	const about = $derived(all.value?.tokens.find((t) => t.id === id));
	const label = $derived(s?.label ?? about?.label);
	let code = $state('');
	let codeError = $state('');
	let places = $state<number | null>(null);
	let touched = $state(false);
	let text = $state('');

	$effect(() => {
		void id; // another server has another code
		code = codeError = '';
	});
	$effect(() => {
		if (!touched) places = s?.limit ?? null;
	});

	async function reveal() {
		codeError = '';
		if (code) {
			code = '';
			return;
		}
		try {
			code = (await app.post(`/api/servers/${id}/invite`)).code;
		} catch (e) {
			codeError = (e as Error).message;
		}
	}
	const off = $derived(!up || !set);
	const active = $derived(set?.events?.find((e) => e.active)?.name ?? 'off');
	const core = $derived(set?.per_core || '1');
	const length = $derived([...text].length);
</script>

{#if label}
	<Head title="Settings" trail={[{ name: 'Servers', href: '/' }, { name: label, href: `/servers/${id}` }]} />
{:else}
	<Head title={all.value || !app.admin ? 'No such server' : 'Settings'} trail={[{ name: 'Servers', href: '/' }]} />
{/if}
{#if app.admin}
	{#if phone.current && label}<p>Of {label} alone</p>{/if}
	{#if s && !up}<Alerts server={s} />{/if}
	{#if up && set && !set.code_set}
		<Banner tone="warning" title="No invite code is set">Nobody new can make an account by themselves. Set a code to open sign-ups.</Banner>
	{/if}
	{#each [read.error, all.error].filter(Boolean) as text (text)}<p class="help error" role="alert">{text}</p>{/each}
	{#if about && !s}
		<Banner tone="info" title={about.seen ? `${about.label} is gone` : `${about.label} has never connected`}>Its other settings show up here while its agent is connected.</Banner>
	{/if}
	<div class="columns">
		<div class="column">
			{#if s}
			<section class="panel one" aria-labelledby="joining">
				<h2 id="joining">Joining</h2>
				<div>
					<label class="label" for="code">Invite code</label>
					<div class="secret">
						<input id="code" class="field" readonly value={code || (set && !set.code_set ? 'Not set' : '••••••••••••')} aria-describedby="code-help" />
						{#if set?.code_set}<button class="button little" disabled={off} onclick={reveal}>{code ? 'Hide' : 'Reveal'}</button>{/if}
					</div>
					<p class="help" id="code-help">Hidden. Showing it is written in the audit log.</p>
					{#if codeError}<p class="help error" role="alert">{codeError}</p>{/if}
				</div>
				<button class={['button', { wide: phone.current }]} disabled={off} onclick={() => {
						code = '';
						invite(s);
					}}>{set && !set.code_set ? 'Set a code' : 'Replace the code'}</button>
				<form
					onsubmit={(e) => {
						e.preventDefault();
						touched = false;
						limit(s, places ?? 0);
					}}
				>
					<div>
						<label class="label" for="limit">Sign-in limit</label>
						<input id="limit" class="field" type="number" min="0" max="100000" required bind:value={places} oninput={() => (touched = true)} disabled={off} aria-describedby="limit-help" />
						<p class="help" id="limit-help">
							{#if up}{s.signed_in} signed in, {s.waiting} waiting.{/if}
							{#if !phone.current}Anyone above the limit waits in the login queue.{/if}
							0 means no limit.
						</p>
					</div>
					<button class={['button outline', { wide: phone.current }]} disabled={off || s.operation !== null}>Save limit</button>
				</form>
			</section>
			<section class="panel four" aria-labelledby="core">
				<h2 id="core">Matches per {phone.current ? '' : 'CPU '}core</h2>
				<div class="chips" role="group" aria-labelledby="core">
					{#each ['1', '1.25', '1.5', '1.75', '2'] as v (v)}
						<button class="chip" aria-pressed={!!set && core === v} disabled={off} onclick={() => core !== v && perCore(s, v)}>{v}</button>
					{/each}
				</div>
				<p class="small">More matches at once make skipped ticks likelier. The server still refuses a match when memory is short.</p>
			</section>
			{/if}
			{#if about}<div class="six">{#key id}<About server={about} />{/key}</div>{/if}
		</div>
		{#if s}
			<div class="column">
			<section class="panel two" aria-labelledby="announcement">
				<h2 id="announcement">Announcement</h2>
				<form
					onsubmit={(e) => {
						e.preventDefault();
						announce(s, text.trim(), () => (text = ''));
					}}
				>
					<textarea
						class="field"
						rows="3"
						aria-labelledby="announcement"
						aria-describedby="text-help"
						placeholder="What should they know?"
						bind:value={() => text, (v) => (text = v.replace(/[\r\n]+/g, ' '))}
						disabled={off}
					></textarea>
					<p class="help" id="text-help">{length} of {longest} characters. The game shows about the first 150, as a yellow line.</p>
					<button class={['button outline', { wide: phone.current }]} disabled={off || !text.trim() || length > longest}>Send to {count(s.players, 'player')}</button>
				</form>
			</section>
			<section class="panel three" aria-labelledby="event">
				<h2 id="event">Event</h2>
				<div class="chips" role="group" aria-labelledby="event">
					<button class="chip" aria-pressed={!!set && active === 'off'} disabled={off} onclick={() => active !== 'off' && event(s, 'off')}>Off</button>
					{#each (set?.events ?? []).filter((e) => e.available || e.active) as e (e.name)}
						<button class="chip" aria-pressed={e.active} disabled={off} onclick={() => !e.active && event(s, e.name)}>{e.name}</button>
					{/each}
				</div>
				<p class="small">Changes the lobby and event items for new accounts and all {s.accounts ?? ''} saved ones. The list comes from the server.</p>
			</section>
			<section class="panel five" aria-labelledby="words">
				<h2 id="words">Chat words</h2>
				{#each [['chat-block', 'Messages with these are not sent', set?.block], ['chat-stars', 'These are shown as stars', set?.stars]] as const as [action, label, value] (action)}
					<div>
						<span class="label" id={action}>{label}</span>
						<button class="field open" id="{action}-open" aria-labelledby="{action} {action}-open" disabled={off} onclick={() => chatWords(s, action, value ?? '')}>{value === undefined ? '–' : count(words(value), 'word')}</button>
					</div>
				{/each}
			</section>
			</div>
		{/if}
	</div>
{:else}
	<p class="panel reading">Only an admin can see the settings.</p>
{/if}

<style>
	.columns {
		display: grid;
		grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
		gap: 14px;
		align-items: start;
	}
	.column {
		display: flex;
		flex-direction: column;
		gap: 14px;
	}
	.panel {
		padding: 20px 22px 22px;
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: 16px;
	}
	.panel > :global(div),
	form,
	form > div {
		width: 100%;
	}
	form {
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: 18px;
	}
	form .help {
		margin-top: 8px;
	}
	.two form {
		gap: 14px;
	}
	.two .help {
		margin: 0;
	}
	.secret {
		position: relative;
	}
	.secret .field {
		padding-right: 100px;
	}
	.secret .button {
		position: absolute;
		right: 9px;
		top: 7px;
	}
	.open {
		text-align: left;
		cursor: pointer;
	}
	.field:disabled {
		color: var(--aw-dim);
	}
	@media (max-width: 999px) {
		.columns {
			display: flex;
			flex-direction: column;
			align-items: stretch;
		}
		.column {
			display: contents;
		}
		.two {
			order: 1;
		}
		.three {
			order: 2;
		}
		.four {
			order: 3;
		}
		.five {
			order: 4;
		}
		.six {
			order: 5;
		}
		.panel {
			padding: 16px;
			gap: 12px;
		}
	}
</style>
