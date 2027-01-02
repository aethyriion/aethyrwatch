<script lang="ts">
	import { app, Failure } from '#lib/app.svelte.ts';
	import { count } from '#lib/format.ts';
	import Modal from '#lib/Modal.svelte';
	import { suspendRanked, takeItems, unlockAll } from '#lib/questions.ts';
	import type { Profile, Server } from '#lib/types.ts';

	let { server: s, account, close }: { server: Server; account: string; close: () => void } = $props();
	const id = $props.id();
	const queues = [
		['tank', 'Tank'],
		['damage', 'Damage'],
		['support', 'Support'],
		['open', 'Open queue']
	] as const;
	const money = [
		['credits', 'Credits'],
		['comp_points', 'Competitive points'],
		['league_tokens', 'League tokens']
	] as const;
	const kinds = [
		['skin', 'Skins'],
		['weapon-skin', 'Weapon skins'],
		['highlight-intro', 'Highlight intros'],
		['victory-pose', 'Victory poses'],
		['emote', 'Emotes'],
		['voice-line', 'Voice lines'],
		['spray', 'Sprays'],
		['icon', 'Icons'],
		['frame', 'Frames']
	];

	let p = $state.raw<Profile | null>(null);
	let error = $state('');
	// What the admin typed and did not save yet. What is not in here follows the server.
	let typed = $state<Record<string, string>>({});
	let busy = $state('');
	let wrong = $state({ part: '', text: '' });
	let box = $state(0);
	let boxes = $state('');
	let border = $state('');
	let everyQueue = $state('');
	let hero = $state('');
	let kind = $state('');

	const server = $derived(s.id);
	$effect(() => {
		void app.changes;
		let over = false;
		app.get(`/api/servers/${server}/accounts/${encodeURIComponent(account)}/profile`).then(
			(r) => {
				if (over) return;
				p = r as unknown as Profile;
				error = '';
			},
			(e) => {
				if (!over) error = e.message;
			}
		);
		return () => (over = true);
	});

	const now = (key: string): string => {
		if (!p) return '';
		if (key === 'event') return p.event;
		if (key in p.has) return String(p.has[key as 'level']);
		return String(p.ratings[key] ?? '');
	};
	const value = (key: string) => typed[key] ?? now(key);
	const changed = (...keys: string[]) => keys.filter((k) => typed[k] !== undefined && typed[k] !== '' && typed[k] !== now(k));
	const held = $derived(p?.has.boxes.find((b) => b.type === box)?.count ?? 0);
	const boxName = $derived(p?.box_types.find((b) => b.id === box)?.name.toLowerCase() ?? '');

	/** save runs one part's change. It says whether the server did it. */
	async function save(part: string, title: string, steps: [action: string, body: object][]) {
		busy = part;
		wrong = { part: '', text: '' };
		try {
			for (const [action, body] of steps) {
				if (!(await app.act(s, action, { name: account, ...body }, `the profile of ${account} was being changed. It may have worked`))) return false;
			}
			app.toast('good', title, app.server?.player_list?.some((v) => v.account === account) ? 'The server sent it to the player’s game.' : 'They have it when they next sign in.');
			return true;
		} catch (e) {
			wrong = { part, text: (e as Failure).message };
			return false;
		} finally {
			busy = '';
		}
	}

	async function saveNumbers(part: string, title: string, keys: readonly string[]) {
		const which = changed(...keys);
		if (await save(part, title, [['balance', Object.fromEntries(which.map((k) => [k, Number(typed[k])]))]])) for (const k of which) delete typed[k];
	}

	async function saveRanks() {
		const which = changed(...queues.map(([k]) => k));
		for (const k of which) {
			if (!(await save('rank', `${account} has a new rank`, [['rank', { queue: k, sr: Number(typed[k]) }]]))) return;
			delete typed[k];
		}
	}

	async function giveBoxes(sign: 1 | -1) {
		const n = Number(boxes);
		if (await save('boxes', `${account} has ${count(n, 'loot box', 'loot boxes')} ${sign > 0 ? 'more' : 'fewer'}`, [['boxes', { boxes: sign * n, box_type: box }]])) boxes = '';
	}

	const what = $derived(`${kind ? `all ${kinds.find((k) => k[0] === kind)![1].toLowerCase()}` : 'every item'}${hero === 'none' ? ' outside the heroes’ lists' : hero ? ` of ${p?.heroes.find((h) => h.id === hero)?.name ?? hero}` : ''}`);
	function unlock() {
		const body = { hero, kind, on: true };
		if (!hero && !kind) unlockAll(s, account, body);
		else void save('items', `Unlocked ${what} for ${account}`, [['items', body]]);
	}
	const submit = (run: () => void) => (e: SubmitEvent) => {
		e.preventDefault();
		run();
	};
