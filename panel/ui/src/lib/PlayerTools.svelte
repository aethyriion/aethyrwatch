<script lang="ts">
	import { app } from '#lib/app.svelte.ts';
	import { date } from '#lib/format.ts';
	import { load } from '#lib/load.svelte.ts';
	import Modal from '#lib/Modal.svelte';
	import { phone } from '#lib/phone.ts';
	import { banAddresses, testBan } from '#lib/questions.ts';
	import type { Account, Server } from '#lib/types.ts';

	/** What staff can do for one player, beside sanctions and the profile. */
	let { server: s, account: a, close }: { server: Server; account: Account; close: () => void } = $props();
	const id = $props.id();
	const letters = [
		['chat', 'Warning: abusive chat'],
		['sabotage', 'Warning: inactivity or sabotage'],
		['avoid', 'Warning: many players avoid them'],
		['thanks', 'Thanks: a player they reported was punished'],
		['thanks-several', 'Thanks: several players were punished'],
		['thanks-cheating', 'Thanks: a cheater they reported was punished']
	];
	const kinds: Record<string, string> = {
		skin: 'Skins',
		'weapon-skin': 'Weapon skins',
		'highlight-intro': 'Highlight intros',
		'victory-pose': 'Victory poses',
		emote: 'Emotes',
		'voice-line': 'Voice lines',
		spray: 'Sprays',
		icon: 'Icons',
		frame: 'Frames'
	};
	type Avoid = { name: string; until: number };
	type Options = { challenges: { name: string; title: string }[] | null; maps: { guid: string; name: string; modes: { mode: string; name: string }[] }[] | null };
	type Item = { guid: string; name: string; rarity: string; owned: boolean; kind: string };

	const at = $derived(`/api/servers/${s.name}`);
	const rules = $derived(!!app.admin && !!s.game);
	const avoids = load<{ avoids: Avoid[] | null; avoided_by: Avoid[] | null }>(() => `${at}/accounts/${encodeURIComponent(a.name)}/avoids`);
	const options = load<Options>(() => (rules ? `${at}/player-options` : null));
	const profile = load<{ heroes: { id: string; name: string }[] | null }>(() => (rules ? `${at}/accounts/${encodeURIComponent(a.name)}/profile` : null));
	let hero = $state('');
	let kind = $state('skin');
	const items = load<{ items: Item[] }>(() => (rules && hero ? `${at}/accounts/${encodeURIComponent(a.name)}/items/${encodeURIComponent(hero)}?kind=${kind}` : null));

	let text = $state('');
	let how = $state('notice');
	let letter = $state('chat');
	let challenge = $state('');
	let side = $state('');
	let map = $state('practice');
	let mode = $state('');
	let address = $state('');
	let busy = $state('');
	let wrong = $state({ part: '', text: '' });

	const modes = $derived(options.value?.maps?.find((m) => m.guid === map)?.modes ?? []);

	async function send(part: string, action: string, body: object, title: string, note: string) {
		busy = part;
		wrong = { part: '', text: '' };
		try {
			if (!(await app.act(s, action, { name: a.name, ...body }, `something was being changed for ${a.name}. It may have worked`))) return false;
			app.toast('good', title, note);
			return true;
		} catch (e) {
			wrong = { part, text: (e as Error).message };
			return false;
		} finally {
			busy = '';
		}
	}
	const submit = (run: () => unknown) => (e: SubmitEvent) => {
		e.preventDefault();
		run();
	};
	const label = (v: Item) => v.name || `No. ${v.guid.replace(/^0x0250*/i, '')}`;
</script>