</script>

{#snippet num(key: string, label: string, low: number, high: number, none = '')}
	<div>
		<label class="label" for="{id}-{key}">{label}</label>
		<input id="{id}-{key}" class="field" type="number" inputmode="numeric" min={low} max={high} step="1" placeholder={none} value={value(key)} oninput={(e) => (typed[key] = e.currentTarget.value)} />
	</div>
{/snippet}
{#snippet failed(part: string)}{#if wrong.part === part}<p class="help error" role="alert">{wrong.text}</p>{/if}{/snippet}

<Modal title="Edit {account}" kind="wide" {close}>
	<button class="button little close" onclick={close}>Close</button>
	{#if error}<p class="help error" role="alert">{error}</p>{/if}
	{#if p}
		<p class="reading">Changes work straight away, also while they play. The server has no undo, but the audit log keeps the old level, balances, boxes and ranks.</p>
		<div class="parts">
			<section aria-labelledby="{id}-progress">
				<h3 id="{id}-progress">Progress</h3>
				<form onsubmit={submit(() => saveNumbers('level', `${account} has a new level`, ['level']))}>
					<div class="line">{@render num('level', 'Level', 1, 9999)}<button class="button" disabled={!!busy || !changed('level').length}>Save level</button></div>
				</form>
				<form onsubmit={submit(async () => { if (await save('level', `${account} has a new border`, [['border', { value: border }]])) border = ''; })}>
					<div class="line">
						<div><label class="label" for="{id}-border">Border of another level</label><input id="{id}-border" class="field" type="number" inputmode="numeric" min="1" max="9999" required bind:value={() => border, (v) => (border = String(v ?? ''))} /></div>
						<button class="button" disabled={!!busy || !border}>Set border</button>
					</div>
				</form>
				<button class="button little self" disabled={!!busy} onclick={() => save('level', `${account} has the border of their own level`, [['border', { value: 'off' }]])}>Use the border of their own level</button>
				<p class="help">A new level also brings back its own border.</p>
				{@render failed('level')}
			</section>

			<section aria-labelledby="{id}-money">
				<h3 id="{id}-money">Currency</h3>
				<form onsubmit={submit(() => saveNumbers('money', `${account} has a new balance`, money.map(([k]) => k)))}>
					{#each money as [key, label] (key)}{@render num(key, label, 0, 2147483647)}{/each}
					<button class="button self" disabled={!!busy || !changed(...money.map(([k]) => k)).length}>Save currency</button>
				</form>
				{@render failed('money')}
			</section>

			<section aria-labelledby="{id}-rank">
				<h3 id="{id}-rank">Competitive</h3>
				<form onsubmit={submit(saveRanks)}>
					<div class="two">{#each queues as [key, label] (key)}{@render num(key, `${label} SR`, 1, 5000, 'None')}{/each}</div>
					<button class="button self" disabled={!!busy || !changed(...queues.map(([k]) => k)).length}>Save ranks</button>
				</form>
				<form onsubmit={submit(async () => { if (await save('rank', `${account} has a new rank in every queue`, [['rank', { queue: 'all', sr: Number(everyQueue) }]])) { everyQueue = ''; for (const [k] of queues) delete typed[k]; } })}>
					<div class="line">
						<div><label class="label" for="{id}-all">Every queue</label><input id="{id}-all" class="field" type="number" inputmode="numeric" min="1" max="5000" required bind:value={() => everyQueue, (v) => (everyQueue = String(v ?? ''))} /></div>
						<button class="button" disabled={!!busy || !everyQueue}>Set all four</button>
					</div>
				</form>
				<p class="help">{p.season ? `These are from season ${p.season}. ` : ''}A new SR ends the placements in that queue, and sets the hidden matchmaking rating to the same number.</p>
				<div class="row">
					<button class="button little" disabled={!!busy} onclick={() => suspendRanked(s, account)}>Suspend from competitive</button>
					<button class="button little" disabled={!!busy} onclick={() => save('rank', `${account} can play competitive`, [['comp-unsuspend', {}]])}>Lift suspension</button>
				</div>
				{@render failed('rank')}
			</section>

			<section aria-labelledby="{id}-boxes">
				<h3 id="{id}-boxes">Loot boxes</h3>
				<p class="small">{p.has.boxes.length ? p.has.boxes.map((b) => `${b.name}: ${b.count}`).join(', ') : 'They have none.'}</p>
				<form onsubmit={submit(() => giveBoxes(1))}>
					<div class="two">
						<div><label class="label" for="{id}-type">Type</label><select id="{id}-type" class="field" bind:value={box}>{#each p.box_types as b (b.id)}<option value={b.id}>{b.name}</option>{/each}</select></div>
						<div><label class="label" for="{id}-count">How many</label><input id="{id}-count" class="field" type="number" inputmode="numeric" min="1" max="1000" required bind:value={() => boxes, (v) => (boxes = String(v ?? ''))} /></div>
					</div>
					<div class="row">
						<button class="button" disabled={!!busy || !boxes}>Give boxes</button>
						<button type="button" class="button" disabled={!!busy || !(Number(boxes) >= 1 && Number(boxes) <= Math.min(held, 1000))} onclick={() => giveBoxes(-1)}>Take boxes</button>
					</div>
				</form>
				<p class="help">They have {held} {boxName} {held === 1 ? 'box' : 'boxes'}. Boxes you take stay on their screen until they next sign in.</p>
				{@render failed('boxes')}
			</section>

			<section aria-labelledby="{id}-items">
				<h3 id="{id}-items">Cosmetics</h3>
				<form onsubmit={submit(unlock)}>
					<div class="two">
						<div><label class="label" for="{id}-hero">Hero</label><select id="{id}-hero" class="field" bind:value={hero}><option value="">All</option><option value="none">No hero</option>{#each p.heroes as h, i (i)}<option value={h.id}>{h.name}</option>{/each}</select></div>
						<div><label class="label" for="{id}-kind">Kind</label><select id="{id}-kind" class="field" bind:value={kind}><option value="">All</option>{#each kinds as [key, label] (key)}<option value={key}>{label}</option>{/each}</select></div>
					</div>
					<div class="row">
						<button class="button" disabled={!!busy}>Unlock</button>
						<button type="button" class="button" disabled={!!busy} onclick={() => takeItems(s, account, what, { hero, kind, on: false })}>Take away</button>
					</div>
				</form>
				<p class="help">This is for {what}. Single items cannot be chosen, because the server does not know their names.</p>
				{@render failed('items')}
			</section>

			<section aria-labelledby="{id}-event">
				<h3 id="{id}-event">Event</h3>
				<form onsubmit={submit(async () => { if (await save('event', `${account} has a new event`, [['player-event', { event: typed.event }]])) delete typed.event; })}>
					<div>
						<label class="label" for="{id}-which">The event this player sees</label>
						<select id="{id}-which" class="field" value={value('event')} onchange={(e) => (typed.event = e.currentTarget.value)}>
							<option value="off">None</option>
							{#each p.events as e, i (i)}<option>{e}</option>{/each}
							{#if p.event !== 'off' && !p.events.includes(p.event)}<option>{p.event}</option>{/if}
						</select>
					</div>
					<button class="button self" disabled={!!busy || !changed('event').length}>Save event</button>
				</form>
				{@render failed('event')}
			</section>
		</div>
	{:else if !error}<p class="reading">Loading…</p>{/if}
</Modal>

<style>
	.close {
		position: absolute;
		top: 22px;
		right: 24px;
	}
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
	h3 {
		font: var(--aw-text-data-strong);
		color: var(--aw-bright);
	}
	.help {
		margin: 0;
	}
	.line {
		display: flex;
		align-items: end;
		gap: 10px;
	}
	.line > div {
		flex: 1;
		min-width: 0;
	}
	.line .button {
		min-height: 46px;
	}
	.two {
		display: grid;
		grid-template-columns: 1fr 1fr;
		gap: 14px;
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