{#snippet failed(part: string)}{#if wrong.part === part}<p class="help error" role="alert">{wrong.text}</p>{/if}{/snippet}

<Modal title="More for {a.name}" kind={phone.current ? 'sheet' : 'wide'} {close}>
	<div class="parts">
		<section aria-labelledby="{id}-m">
			<h3 id="{id}-m">Message</h3>
			<form onsubmit={submit(async () => (await send('message', 'message', { kind: how, text }, `Sent to ${a.name}`, '')) && (text = ''))}>
				<div>
					<label class="label" for="{id}-how">Show it as</label>
					<select id="{id}-how" class="field" bind:value={how}><option value="notice">A notice on their screen</option><option value="chat">A line in their chat</option></select>
				</div>
				<div>
					<label class="label" for="{id}-text">Text</label>
					<input id="{id}-text" class="field" maxlength="512" required bind:value={text} />
				</div>
				<button class="button self" disabled={!!busy || !a.in_lobby}>Send</button>
				{#if !a.in_lobby}<p class="help">{a.name} is not connected now.</p>{/if}
			</form>
			{@render failed('message')}
		</section>
		<section aria-labelledby="{id}-l">
			<h3 id="{id}-l">Letter from the game</h3>
			<form onsubmit={submit(() => send('letter', 'letter', { kind: letter }, `${a.name} gets the letter`, 'The game shows it at their next sign-in.'))}>
				<div>
					<label class="label" for="{id}-letter">Letter</label>
					<select id="{id}-letter" class="field" bind:value={letter}>{#each letters as [key, name] (key)}<option value={key}>{name}</option>{/each}</select>
				</div>
				<button class="button self" disabled={!!busy}>Send letter</button>
				<p class="help">The game’s own text. It comes back at each sign-in until they press OK.</p>
			</form>
			{@render failed('letter')}
		</section>
		<section aria-labelledby="{id}-a">
			<h3 id="{id}-a">Avoided teammates</h3>
			{#if avoids.error}<p class="help error" role="alert">{avoids.error}</p>
			{:else if !avoids.value}<p>Loading…</p>
			{:else}
				{#each avoids.value.avoids ?? [] as v (v.name)}
					<div class="line"><span>{v.name}, until {date(new Date(v.until * 1000).toISOString())}</span><button class="button little" disabled={!!busy} onclick={() => send('avoids', 'unavoid', { to: v.name }, `${a.name} no longer avoids ${v.name}`, '')}>End<span class="sr"> avoiding {v.name}</span></button></div>
				{:else}<p>{a.name} avoids nobody.</p>{/each}
				{#if avoids.value.avoided_by?.length}<p class="help">Avoided by {avoids.value.avoided_by.map((v) => v.name).join(', ')}.</p>{/if}
			{/if}
			{@render failed('avoids')}
		</section>
		{#if app.admin}
			<section aria-labelledby="{id}-b">
				<h3 id="{id}-b">Addresses</h3>
				{#if a.banned}
					<form onsubmit={submit(async () => (await send('address', 'ban-address', { value: address.trim() }, 'The address is barred', 'Nobody can sign in from it.')) && (address = ''))}>
						<div>
							<label class="label" for="{id}-address">Bar one more address</label>
							<input id="{id}-address" class="field" required autocomplete="off" bind:value={address} />
						</div>
						<button class="button self" disabled={!!busy}>Bar address</button>
					</form>
				{:else}
					<p class="help">A ban that also keeps out everybody who comes from the addresses they signed in from. Others in the same home are kept out too.</p>
					<button class="button danger self" disabled={!!busy} onclick={() => banAddresses(s, a.name)}>Ban with addresses</button>
				{/if}
				{@render failed('address')}
			</section>
		{/if}
		{#if rules}
			<section aria-labelledby="{id}-c">
				<h3 id="{id}-c">Challenge and side</h3>
				{#if options.error}<p class="help error" role="alert">{options.error}</p>{/if}
				<form onsubmit={submit(() => send('challenge', 'challenge', { value: challenge }, challenge === 'off' ? `${a.name} has no hero challenge` : `${a.name} has the challenge`, ''))}>
					<div>
						<label class="label" for="{id}-challenge">Hero challenge</label>
						<select id="{id}-challenge" class="field" required bind:value={challenge}><option value="">Choose one</option><option value="off">None</option>{#each options.value?.challenges ?? [] as c (c.name)}<option value={c.name}>{c.title || c.name}</option>{/each}</select>
					</div>
					<button class="button self" disabled={!!busy || !challenge}>Set challenge</button>
				</form>
				{@render failed('challenge')}
				<form onsubmit={submit(() => send('side', 'side', { value: side }, 'The side is set', 'It counts from their next match.'))}>
					<div>
						<label class="label" for="{id}-side">Side they play</label>
						<select id="{id}-side" class="field" required bind:value={side}><option value="">Choose one</option><option value="attack">Always attack</option><option value="defend">Always defend</option><option value="none">Either, as usual</option></select>
					</div>
					<button class="button self" disabled={!!busy || !side}>Set side</button>
				</form>
				{@render failed('side')}
			</section>
			<section aria-labelledby="{id}-s">
				<h3 id="{id}-s">Start something for them</h3>
				<form onsubmit={submit(() => send('start', 'start', map === 'practice' || map === 'tutorial' ? { map } : { map, mode }, `Started for ${a.name}`, ''))}>
					<div>
						<label class="label" for="{id}-map">What</label>
						<select id="{id}-map" class="field" bind:value={map} onchange={() => (mode = '')}><option value="practice">Practice Range</option><option value="tutorial">Tutorial</option>{#each options.value?.maps ?? [] as m (m.guid)}<option value={m.guid}>{m.name}</option>{/each}</select>
					</div>
					{#if modes.length > 1}
						<div>
							<label class="label" for="{id}-mode">Game mode</label>
							<select id="{id}-mode" class="field" bind:value={mode}><option value="">The map’s usual one</option>{#each modes as m (m.mode)}<option value={m.mode}>{m.name}</option>{/each}</select>
						</div>
					{/if}
					<button class="button self" disabled={!!busy || !a.in_lobby}>Start</button>
					<p class="help">They must be connected and in no match.</p>
				</form>
				{@render failed('start')}
			</section>
			<section class="all" aria-labelledby="{id}-i">
				<h3 id="{id}-i">Single items</h3>
				<div class="two">
					<div>
						<label class="label" for="{id}-hero">Hero</label>
						<select id="{id}-hero" class="field" bind:value={hero}><option value="">Choose one</option><option value="none">No hero</option>{#each profile.value?.heroes ?? [] as h (h.id)}<option value={h.id}>{h.name}</option>{/each}</select>
					</div>
					<div>
						<label class="label" for="{id}-kind">Kind</label>
						<select id="{id}-kind" class="field" bind:value={kind}>{#each Object.entries(kinds) as [key, name] (key)}<option value={key}>{name}</option>{/each}</select>
					</div>
				</div>
				{#if profile.error || items.error}<p class="help error" role="alert">{profile.error || items.error}</p>{/if}
				{#if hero && items.value}
					<div class="chips" role="group" aria-label="Items">
						{#each items.value.items as v (v.guid)}
							<button class="chip" aria-pressed={v.owned} disabled={!!busy} onclick={() => send('item', 'item', { value: v.guid, on: !v.owned }, v.owned ? `Took ${label(v)} from ${a.name}` : `${a.name} has ${label(v)}`, '')}>{label(v)}, {v.rarity}</button>
						{:else}<p>There are none.</p>{/each}
					</div>
					<p class="help">Choose an item to give it or take it away. Highlighted ones they have.{items.value.items.some((v) => !v.name) ? ' The names are in the game’s files, which a hosted server does not have, so most items only have a number.' : ''}</p>
				{/if}
				{@render failed('item')}
			</section>
			<section class="all" aria-labelledby="{id}-t">
				<h3 id="{id}-t">Try out</h3>
				<div class="row">
					<button class="button" disabled={!!busy} onclick={() => send('try', 'greet', {}, `The event greets ${a.name} again`, 'At their next sign-in.')}>Show the event’s greeting again</button>
					<button class="button" disabled={!!busy} onclick={() => testBan(s, a.name)}>Try out a ban</button>
				</div>
				{@render failed('try')}
			</section>
		{:else if app.admin}
			<p class="help all">Single items, challenges, sides and starting a map need agent 0.4.0. It comes with the server’s next new machine.</p>
		{/if}
	</div>
	<button class="button self" onclick={close}>Close</button>
</Modal>

<style>
	.parts {
		display: grid;
		grid-template-columns: 1fr 1fr;
		gap: 24px 32px;
	}
	section,
	form {
		display: flex;
		flex-direction: column;
		gap: 14px;
		min-width: 0;
	}
	section {
		padding-top: 18px;
		border-top: 1px solid var(--aw-hair);
	}
	.all {
		grid-column: 1 / -1;
	}
	h3 {
		font: var(--aw-text-data-strong);
		color: var(--aw-bright);
	}
	.help {
		margin: 0;
	}
	.line {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 10px;
	}
	.two {
		display: grid;
		grid-template-columns: 1fr 1fr;
		gap: 14px;
	}
	.chips,
	.row {
		flex-wrap: wrap;
	}
	.self {
		align-self: start;
	}
	select option {
		background: var(--aw-glass-solid);
		color: var(--aw-bright);
	}
	@media (max-width: 999px) {
		.parts {
			grid-template-columns: 1fr;
		}
	}
</style>
